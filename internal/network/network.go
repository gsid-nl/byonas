// Package network reads the network setup: interfaces with their
// addresses, speed and traffic, the default gateways and the DNS servers.
// It only reads; the network is set up the Debian way, outside byonas.
package network

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// Address is an address of an interface.
type Address struct {
	Family  string `json:"family"` // inet or inet6
	Address string `json:"address"`
	Prefix  int    `json:"prefix"`
	Scope   string `json:"scope"`   // global, link, site, host
	Dynamic bool   `json:"dynamic"` // from DHCP or router advertisements
}

// Interface is a network interface.
type Interface struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`  // ethernet, bridge, bond, vlan, wireguard, ...
	State  string `json:"state"` // up, down, unknown
	MAC    string `json:"mac,omitempty"`
	MTU    int    `json:"mtu"`
	Speed  int    `json:"speed,omitempty"`  // Mb/s, 0 when unknown
	Master string `json:"master,omitempty"` // the bridge or bond it is part of
	// Docker: a network Docker made for its containers.
	Docker    bool      `json:"docker,omitempty"`
	RX        uint64    `json:"rx"`
	TX        uint64    `json:"tx"`
	Addresses []Address `json:"addresses"`
}

// Gateway is a default route.
type Gateway struct {
	Family    string `json:"family"`
	Address   string `json:"address"`
	Interface string `json:"interface"`
	Metric    int    `json:"metric"`
}

// Status is what network.status returns.
type Status struct {
	Interfaces []Interface `json:"interfaces"`
	Gateways   []Gateway   `json:"gateways"`
	DNS        []string    `json:"dns"`
}

// Reader reads the network setup; the fields are for tests.
type Reader struct {
	ResolvConf string // /etc/resolv.conf
	SysNet     string // /sys/class/net
	run        func(ctx context.Context, name string, args ...string) ([]byte, error)
}

// NewReader returns the Reader of this machine.
func NewReader() *Reader {
	return &Reader{ResolvConf: "/etc/resolv.conf", SysNet: "/sys/class/net", run: run}
}

func run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	if err != nil && errOut.Len() > 0 {
		err = errors.New(strings.TrimSpace(errOut.String()))
	}
	return out.Bytes(), err
}

type ipLink struct {
	Name     string `json:"ifname"`
	State    string `json:"operstate"`
	MTU      int    `json:"mtu"`
	MAC      string `json:"address"`
	LinkType string `json:"link_type"`
	Master   string `json:"master"`
	Info     struct {
		Kind string `json:"info_kind"`
	} `json:"linkinfo"`
	Stats struct {
		RX struct {
			Bytes uint64 `json:"bytes"`
		} `json:"rx"`
		TX struct {
			Bytes uint64 `json:"bytes"`
		} `json:"tx"`
	} `json:"stats64"`
	Addrs []struct {
		Family  string `json:"family"`
		Local   string `json:"local"`
		Prefix  int    `json:"prefixlen"`
		Scope   string `json:"scope"`
		Dynamic bool   `json:"dynamic"`
	} `json:"addr_info"`
}

var dockerBridge = regexp.MustCompile(`^(docker0|br-[0-9a-f]{12})$`)

// parseAddr reads ip -j -d -s addr. The loopback and the virtual cables
// of containers (veth) are left out.
func parseAddr(out []byte) ([]Interface, error) {
	var links []ipLink
	if err := json.Unmarshal(out, &links); err != nil {
		return nil, fmt.Errorf("ip addr: %v", err)
	}
	list := []Interface{}
	for _, l := range links {
		if l.LinkType == "loopback" || l.Info.Kind == "veth" {
			continue
		}
		i := Interface{
			Name: l.Name, Kind: l.Info.Kind, State: strings.ToLower(l.State), MAC: l.MAC, MTU: l.MTU, Master: l.Master,
			RX: l.Stats.RX.Bytes, TX: l.Stats.TX.Bytes, Addresses: []Address{},
		}
		if i.Kind == "" {
			i.Kind = l.LinkType
			if i.Kind == "ether" {
				i.Kind = "ethernet"
			}
		}
		i.Docker = i.Kind == "bridge" && dockerBridge.MatchString(i.Name)
		for _, a := range l.Addrs {
			i.Addresses = append(i.Addresses, Address{Family: a.Family, Address: a.Local, Prefix: a.Prefix, Scope: a.Scope, Dynamic: a.Dynamic})
		}
		list = append(list, i)
	}
	return list, nil
}

func parseRoutes(out []byte, family string) []Gateway {
	var routes []struct {
		Gateway string `json:"gateway"`
		Dev     string `json:"dev"`
		Metric  int    `json:"metric"`
	}
	if json.Unmarshal(out, &routes) != nil {
		return nil
	}
	var gws []Gateway
	for _, r := range routes {
		if r.Gateway != "" {
			gws = append(gws, Gateway{Family: family, Address: r.Gateway, Interface: r.Dev, Metric: r.Metric})
		}
	}
	return gws
}

// nameservers reads the nameserver lines of resolv.conf.
func nameservers(conf string) []string {
	var out []string
	for l := range strings.SplitSeq(conf, "\n") {
		if f := strings.Fields(l); len(f) >= 2 && f[0] == "nameserver" {
			out = append(out, f[1])
		}
	}
	return out
}

// parseResolvectl reads resolvectl dns: "Global: a b" and
// "Link 2 (enp0s2): a b" lines.
func parseResolvectl(out []byte) []string {
	var dns []string
	for l := range strings.SplitSeq(string(out), "\n") {
		_, list, ok := strings.Cut(l, ":")
		if !ok || !(strings.HasPrefix(l, "Global") || strings.HasPrefix(l, "Link ")) {
			continue
		}
		for _, a := range strings.Fields(list) {
			a, _, _ = strings.Cut(a, "#") // 1.1.1.1#cloudflare-dns.com
			if !slices.Contains(dns, a) {
				dns = append(dns, a)
			}
		}
	}
	return dns
}

// Read returns the network setup.
func (r *Reader) Read(ctx context.Context) (Status, error) {
	out, err := r.run(ctx, "ip", "-j", "-d", "-s", "addr", "show")
	if err != nil {
		return Status{}, fmt.Errorf("ip addr: %v", err)
	}
	ifs, err := parseAddr(out)
	if err != nil {
		return Status{}, err
	}
	for i := range ifs {
		if b, err := os.ReadFile(r.SysNet + "/" + ifs[i].Name + "/speed"); err == nil {
			if s, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && s > 0 {
				ifs[i].Speed = s
			}
		}
	}
	st := Status{Interfaces: ifs, Gateways: []Gateway{}, DNS: []string{}}
	if out, err := r.run(ctx, "ip", "-j", "route", "show", "default"); err == nil {
		st.Gateways = append(st.Gateways, parseRoutes(out, "inet")...)
	}
	if out, err := r.run(ctx, "ip", "-j", "-6", "route", "show", "default"); err == nil {
		st.Gateways = append(st.Gateways, parseRoutes(out, "inet6")...)
	}
	conf, _ := os.ReadFile(r.ResolvConf)
	st.DNS = nameservers(string(conf))
	// systemd-resolved answers on 127.0.0.53 and asks the real servers.
	if len(st.DNS) == 1 && st.DNS[0] == "127.0.0.53" {
		if out, err := r.run(ctx, "resolvectl", "dns"); err == nil {
			if real := parseResolvectl(out); len(real) > 0 {
				st.DNS = real
			}
		}
	}
	if st.DNS == nil {
		st.DNS = []string{}
	}
	return st, nil
}

// HandleStatus is network.status.
func (r *Reader) HandleStatus(ctx context.Context, raw json.RawMessage) (any, error) {
	var v struct{}
	if err := rpc.DecodeArgs(raw, &v); err != nil {
		return nil, err
	}
	return r.Read(ctx)
}
