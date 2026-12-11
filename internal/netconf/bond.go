package netconf

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// A bond joins two or more ports into one interface, with the addresses
// on the bond. byonas writes it in the stack its ports are in: a .netdev
// and .network files for networkd, an entry under bonds for netplan, a
// stanza with bond- options for ifupdown (with ifenslave).

// Bond is the mode and the ports of a bond.
type Bond struct {
	Mode  string   `json:"mode"`
	Ports []string `json:"ports"`
}

// bondModes are the modes byonas writes: active-backup works with any
// switch, 802.3ad (LACP) needs a switch that takes part, balance-alb
// spreads traffic without one.
var bondModes = []string{"active-backup", "802.3ad", "balance-alb"}

// BondArgs are the arguments of netconf.bond: a bond to make or change,
// with the addresses it gets.
type BondArgs struct {
	Name  string   `json:"name"`
	Mode  string   `json:"mode"`
	Ports []string `json:"ports"`
	IPv4  Family   `json:"ipv4"`
	IPv6  Family   `json:"ipv6"`
	DNS   []string `json:"dns"`
	MTU   int      `json:"mtu"`
}

// NameArgs are the arguments of netconf.unbond.
type NameArgs struct {
	Name string `json:"name"`
}

// networkdBond is the Config of a bond networkd sets up, from its .netdev
// and .network files, or netplan through networkd.
func (m *Manager) networkdBond(l link, c Config) Config {
	c.Kind, c.Bond = "bond", &Bond{Ports: []string{}}
	file := l.NetworkFile
	switch {
	case strings.HasPrefix(file, "/run/systemd/network/10-netplan-") && strings.HasSuffix(file, ".network"):
		id := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(file), "10-netplan-"), ".network")
		got := m.netplanConfig(l.Name, c.MAC, id)
		got.Kind = "bond"
		if got.Bond == nil {
			got.Bond = c.Bond
		}
		return got
	}
	netdev := m.findNetdev(l.Name)
	if l.noNetworkd || file == "" || netdev == "" {
		c.Why = "no network file sets this bond up: it was made by hand"
		return c
	}
	c.Stack, c.File, c.netdev = "networkd", file, netdev
	b, err := os.ReadFile(file)
	if err != nil {
		c.Why = err.Error()
		return c
	}
	nd, err := os.ReadFile(netdev)
	if err != nil {
		c.Why = err.Error()
		return c
	}
	got, why := fromNetworkd(string(b), l.Name, c.MAC)
	name, mode, ndWhy := fromNetdev(string(nd))
	got.Interface, got.MAC, got.Stack, got.File, got.netdev = c.Interface, c.MAC, c.Stack, c.File, c.netdev
	got.Kind, got.Bond = "bond", &Bond{Mode: mode, Ports: []string{}}
	in := func(f string) bool { return strings.HasPrefix(f, m.NetworkDir+"/") }
	switch {
	case why != "":
	case ndWhy != "":
		why = ndWhy
	case name != l.Name:
		why = "its .netdev names " + name
	case !in(file) || !in(netdev):
		why = "its files are not in " + m.NetworkDir + ", where byonas would change them"
	}
	got.Editable, got.Why = why == "", why
	if got.Editable {
		got.Writer = "networkd"
	}
	return got
}

// findNetdev is the .netdev file networkd makes the device name from, or
// "": the first by file name, as networkd reads them, of those naming it.
// networkctl names it only in its text output.
func (m *Manager) findNetdev(name string) string {
	dirs := m.NetdevDirs
	if dirs == nil {
		dirs = []string{m.NetworkDir}
	}
	byBase := map[string]string{}
	var bases []string
	for _, d := range dirs {
		paths, _ := filepath.Glob(filepath.Join(d, "*.netdev"))
		for _, p := range paths {
			if _, ok := byBase[filepath.Base(p)]; !ok {
				byBase[filepath.Base(p)] = p
				bases = append(bases, filepath.Base(p))
			}
		}
	}
	slices.Sort(bases)
	for _, b := range bases {
		text, err := os.ReadFile(byBase[b])
		if err != nil {
			continue
		}
		for _, s := range parseUnit(string(text)).sections {
			if s.name == "NetDev" && slices.Contains(s.keys, keyValue{"Name", name}) {
				return byBase[b]
			}
		}
	}
	return ""
}

