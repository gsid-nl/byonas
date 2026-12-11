package netconf

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// NetworkManager next to the stacks byonas writes for. byonas reads its
// settings and does not change them (nmcli belongs with other
// distributions); what it does do is take NetworkManager off a port that
// systemd-networkd or ifupdown also sets up, as installing Cockpit can
// cause: two DHCP clients on one port, each with a default route.

// Route is a default route of a port, and what put it there.
type Route struct {
	Family  string `json:"family"` // inet or inet6
	Gateway string `json:"gateway"`
	Metric  int    `json:"metric"`
	// By: networkd, networkmanager, ifupdown, ra (a router
	// advertisement, through the kernel), or "" when not known.
	By string `json:"by"`
}

// nwRoute is a route as networkctl's JSON lists it.
type nwRoute struct {
	Family                  int    `json:"Family"`
	Destination             []int  `json:"Destination"`
	DestinationPrefixLength int    `json:"DestinationPrefixLength"`
	Gateway                 []int  `json:"Gateway"`
	Priority                int    `json:"Priority"`
	ConfigSource            string `json:"ConfigSource"` // foreign: not set by networkd
}

func addrOf(b []int) string {
	var raw [16]byte
	switch len(b) {
	case 4, 16:
		for i, v := range b {
			raw[i] = byte(v)
		}
	default:
		return ""
	}
	if len(b) == 4 {
		return netip.AddrFrom4([4]byte(raw[:4])).String()
	}
	return netip.AddrFrom16(raw).String()
}

// nmSets says whether a device state of nmcli means NetworkManager sets
// the device up itself: connected or connecting. "connected (externally)"
// only mirrors what another program set up.
func nmSets(state string) bool {
	return state == "connected" || strings.HasPrefix(state, "connecting")
}

// nmStates asks nmcli for the state of each device; empty when
// NetworkManager is not there or does not run.
func (m *Manager) nmStates() map[string]string {
	out, err := m.run(context.Background(), "nmcli", "-t", "-f", "DEVICE,STATE", "device")
	if err != nil {
		return nil
	}
	states := map[string]string{}
	for l := range strings.SplitSeq(string(out), "\n") {
		if f := splitTerse(l); len(f) >= 2 {
			states[f[0]] = f[1]
		}
	}
	return states
}

// splitTerse splits a line of nmcli -t: fields separated by ':', with \:
// and \\ for those characters in a value.
func splitTerse(line string) []string {
	if line == "" {
		return nil
	}
	var fields []string
	var cur strings.Builder
	for i := 0; i < len(line); i++ {
		switch {
		case line[i] == '\\' && i+1 < len(line):
			i++
			cur.WriteByte(line[i])
		case line[i] == ':':
			fields = append(fields, cur.String())
			cur.Reset()
		default:
			cur.WriteByte(line[i])
		}
	}
	return append(fields, cur.String())
}

// nmConfig reads the settings of the connection NetworkManager has active
// on a device.
func (m *Manager) nmConfig(name, mac string) Config {
	c := Config{Interface: name, MAC: mac, Stack: "networkmanager", Why: "NetworkManager sets it up; byonas leaves NetworkManager's settings to it",
		IPv4: Family{Mode: "off", Addresses: []string{}}, IPv6: Family{Mode: "off", Addresses: []string{}}, DNS: []string{}}
	ctx := context.Background()
	out, err := m.run(ctx, "nmcli", "-t", "-f", "UUID,DEVICE,FILENAME,NAME", "connection", "show", "--active")
	if err != nil {
		return c
	}
	uuid := ""
	for l := range strings.SplitSeq(string(out), "\n") {
		if f := splitTerse(l); len(f) >= 4 && f[1] == name {
			uuid, c.File, c.Connection, c.uuid = f[0], f[2], f[3], f[0]
			break
		}
	}
	if uuid == "" {
		return c
	}
	out, err = m.run(ctx, "nmcli", "-t", "-f", "ipv4.method,ipv4.addresses,ipv4.gateway,ipv4.dns,ipv6.method,ipv6.addresses,ipv6.gateway,ipv6.dns",
		"connection", "show", "uuid", uuid)
	if err != nil {
		return c
	}
	v := map[string]string{}
	for l := range strings.SplitSeq(string(out), "\n") {
		if f := splitTerse(l); len(f) >= 2 {
			v[f[0]] = strings.Join(f[1:], ":")
		}
	}
	list := func(s string) []string {
		out := []string{}
		for p := range strings.SplitSeq(s, ",") {
			if p = strings.TrimSpace(p); p != "" && p != "--" {
				out = append(out, p)
			}
		}
		return out
	}
	c.IPv4.Mode = map[string]string{"auto": "dhcp", "manual": "static", "shared": "static"}[v["ipv4.method"]]
	c.IPv6.Mode = map[string]string{"auto": "auto", "dhcp": "dhcp", "manual": "static"}[v["ipv6.method"]]
	for _, f := range []*Family{&c.IPv4, &c.IPv6} {
		if f.Mode == "" {
			f.Mode = "off"
		}
	}
	c.IPv4.Addresses, c.IPv6.Addresses = list(v["ipv4.addresses"]), list(v["ipv6.addresses"])
	if g := v["ipv4.gateway"]; g != "--" {
		c.IPv4.Gateway = g
	}
	if g := v["ipv6.gateway"]; g != "--" {
		c.IPv6.Gateway = g
	}
	c.DNS = append(list(v["ipv4.dns"]), list(v["ipv6.dns"])...)
	return c
}

