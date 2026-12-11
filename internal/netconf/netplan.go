package netconf

import (
	"bytes"
	"context"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// netplan keeps its setup in YAML files in /lib, /etc and /run/netplan,
// read in the order of their names; netplan generate turns them into
// networkd files in /run/systemd/network. A later file overrides an
// earlier one's settings, but adds to its lists (addresses, DNS servers,
// routes): so byonas changes the port's entry in the one file that
// defines it, never through a file of its own.

// npFile is one netplan file, with the shadowing applied: a file in /run
// hides one of the same name in /etc, which hides one in /lib.
type npFile struct {
	path string
	doc  yaml.Node
	err  error
}

func (m *Manager) netplanFiles() []npFile {
	byName := map[string]string{}
	for _, d := range m.NetplanDirs {
		paths, _ := filepath.Glob(filepath.Join(d, "*.yaml"))
		for _, p := range paths {
			byName[filepath.Base(p)] = p
		}
	}
	names := make([]string, 0, len(byName))
	for n := range byName {
		names = append(names, n)
	}
	sort.Strings(names)
	var files []npFile
	for _, n := range names {
		f := npFile{path: byName[n]}
		b, err := os.ReadFile(f.path)
		if err == nil {
			err = yaml.Unmarshal(b, &f.doc)
		}
		f.err = err
		files = append(files, f)
	}
	return files
}

// mapGet returns the value of key in the mapping n, or nil.
func mapGet(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

// mapSet puts v under key in the mapping n: in place when key is there,
// else at the end.
func mapSet(n *yaml.Node, key string, v *yaml.Node) {
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			n.Content[i+1] = v
			return
		}
	}
	n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, v)
}

func mapDel(n *yaml.Node, key string) {
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			n.Content = slices.Delete(n.Content, i, i+2)
			return
		}
	}
}

func root(doc *yaml.Node) *yaml.Node {
	if doc.Kind == yaml.DocumentNode && len(doc.Content) == 1 {
		return doc.Content[0]
	}
	return nil
}

// ethernet returns the entry of id under network.ethernets, or nil.
func ethernet(doc *yaml.Node, id string) *yaml.Node {
	return mapGet(mapGet(mapGet(root(doc), "network"), "ethernets"), id)
}

// npEntry returns the entry of id under network.ethernets or network.bonds,
// and which of the two.
func npEntry(doc *yaml.Node, id string) (*yaml.Node, string) {
	for _, sec := range []string{"ethernets", "bonds"} {
		if n := mapGet(mapGet(mapGet(root(doc), "network"), sec), id); n != nil {
			return n, sec
		}
	}
	return nil, ""
}

// bondParams are the parameters of a bond byonas reads and writes.
var bondParams = []string{"mode", "mii-monitor-interval", "lacp-rate", "transmit-hash-policy"}

// netplanKeep are the settings of an entry byonas leaves as they are.
var netplanKeep = []string{"match", "set-name", "optional", "wakeonlan", "macaddress", "dhcp-identifier", "critical", "renderer"}

func isDefault(to string) bool { return to == "default" || to == "0.0.0.0/0" || to == "::/0" }