// HandleBond is netconf.bond: it makes a bond of ports, or changes one,
// and loads it with the rollback armed, as netconf.set does.
func (m *Manager) HandleBond(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[BondArgs](raw)
	if err != nil {
		return nil, err
	}
	c := Config{Interface: a.Name, Kind: "bond", IPv4: a.IPv4, IPv6: a.IPv6, DNS: a.DNS, MTU: a.MTU}
	normalize(&c)
	if err := check(c); err != nil {
		return nil, err
	}
	if !slices.Contains(bondModes, a.Mode) {
		return nil, rpc.BadRequest("the mode of a bond is %s", strings.Join(bondModes, ", "))
	}
	if len(a.Ports) < 2 || len(a.Ports) > 8 {
		return nil, rpc.BadRequest("a bond has 2 to 8 ports")
	}
	for i, p := range a.Ports {
		if !ifName.MatchString(p) || p == a.Name || slices.Contains(a.Ports[:i], p) {
			return nil, rpc.BadRequest("%q is not a port the bond can have twice, or at all", p)
		}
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
	find := func(name string) *Config {
		if i := slices.IndexFunc(all, func(x Config) bool { return x.Interface == name }); i >= 0 {
			return &all[i]
		}
		return nil
	}
	cur := find(a.Name)
	switch {
	case cur != nil && cur.Kind != "bond":
		return nil, rpc.BadRequest("%s is a port, not a bond", a.Name)
	case cur != nil && !cur.Editable:
		return nil, rpc.BadRequest("byonas leaves %s alone: %s", a.Name, cur.Why)
	}
	var ports, leaving []Config
	for _, name := range a.Ports {
		p := find(name)
		switch {
		case p == nil:
			return nil, rpc.BadRequest("there is no ethernet port %s", name)
		case p.Kind == "bond":
			return nil, rpc.BadRequest("%s is a bond itself", name)
		case p.Master != "" && p.Master != a.Name:
			return nil, rpc.BadRequest("%s is a port of %s already", name, p.Master)
		case p.Master == "" && !p.Editable:
			return nil, rpc.BadRequest("byonas leaves %s alone: %s", name, p.Why)
		}
		ports = append(ports, *p)
	}
	// The bond goes in the stack of its ports. A port nothing sets up yet
	// can join networkd or ifupdown; netplan needs an entry for it.
	writer := ""
	if cur != nil {
		writer = cur.Writer
	}
	for _, p := range ports {
		if writer == "" && p.Master == "" && p.Stack != "" {
			writer = p.Writer
		}
	}
	if writer == "" {
		writer = ports[0].Writer
	}
	for _, p := range ports {
		fits := p.Master == a.Name || p.Writer == writer || (p.Stack == "" && (writer == "networkd" || (writer == "ifupdown" && m.ifupdownInstalled())))
		if !fits {
			return nil, rpc.BadRequest("%s is set up by %s, the bond would be in %s: the ports of a bond are in one stack", p.Interface, p.Stack, writer)
		}
	}
	if cur != nil {
		for _, name := range cur.Bond.Ports {
			if p := find(name); p != nil && !slices.Contains(a.Ports, name) {
				leaving = append(leaving, *p)
			}
		}
	}
	var p plan
	switch writer {
	case "networkd":
		p, err = m.networkdBondPlan(cur, c, a.Mode, ports, leaving)
	case "netplan":
		p, err = m.netplanBondPlan(ctx, cur, c, a.Mode, ports, leaving)
	case "ifupdown":
		p, err = m.ifupdownBondPlan(cur, c, a.Mode, ports, leaving)
	default:
		err = rpc.BadRequest("byonas cannot make a bond in the stack of %s", a.Ports[0])
	}
	if err != nil {
		return nil, err
	}
	res, err := m.change(ctx, p)
	if err != nil {
		return nil, err
	}
	m.Log.Info("bond change waits for confirmation", "bond", a.Name, "mode", a.Mode, "ports", strings.Join(a.Ports, " "), "stack", writer)
	return res, nil
}

// HandleUnbond is netconf.unbond: the bond goes, its first port takes its
// addresses, the others are left without a setup.
func (m *Manager) HandleUnbond(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[NameArgs](raw)
	if err != nil {
		return nil, err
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
	i := slices.IndexFunc(all, func(x Config) bool { return x.Interface == a.Name && x.Kind == "bond" })
	if i < 0 {
		return nil, rpc.BadRequest("there is no bond %s", a.Name)
	}
	cur := all[i]
	if !cur.Editable {
		return nil, rpc.BadRequest("byonas leaves %s alone: %s", a.Name, cur.Why)
	}
	var ports []Config
	for _, name := range cur.Bond.Ports {
		if j := slices.IndexFunc(all, func(x Config) bool { return x.Interface == name }); j >= 0 {
			ports = append(ports, all[j])
		}
	}
	if len(ports) == 0 {
		return nil, rpc.BadRequest("bond %s has no ports to give its addresses to", a.Name)
	}
	var p plan
	switch cur.Writer {
	case "networkd":
		p, err = m.networkdUnbondPlan(cur, ports)
	case "netplan":
		p, err = m.netplanUnbondPlan(ctx, cur, ports)
	case "ifupdown":
		p, err = m.ifupdownUnbondPlan(cur, ports)
	default:
		err = rpc.BadRequest("byonas cannot take bond %s apart", a.Name)
	}
	if err != nil {
		return nil, err
	}
	res, err := m.change(ctx, p)
	if err != nil {
		return nil, err
	}
	m.Log.Info("bond removal waits for confirmation", "bond", a.Name, "addresses to", ports[0].Interface)
	return res, nil
}

// normalize gives a Config empty lists in place of none.
func normalize(c *Config) {
	for _, f := range []*Family{&c.IPv4, &c.IPv6} {
		if f.Addresses == nil {
			f.Addresses = []string{}
		}
	}
	if c.DNS == nil {
		c.DNS = []string{}
	}
}

// addressesFor is the bond's address setup, for one of its ports.
func addressesFor(bond Config, port string) Config {
	c := Config{Interface: port, IPv4: bond.IPv4, IPv6: bond.IPv6, DNS: bond.DNS, MTU: bond.MTU}
	normalize(&c)
	return c
}

// bare is the setup of a port that leaves a bond: no address of its own
// but the IPv6 link-local one.
func bare(port string) Config {
	return Config{Interface: port, IPv4: Family{Mode: "off", Addresses: []string{}}, IPv6: Family{Mode: "auto", Addresses: []string{}}, DNS: []string{}}
}

// reloadBond is the shell that has networkd make the bond name again and
// take its ports in. The old bond goes first: the kernel does not change
// the mode of a bond with ports. networkd needs a moment to let go of the
// deleted device, else it does not make it again: so a pause, and one more
// try when the bond is not there.
func reloadBond(name, before, ports string) string {
	load := before + "networkctl reload && networkctl reconfigure " + ports
	return "ip link delete " + name + " 2>/dev/null && sleep 1; " + load +
		" && { ip link show " + name + " >/dev/null 2>&1 || { sleep 2; " + load + " && ip link show " + name + " >/dev/null; }; }"
}

// up raises the ports again: a port taken out of a bond stays down.
func up(lists ...[]Config) []string {
	var out []string
	for _, n := range names(lists...) {
		out = append(out, "ip link set dev "+n+" up")
	}
	return out
}

func names(lists ...[]Config) []string {
	var out []string
	for _, l := range lists {
		for _, c := range l {
			out = append(out, c.Interface)
		}
	}
	return out
}

// networkdPortFile is where byonas writes a port's .network: its own file
// when that is in /etc/systemd/network, else a file of byonas's own, which
// goes before what systemd or a package ships.
func (m *Manager) networkdPortFile(p Config) (path string, match []keyValue, header []string, own bool) {
	if p.Stack == "networkd" && strings.HasPrefix(p.File, m.NetworkDir+"/") {
		if b, err := os.ReadFile(p.File); err == nil {
			f := parseUnit(string(b))
			return p.File, matchOf(string(b)), f.header, strings.HasPrefix(filepath.Base(p.File), "10-byonas-")
		}
	}
	return filepath.Join(m.NetworkDir, "10-byonas-"+p.Interface+".network"), nil, []string{"# Written by byonas for " + p.Interface + "."}, true
}

// networkdBondPlan writes the bond's .netdev and .network and a .network
// per port. The bond is deleted before networkd loads it again: the
// kernel does not change the mode of a bond with ports.
func (m *Manager) networkdBondPlan(cur *Config, c Config, mode string, ports, leaving []Config) (plan, error) {
	name := c.Interface
	netdev := filepath.Join(m.NetworkDir, "10-byonas-"+name+".netdev")
	network := filepath.Join(m.NetworkDir, "10-byonas-"+name+".network")
	header := []string{"# Written by byonas for the bond " + name + "."}
	ndHeader, match, kept := header, []keyValue(nil), []unitSection(nil)
	if cur != nil {
		netdev, network = cur.netdev, cur.File
		if b, err := os.ReadFile(netdev); err == nil {
			ndHeader = parseUnit(string(b)).header
		}
		if b, err := os.ReadFile(network); err == nil {
			match, header, kept = matchOf(string(b)), parseUnit(string(b)).header, keptOf(string(b))
		}
	}
	files := []planFile{
		{path: network, data: []byte(toNetworkd(c, match, header, kept))},
		{path: netdev, data: []byte(toNetdev(name, ports[0].MAC, mode, ndHeader))},
	}
	for _, p := range ports {
		path, match, header, _ := m.networkdPortFile(p)
		files = append(files, planFile{path: path, data: []byte(toBondPort(p.Interface, name, match, header))})
	}
	for _, p := range leaving {
		path, match, header, own := m.networkdPortFile(p)
		f := planFile{path: path}
		if !own {
			f.data = []byte(toNetworkd(bare(p.Interface), match, header, nil))
		}
		files = append(files, f)
	}
	all := strings.Join(names(ports, leaving), " ")
	return plan{iface: name, files: files, apply: reloadBond(name, "", all),
		restore: append(append([]string{"ip link delete " + name + " 2>/dev/null && sleep 1"}, up(ports, leaving)...), "networkctl reload", "networkctl reconfigure "+all)}, nil
}

// networkdUnbondPlan removes the bond's files; the first port gets its
// addresses.
func (m *Manager) networkdUnbondPlan(cur Config, ports []Config) (plan, error) {
	name := cur.Interface
	files := []planFile{{path: cur.File}, {path: cur.netdev}}
	for i, p := range ports {
		path, match, header, own := m.networkdPortFile(p)
		f := planFile{path: path}
		switch {
		case i == 0:
			f.data = []byte(toNetworkd(addressesFor(cur, p.Interface), match, header, nil))
		case !own:
			f.data = []byte(toNetworkd(bare(p.Interface), match, header, nil))
		}
		files = append(files, f)
	}
	all := strings.Join(names(ports), " ")
	return plan{iface: name, files: files,
		apply:   "ip link delete " + name + " 2>/dev/null; networkctl reload && networkctl reconfigure " + all,
		restore: []string{"networkctl reload", "networkctl reconfigure " + all}}, nil
}

// netplanAddressKeys are what makes the address setup of a netplan entry:
// a port that joins a bond loses them.
var netplanAddressKeys = []string{"dhcp4", "dhcp6", "accept-ra", "link-local", "addresses", "gateway4", "gateway6", "routes", "nameservers", "mtu"}

// netplanBondFile is the one netplan file with the entries of the ports
// (and of the bond, when it is there).
func (m *Manager) netplanBondFile(cur *Config, ports []Config) (npFile, error) {
	var f npFile
	ids := names(ports)
	if cur != nil {
		ids = append([]string{cur.id}, ids...)
	}
	for i, p := range ports {
		if p.id == "" {
			return npFile{}, rpc.BadRequest("netplan does not set up %s", p.Interface)
		}
		ids[len(ids)-len(ports)+i] = p.id
	}
	for _, id := range ids {
		g, why := m.netplanFile(id)
		if why != "" {
			return npFile{}, rpc.BadRequest("%s", why)
		}
		if f.path != "" && g.path != f.path {
			return npFile{}, rpc.BadRequest("the ports and the bond are in more than one netplan file (%s, %s): byonas writes a bond in one", f.path, g.path)
		}
		f = g
	}
	return f, nil
}

// netplanBondPlan puts the bond under bonds, in the file of its ports,
// whose entries lose their addresses.
func (m *Manager) netplanBondPlan(ctx context.Context, cur *Config, c Config, mode string, ports, leaving []Config) (plan, error) {
	name := c.Interface
	f, err := m.netplanBondFile(cur, append(slices.Clone(ports), leaving...))
	if err != nil {
		return plan{}, err
	}
	for _, p := range append(slices.Clone(ports), leaving...) {
		n, _ := npEntry(&f.doc, p.id)
		for _, k := range netplanAddressKeys {
			mapDel(n, k)
		}
	}
	nw := mapGet(root(&f.doc), "network")
	bonds := mapGet(nw, "bonds")
	if bonds == nil {
		bonds = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		mapSet(nw, "bonds", bonds)
	}
	id := name
	if cur != nil {
		id = cur.id
	}
	b := mapGet(bonds, id)
	if b == nil {
		b = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		mapSet(bonds, id, b)
	}
	var ids []string
	for _, p := range ports {
		ids = append(ids, p.id)
	}
	mapSet(b, "interfaces", flowList(ids))
	if mapGet(b, "macaddress") == nil && ports[0].MAC != "" {
		mapSet(b, "macaddress", str(ports[0].MAC))
	}
	params := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	mapSet(params, "mode", str(mode))
	mapSet(params, "mii-monitor-interval", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: "100"})
	if mode == "802.3ad" {
		mapSet(params, "lacp-rate", str("fast"))
		mapSet(params, "transmit-hash-policy", str("layer3+4"))
	}
	mapSet(b, "parameters", params)
	toNetplan(b, c)
	data, err := encodeYAML(&f.doc)
	if err != nil {
		return plan{}, err
	}
	if err := m.netplanTry(ctx, f.path, data); err != nil {
		return plan{}, err
	}
	all := strings.Join(names(ports, leaving), " ")
	return plan{iface: name, files: []planFile{{path: f.path, data: data, mode: 0o600}}, apply: reloadBond(name, "netplan generate && ", all),
		restore: append(append([]string{"ip link delete " + name + " 2>/dev/null && sleep 1"}, up(ports, leaving)...), "netplan generate", "networkctl reload", "networkctl reconfigure "+all)}, nil
}

// netplanUnbondPlan takes the bond out of bonds; the first port's entry
// gets its addresses.
func (m *Manager) netplanUnbondPlan(ctx context.Context, cur Config, ports []Config) (plan, error) {
	name := cur.Interface
	f, err := m.netplanBondFile(&cur, ports)
	if err != nil {
		return plan{}, err
	}
	nw := mapGet(root(&f.doc), "network")
	bonds := mapGet(nw, "bonds")
	mapDel(bonds, cur.id)
	if len(bonds.Content) == 0 {
		mapDel(nw, "bonds")
	}
	n, _ := npEntry(&f.doc, ports[0].id)
	toNetplan(n, addressesFor(cur, ports[0].Interface))
	data, err := encodeYAML(&f.doc)
	if err != nil {
		return plan{}, err
	}
	if err := m.netplanTry(ctx, f.path, data); err != nil {
		return plan{}, err
	}
	all := strings.Join(names(ports), " ")
	return plan{iface: name, files: []planFile{{path: f.path, data: data, mode: 0o600}},
		apply:   "ip link delete " + name + " 2>/dev/null; netplan generate && networkctl reload && networkctl reconfigure " + all,
		restore: []string{"netplan generate", "networkctl reload", "networkctl reconfigure " + all}}, nil
}

// ifupdownBondFile is the file the bond goes in: its own, else the one
// with the ports' stanzas, else /etc/network/interfaces.
func (m *Manager) ifupdownBondFile(cur *Config, ports []Config) (string, error) {
	path := ""
	if cur != nil {
		path = cur.File
	}
	for _, p := range ports {
		files, _ := m.ifupdownFiles(p.Interface)
		for _, f := range files {
			if len(f.stanzas) == 0 {
				continue
			}
			if path != "" && f.path != path {
				return "", rpc.BadRequest("the stanzas of the ports are in more than one file (%s, %s): byonas writes a bond in one", path, f.path)
			}
			path = f.path
		}
	}
	if path == "" {
		path = m.Interfaces
	}
	return path, nil
}

// ifupdownBondPlan writes the bond's stanzas, with its bond- options,
// where the ports' stanzas were: ifenslave enslaves the ports when the
// bond comes up.
func (m *Manager) ifupdownBondPlan(cur *Config, c Config, mode string, ports, leaving []Config) (plan, error) {
	if !m.ifenslave() {
		return plan{}, rpc.BadRequest("ifupdown makes bonds with the ifenslave package, which is not installed. On the NAS, as root: apt install ifenslave")
	}
	if err := checkIfupdown(c); err != nil {
		return plan{}, rpc.BadRequest("%s", err)
	}
	if len(c.DNS) > 0 && (cur == nil || !slices.Equal(c.DNS, cur.DNS)) && !m.dnsHook() {
		return plan{}, rpc.BadRequest("ifupdown hands DNS servers on only through resolvconf or systemd-resolved, and neither is installed: install resolvconf, or leave the DNS servers empty")
	}
	all := append(slices.Clone(ports), leaving...)
	path, err := m.ifupdownBondFile(cur, all)
	if err != nil {
		return plan{}, err
	}
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return plan{}, err
	}
	text := string(b)
	for _, p := range all {
		text = dropIface(parseIfupdown(path, text, p.Interface), p.Interface)
	}
	name := c.Interface
	extra := []keyValue{{"bond-slaves", strings.Join(names(ports), " ")}, {"bond-mode", mode}, {"bond-miimon", "100"}}
	if mode == "802.3ad" {
		extra = append(extra, keyValue{"bond-lacp-rate", "fast"}, keyValue{"bond-xmit-hash-policy", "layer3+4"})
	}
	data := toIfupdown(parseIfupdown(path, text, name), c, "auto", extra)
	var apply strings.Builder
	restore := []string{"ifdown --force -i {new} " + name + " 2>/dev/null", "ip link delete " + name + " 2>/dev/null"}
	for _, p := range all {
		apply.WriteString("ifdown --force -i {old} " + p.Interface + " 2>/dev/null; ip address flush dev " + p.Interface + " scope global; ")
		restore = append(restore, "ip address flush dev "+p.Interface+" scope global", "ifup "+p.Interface+" 2>/dev/null")
	}
	apply.WriteString("ifdown --force -i {old} " + name + " 2>/dev/null; ip link delete " + name + " 2>/dev/null; ifup " + name)
	restore = append(restore, "ifup "+name+" 2>/dev/null")
	return plan{iface: name, files: []planFile{{path: path, data: []byte(data)}}, apply: apply.String(), restore: restore}, nil
}

// ifupdownUnbondPlan drops the bond's stanzas (and any of its ports); the
// first port gets stanzas with the bond's addresses.
func (m *Manager) ifupdownUnbondPlan(cur Config, ports []Config) (plan, error) {
	first := addressesFor(cur, ports[0].Interface)
	if err := checkIfupdown(first); err != nil {
		return plan{}, rpc.BadRequest("%s", err)
	}
	path := cur.File
	b, err := os.ReadFile(path)
	if err != nil {
		return plan{}, err
	}
	name := cur.Interface
	text := dropIface(parseIfupdown(path, string(b), name), name)
	for _, p := range ports {
		text = dropIface(parseIfupdown(path, text, p.Interface), p.Interface)
	}
	text = toIfupdown(parseIfupdown(path, text, first.Interface), first, "allow-hotplug", nil)
	f := first.Interface
	return plan{iface: name, files: []planFile{{path: path, data: []byte(text)}},
		apply:   "ifdown --force -i {old} " + name + " 2>/dev/null; ip link delete " + name + " 2>/dev/null; ifup " + f,
		restore: []string{"ifdown --force -i {new} " + f + " 2>/dev/null", "ip address flush dev " + f + " scope global", "ifup " + name + " 2>/dev/null"}}, nil
}