// networkdSets says whether networkd sets a link up from a .network file.
func networkdSets(l link) bool {
	return !l.noNetworkd && l.NetworkFile != "" && (l.Setup == "configured" || l.Setup == "configuring")
}

// routes reads the default routes of a link and what set each.
func (m *Manager) routes(l link, c Config) []Route {
	list := []Route{}
	for _, fam := range []struct {
		flag, name string
		nw         int
	}{{"-4", "inet", 2}, {"-6", "inet6", 10}} {
		out, err := m.run(context.Background(), "ip", "-j", fam.flag, "route", "show", "default", "dev", l.Name)
		if err != nil {
			continue
		}
		var ip []struct {
			Gateway  string `json:"gateway"`
			Metric   int    `json:"metric"`
			Protocol string `json:"protocol"`
		}
		if json.Unmarshal(out, &ip) != nil {
			continue
		}
		for _, r := range ip {
			if r.Gateway == "" {
				continue
			}
			by := ""
			networkd := slices.ContainsFunc(l.Routes, func(n nwRoute) bool {
				return n.Family == fam.nw && n.DestinationPrefixLength == 0 && addrOf(n.Gateway) == r.Gateway && n.Priority == r.Metric && n.ConfigSource != "foreign"
			})
			switch {
			case networkd:
				by = "networkd"
			case nmSets(l.nm):
				by = "networkmanager"
			case r.Protocol == "ra":
				by = "ra"
			case c.Stack == "ifupdown":
				by = "ifupdown"
			}
			list = append(list, Route{Family: fam.name, Gateway: r.Gateway, Metric: r.Metric, By: by})
		}
	}
	return list
}

// nmConfFile is byonas's drop-in that takes NetworkManager off a port.
func (m *Manager) nmConfFile(name string) string {
	return filepath.Join(m.NMConfDir, "90-byonas-unmanaged-"+name+".conf")
}

var ifaceName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,14}$`)

// HandleRelease is netconf.release: NetworkManager leaves a port to the
// other program that sets it up, with the rollback armed.
func (m *Manager) HandleRelease(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[NameArgs](raw)
	if err != nil {
		return nil, err
	}
	if !ifaceName.MatchString(a.Name) {
		return nil, rpc.BadRequest("not an interface name: %q", a.Name)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.pending(); p != nil {
		return nil, rpc.BadRequest("the change of %s still waits for confirmation", p.Interface)
	}
	links, err := m.links(ctx)
	if err != nil {
		return nil, err
	}
	all := m.configs(links)
	i := slices.IndexFunc(all, func(x Config) bool { return x.Interface == a.Name })
	if i < 0 {
		return nil, rpc.BadRequest("there is no ethernet port or bond %s", a.Name)
	}
	cur := all[i]
	if !slices.ContainsFunc(cur.Also, func(o Config) bool { return o.Stack == "networkmanager" }) {
		return nil, rpc.BadRequest("NetworkManager does not set up %s next to another program", a.Name)
	}
	res, err := m.change(ctx, m.releasePlan(cur))
	if err != nil {
		return nil, err
	}
	m.Log.Info("network change waits for confirmation", "interface", a.Name, "change", "NetworkManager leaves it to "+cur.Stack)
	return res, nil
}

// releasePlan writes the drop-in, has NetworkManager let go at once, takes
// away the default routes it set and lets the other program set the port
// up again. The rollback removes the drop-in and gives the port back,
// with the connection that was active.
func (m *Manager) releasePlan(cur Config) plan {
	n := cur.Interface
	stack := map[string]string{"networkd": "systemd-networkd", "netplan": "netplan", "ifupdown": "ifupdown"}[cur.Stack]
	data := fmt.Sprintf("# Written by byonas: NetworkManager leaves %s to %s.\n[device-byonas-%s]\nmatch-device=interface-name:%s\nmanaged=0\n", n, stack, n, n)
	apply := []string{"nmcli general reload conf", "nmcli device set " + n + " managed no"}
	for _, r := range cur.Routes {
		if r.By == "networkmanager" {
			fam := "-4"
			if r.Family == "inet6" {
				fam = "-6"
			}
			apply = append(apply, fmt.Sprintf("{ ip %s route del default via %s dev %s metric %d 2>/dev/null || true; }", fam, r.Gateway, n, r.Metric))
		}
	}
	if cur.Stack == "networkd" || cur.Stack == "netplan" {
		apply = append(apply, "networkctl reconfigure "+n)
	}
	// Managed again, NetworkManager only mirrors what networkd set up: the
	// connection it had active comes back by its UUID.
	restore := []string{"nmcli general reload conf", "nmcli device set " + n + " managed yes"}
	for _, o := range cur.Also {
		if o.Stack == "networkmanager" && o.uuid != "" {
			restore = append(restore, "nmcli connection up uuid "+quote(o.uuid))
		}
	}
	return oneFile(n, m.nmConfFile(n), []byte(data), 0o644, strings.Join(apply, " && "), restore)
}