// fromNetplan reads the entry n as the Config of the interface name. why
// is not empty when byonas would not rewrite it.
func fromNetplan(n *yaml.Node, name string) (c Config, why string) {
	c = Config{Interface: name, IPv4: Family{Mode: "off", Addresses: []string{}}, IPv6: Family{Mode: "auto", Addresses: []string{}}, DNS: []string{}}
	refuse := func(format string, a ...any) {
		if why == "" {
			why = fmt.Sprintf(format, a...)
		}
	}
	if n.Kind != yaml.MappingNode {
		return c, "its netplan entry is not a mapping"
	}
	boolOf := func(k string, v *yaml.Node) *bool {
		b, ok := parseBool(v.Value)
		if v.Kind != yaml.ScalarNode || !ok {
			refuse("%s: %s is not true or false", k, v.Value)
			return nil
		}
		return &b
	}
	scalars := func(k string, v *yaml.Node) []string {
		if v.Kind != yaml.SequenceNode {
			refuse("%s is not a list", k)
			return nil
		}
		var out []string
		for _, e := range v.Content {
			if e.Kind != yaml.ScalarNode {
				refuse("an entry of %s has settings of its own, which byonas does not handle", k)
				continue
			}
			out = append(out, e.Value)
		}
		return out
	}
	gateway := func(k, v string) {
		g, err := netip.ParseAddr(v)
		if err != nil {
			refuse("%s %s is not an address", k, v)
			return
		}
		fam := &c.IPv6
		if g.Is4() {
			fam = &c.IPv4
		}
		if fam.Gateway != "" {
			refuse("it has more than one %s gateway", map[bool]string{true: "IPv4", false: "IPv6"}[g.Is4()])
		}
		fam.Gateway = g.String()
	}
	var dhcp4, dhcp6, acceptRA *bool
	var linkLocal []string
	hasLinkLocal := false
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i].Value, n.Content[i+1]
		switch k {
		case "dhcp4":
			dhcp4 = boolOf(k, v)
		case "dhcp6":
			dhcp6 = boolOf(k, v)
		case "accept-ra":
			acceptRA = boolOf(k, v)
		case "addresses":
			for _, a := range scalars(k, v) {
				p, err := netip.ParsePrefix(a)
				if err != nil {
					refuse("address %s is not an address with a prefix length", a)
					continue
				}
				if p.Addr().Is4() {
					c.IPv4.Addresses = append(c.IPv4.Addresses, p.String())
				} else {
					c.IPv6.Addresses = append(c.IPv6.Addresses, p.String())
				}
			}
		case "gateway4", "gateway6":
			gateway(k, v.Value)
		case "routes":
			if v.Kind != yaml.SequenceNode {
				refuse("routes is not a list")
				continue
			}
			for _, r := range v.Content {
				to, via := mapGet(r, "to"), mapGet(r, "via")
				if r.Kind != yaml.MappingNode || len(r.Content) != 4 || to == nil || via == nil || !isDefault(to.Value) {
					refuse("it has a route other than a default gateway, which byonas does not handle")
					continue
				}
				gateway("via", via.Value)
			}
		case "nameservers":
			for j := 0; j+1 < len(v.Content); j += 2 {
				switch v.Content[j].Value {
				case "addresses":
					for _, d := range scalars("nameservers.addresses", v.Content[j+1]) {
						a, err := netip.ParseAddr(d)
						if err != nil {
							refuse("nameserver %s is not a plain address", d)
							continue
						}
						c.DNS = append(c.DNS, a.String())
					}
				case "search":
				default:
					refuse("it sets nameservers.%s, which byonas does not handle", v.Content[j].Value)
				}
			}
		case "mtu":
			m, err := strconv.Atoi(v.Value)
			if err != nil {
				refuse("mtu %s is not a number of bytes", v.Value)
			}
			c.MTU = m
		case "link-local":
			linkLocal, hasLinkLocal = scalars(k, v), true
		case "interfaces":
			if c.Bond == nil {
				c.Bond = &Bond{Mode: "balance-rr"}
			}
			c.Kind, c.Bond.Ports = "bond", scalars(k, v)
		case "parameters":
			if c.Bond == nil {
				c.Bond = &Bond{Mode: "balance-rr"}
			}
			c.Kind = "bond"
			if v.Kind != yaml.MappingNode {
				refuse("parameters is not a mapping")
				continue
			}
			for j := 0; j+1 < len(v.Content); j += 2 {
				p := v.Content[j].Value
				switch {
				case !slices.Contains(bondParams, p):
					refuse("it sets the bond parameter %s, which byonas does not handle", p)
				case p == "mode":
					c.Bond.Mode = v.Content[j+1].Value
				}
			}
		default:
			if !slices.Contains(netplanKeep, k) {
				refuse("it sets %s, which byonas does not handle", k)
			}
		}
	}
	on := func(b *bool) bool { return b != nil && *b }
	off := func(b *bool) bool { return b != nil && !*b }
	switch {
	case on(dhcp4) && len(c.IPv4.Addresses) > 0:
		refuse("it has DHCP and fixed IPv4 addresses together")
	case on(dhcp4):
		c.IPv4.Mode = "dhcp"
	case len(c.IPv4.Addresses) > 0:
		c.IPv4.Mode = "static"
	}
	if c.IPv4.Mode != "static" && c.IPv4.Gateway != "" {
		refuse("it has an IPv4 gateway without a fixed IPv4 address")
	}
	ll6 := !hasLinkLocal || slices.Contains(linkLocal, "ipv6")
	switch {
	case len(c.IPv6.Addresses) > 0 && (!off(acceptRA) || on(dhcp6)):
		refuse("it has fixed IPv6 addresses and router advertisements or DHCPv6 together")
	case len(c.IPv6.Addresses) > 0:
		c.IPv6.Mode = "static"
	case off(acceptRA) && !ll6 && !on(dhcp6):
		c.IPv6.Mode = "off"
	case off(acceptRA):
		refuse("it switches router advertisements off without fixed IPv6 addresses")
	case !ll6:
		refuse("it has no IPv6 link-local address, with router advertisements on")
	}
	if c.IPv6.Mode != "static" && c.IPv6.Gateway != "" {
		refuse("it has an IPv6 gateway without a fixed IPv6 address")
	}
	return c, why
}

func str(v string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v} }

func flowList(vs []string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
	for _, v := range vs {
		n.Content = append(n.Content, str(v))
	}
	return n
}

// toNetplan rewrites the entry n with c, in place: the settings byonas
// handles change, the rest stays where it is.
func toNetplan(n *yaml.Node, c Config) {
	// An entry that was {} (a port of a bond) gets its settings in block
	// style, like the rest of the file.
	n.Style &^= yaml.FlowStyle
	set := func(k string, v *yaml.Node, keep bool) {
		if keep {
			mapSet(n, k, v)
		} else {
			mapDel(n, k)
		}
	}
	boolNode := func(b bool) *yaml.Node {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(b)}
	}
	set("dhcp4", boolNode(true), c.IPv4.Mode == "dhcp")
	if c.IPv6.Mode != "auto" {
		mapDel(n, "dhcp6")
	}
	set("accept-ra", boolNode(false), c.IPv6.Mode != "auto")
	set("link-local", flowList(nil), c.IPv6.Mode == "off")
	addrs := append(slices.Clone(c.IPv4.Addresses), c.IPv6.Addresses...)
	set("addresses", flowList(addrs), len(addrs) > 0)
	mapDel(n, "gateway4")
	mapDel(n, "gateway6")
	routes := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	for _, g := range []string{c.IPv4.Gateway, c.IPv6.Gateway} {
		if g != "" {
			routes.Content = append(routes.Content, &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map",
				Content: []*yaml.Node{str("to"), str("default"), str("via"), str(g)}})
		}
	}
	set("routes", routes, len(routes.Content) > 0)
	ns := mapGet(n, "nameservers")
	if ns == nil && len(c.DNS) > 0 {
		ns = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		mapSet(n, "nameservers", ns)
	}
	if ns != nil {
		if len(c.DNS) > 0 {
			mapSet(ns, "addresses", flowList(c.DNS))
		} else {
			mapDel(ns, "addresses")
		}
		if len(ns.Content) == 0 {
			mapDel(n, "nameservers")
		}
	}
	set("mtu", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.Itoa(c.MTU)}, c.MTU > 0)
}

func encodeYAML(doc *yaml.Node) ([]byte, error) {
	var b bytes.Buffer
	e := yaml.NewEncoder(&b)
	e.SetIndent(2)
	if err := e.Encode(doc); err != nil {
		return nil, err
	}
	if err := e.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// netplanConfig is the Config of an interface netplan sets up, under id.
func (m *Manager) netplanConfig(name, mac, id string) Config {
	c := Config{Interface: name, MAC: mac, Stack: "netplan", IPv4: Family{Mode: "off", Addresses: []string{}}, IPv6: Family{Mode: "off", Addresses: []string{}}, DNS: []string{}}
	f, why := m.netplanFile(id)
	if why != "" {
		c.File, c.Why = f.path, why
		return c
	}
	n, sec := npEntry(&f.doc, id)
	got, why := fromNetplan(n, name)
	got.MAC, got.Stack, got.File, got.id = mac, "netplan", f.path, id
	if sec == "bonds" {
		got.Kind = "bond"
		if got.Bond == nil {
			got.Bond = &Bond{Mode: "balance-rr", Ports: []string{}}
		}
	}
	got.Editable, got.Why = why == "", why
	if got.Editable {
		got.Writer = "netplan"
	}
	return got
}

// netplanFile is the one file that defines the entry id; why says why
// byonas would not change it.
func (m *Manager) netplanFile(id string) (npFile, string) {
	var with []npFile
	for _, f := range m.netplanFiles() {
		if f.err != nil {
			return f, "netplan file " + f.path + " does not read: " + f.err.Error()
		}
		if r := mapGet(mapGet(root(&f.doc), "network"), "renderer"); r != nil && r.Value != "networkd" {
			return f, "netplan hands the network to " + r.Value + " in " + f.path
		}
		if n, _ := npEntry(&f.doc, id); n != nil {
			with = append(with, f)
		}
	}
	switch {
	case len(with) == 0:
		return npFile{}, "no netplan file names " + id + " under ethernets or bonds"
	case len(with) > 1:
		return with[0], "netplan files " + with[0].path + " and " + with[1].path + " both set it up"
	case filepath.Dir(with[0].path) != m.NetplanDirs[1]:
		return with[0], "its netplan file is not in " + m.NetplanDirs[1] + ", where byonas would change it"
	}
	n, _ := npEntry(&with[0].doc, id)
	if r := mapGet(n, "renderer"); r != nil && r.Value != "networkd" {
		return with[0], "netplan hands it to " + r.Value
	}
	return with[0], ""
}

// netplanPlan writes c in the entry's file, after netplan generate found
// the result in order.
func (m *Manager) netplanPlan(ctx context.Context, cur, c Config, id string) (plan, error) {
	f, why := m.netplanFile(id)
	if why != "" {
		return plan{}, rpc.BadRequest("%s", why)
	}
	n, _ := npEntry(&f.doc, id)
	toNetplan(n, c)
	data, err := encodeYAML(&f.doc)
	if err != nil {
		return plan{}, err
	}
	if err := m.netplanTry(ctx, f.path, data); err != nil {
		return plan{}, err
	}
	i := c.Interface
	return oneFile(i, f.path, data, 0o600,
		"netplan generate && networkctl reload && networkctl reconfigure "+i,
		[]string{"netplan generate", "networkctl reload", "networkctl reconfigure " + i}), nil
}

// netplanTry has netplan generate read all its files with data in place of
// file, in a scratch root, and returns what it refuses.
func (m *Manager) netplanTry(ctx context.Context, file string, data []byte) error {
	dir, err := os.MkdirTemp("", "byonas-netplan-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	etc := filepath.Join(dir, "etc", "netplan")
	if err := os.MkdirAll(etc, 0o700); err != nil {
		return err
	}
	for _, f := range m.netplanFiles() {
		b, err := os.ReadFile(f.path)
		if f.path == file {
			b, err = data, nil
		}
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(etc, filepath.Base(f.path)), b, 0o600); err != nil {
			return err
		}
	}
	if out, err := m.run(ctx, "netplan", "generate", "--root-dir", dir); err != nil {
		return rpc.BadRequest("netplan refuses the change: %v %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
