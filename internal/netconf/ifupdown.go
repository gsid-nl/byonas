package netconf

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ifupdown keeps its setup in /etc/network/interfaces and the files that
// sources, the Debian installer's default: per interface an "iface <name>
// inet <method>" stanza and an "iface <name> inet6 <method>" one, each
// followed by its options, and an auto or allow-hotplug line that raises
// it at boot.

var stanzaWord = regexp.MustCompile(`^(iface|mapping|auto|allow-\S+|source|source-directory|rename|no-auto-down|no-scripts)(\s|$)`)

// ifStanza is one iface stanza of the interface.
type ifStanza struct {
	family, method string
	start, end     int        // its lines [start, end): the iface line through the last option
	opts           []keyValue // in order
	comments       []string   // comment lines among the options
	indent         string     // of its options
}

// ifupdownFile is one file of ifupdown as far as one interface goes.
type ifupdownFile struct {
	path    string
	lines   []string
	stanzas []ifStanza
	marked  bool   // an auto or allow- line names the interface
	odd     string // why byonas would not rewrite its stanzas
}

func (f ifupdownFile) mentions() bool { return f.marked || len(f.stanzas) > 0 || f.odd != "" }

// parseIfupdown reads what text says about the interface name.
func parseIfupdown(path, text, name string) ifupdownFile {
	f := ifupdownFile{path: path, lines: strings.Split(strings.TrimSuffix(text, "\n"), "\n")}
	odd := func(format string, a ...any) {
		if f.odd == "" {
			f.odd = fmt.Sprintf(format, a...)
		}
	}
	for i := 0; i < len(f.lines); i++ {
		t := strings.TrimSpace(f.lines[i])
		if !stanzaWord.MatchString(t) {
			continue
		}
		words := strings.Fields(t)
		switch {
		case words[0] == "auto" || strings.HasPrefix(words[0], "allow-"):
			if slices.Contains(words[1:], name) {
				f.marked = true
			}
		case words[0] == "mapping":
			if slices.Contains(words[1:], name) {
				odd("line %d maps it to another setup", i+1)
			}
		case words[0] == "iface" && len(words) > 1 && words[1] == name:
			if len(words) != 4 {
				odd("line %d is an iface line byonas does not read", i+1)
			}
			s := ifStanza{start: i, end: i + 1}
			if len(words) > 3 {
				s.family, s.method = words[2], words[3]
			}
			var comments []string
			j := i + 1
			for ; j < len(f.lines); j++ {
				o := strings.TrimSpace(f.lines[j])
				if stanzaWord.MatchString(o) {
					break
				}
				switch {
				case o == "":
				case o[0] == '#':
					comments = append(comments, f.lines[j])
				case strings.HasSuffix(o, `\`):
					odd("line %d goes on on the next line", j+1)
				default:
					k, v, _ := strings.Cut(o, " ")
					if s.indent == "" {
						s.indent = f.lines[j][:len(f.lines[j])-len(strings.TrimLeft(f.lines[j], " \t"))]
					}
					s.opts = append(s.opts, keyValue{k, strings.TrimSpace(v)})
					// Comments up to here are among the options; the
					// ones after the last option belong to what follows.
					s.comments = append(s.comments, comments...)
					comments = nil
					s.end = j + 1
				}
			}
			f.stanzas = append(f.stanzas, s)
			i = s.end - 1
		}
	}
	return f
}

// ifupdownKeys are the options byonas reads and writes, per family and
// method. dns-search and dns-domain it keeps as they are. A bond (with
// ifenslave) has its bond- options in one of its stanzas; a port of a
// bond may have an "inet manual" stanza that names the bond.
var ifupdownKeys = map[string][]string{
	"inet static":  {"address", "netmask", "gateway", "dns-nameservers", "dns-search", "dns-domain", "mtu"},
	"inet dhcp":    {"dns-nameservers", "dns-search", "dns-domain"},
	"inet6 auto":   {"dns-nameservers", "dns-search", "dns-domain"},
	"inet6 static": {"address", "netmask", "gateway", "dns-nameservers", "dns-search", "dns-domain", "mtu"},
	"inet manual":  {"bond-master"},
}

var bondOptions = []string{"bond-slaves", "bond-mode", "bond-miimon", "bond-xmit-hash-policy", "bond-lacp-rate"}

// kernelModes are the bond modes by their number, as ifenslave also takes
// them.
var kernelModes = []string{"balance-rr", "active-backup", "balance-xor", "broadcast", "802.3ad", "balance-tlb", "balance-alb"}

// fromIfupdown reads the stanzas of f as the Config of the interface name.
// why is not empty when byonas would not rewrite them.
func fromIfupdown(f ifupdownFile, name string) (c Config, why string) {
	c = Config{Interface: name, IPv4: Family{Mode: "off", Addresses: []string{}}, IPv6: Family{Mode: "auto", Addresses: []string{}}, DNS: []string{}}
	refuse := func(format string, a ...any) {
		if why == "" {
			why = fmt.Sprintf(format, a...)
		}
	}
	if f.odd != "" {
		refuse("%s", f.odd)
	}
	if len(f.stanzas) == 0 {
		refuse("an auto line names it, but no iface stanza sets it up")
	}
	seen := map[string]bool{}
	for _, s := range f.stanzas {
		keys, ok := ifupdownKeys[s.family+" "+s.method]
		if !ok {
			refuse("iface %s %s %s is a setup byonas does not handle", name, s.family, s.method)
			continue
		}
		if seen[s.family] {
			refuse("it has two %s stanzas", s.family)
		}
		seen[s.family] = true
		fam, is4 := &c.IPv4, s.family == "inet"
		if !is4 {
			fam = &c.IPv6
		}
		fam.Mode = s.method
		if s.method == "manual" {
			fam.Mode = "off"
		}
		var addrs []string
		mask := ""
		for _, o := range s.opts {
			if !slices.Contains(keys, o.key) && (s.method == "manual" || !slices.Contains(bondOptions, o.key)) {
				refuse("it sets %s for %s %s, which byonas does not handle", o.key, s.family, s.method)
				continue
			}
			if strings.HasPrefix(o.key, "bond-") && o.key != "bond-master" {
				c.Kind = "bond"
				if c.Bond == nil {
					c.Bond = &Bond{Mode: "balance-rr", Ports: []string{}}
				}
			}
			switch o.key {
			case "bond-master":
				c.Master = o.value
			case "bond-slaves":
				if o.value != "none" {
					c.Bond.Ports = strings.Fields(o.value)
				}
			case "bond-mode":
				c.Bond.Mode = o.value
				if n, err := strconv.Atoi(o.value); err == nil && n >= 0 && n < len(kernelModes) {
					c.Bond.Mode = kernelModes[n]
				}
			case "address":
				addrs = append(addrs, o.value)
			case "netmask":
				mask = o.value
			case "gateway":
				g, err := netip.ParseAddr(o.value)
				if err != nil || g.Is4() != is4 || fam.Gateway != "" {
					refuse("gateway %s is not one %s gateway", o.value, s.family)
					continue
				}
				fam.Gateway = g.String()
			case "dns-nameservers":
				for _, d := range strings.Fields(o.value) {
					a, err := netip.ParseAddr(d)
					if err != nil {
						refuse("dns-nameservers %s is not a plain address", d)
						continue
					}
					if !slices.Contains(c.DNS, a.String()) {
						c.DNS = append(c.DNS, a.String())
					}
				}
			case "mtu":
				n, err := strconv.Atoi(o.value)
				if err != nil || (c.MTU != 0 && c.MTU != n) {
					refuse("mtu %s is not one number of bytes", o.value)
				}
				c.MTU = n
			}
		}
		if mask != "" && len(addrs) != 1 {
			refuse("a netmask with %d addresses", len(addrs))
		}
		for _, a := range addrs {
			if !strings.Contains(a, "/") {
				bits, ok := maskBits(mask, is4)
				if !ok {
					refuse("address %s has no prefix length", a)
					continue
				}
				a += "/" + strconv.Itoa(bits)
			}
			p, err := netip.ParsePrefix(a)
			if err != nil || p.Addr().Is4() != is4 {
				refuse("address %s is not an %s address with a prefix length", a, s.family)
				continue
			}
			fam.Addresses = append(fam.Addresses, p.String())
		}
		if s.method == "static" && len(fam.Addresses) == 0 {
			refuse("its %s static stanza has no address", s.family)
		}
	}
	if seen["inet"] && c.IPv4.Mode == "off" && c.Master == "" {
		refuse("iface %s inet manual does not name a bond", name)
	}
	return c, why
}

// maskBits turns a netmask option into a prefix length: 255.255.255.0 or
// 24 for IPv4, 64 for IPv6.
func maskBits(mask string, is4 bool) (int, bool) {
	if n, err := strconv.Atoi(mask); err == nil {
		max := 128
		if is4 {
			max = 32
		}
		return n, n > 0 && n <= max
	}
	a, err := netip.ParseAddr(mask)
	if err != nil || !a.Is4() || !is4 {
		return 0, false
	}
	b := a.As4()
	n := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	bits := 0
	for n&0x80000000 != 0 {
		bits++
		n <<= 1
	}
	return bits, n == 0
}

// checkIfupdown refuses what ifupdown cannot do.
func checkIfupdown(c Config) error {
	if c.IPv6.Mode == "off" {
		return fmt.Errorf("ifupdown has no way to switch IPv6 off for one port: choose automatic or fixed")
	}
	if c.MTU != 0 && c.IPv4.Mode != "static" && c.IPv6.Mode != "static" {
		return fmt.Errorf("ifupdown sets an MTU only together with a fixed address: leave the MTU empty, or have the DHCP server hand it out")
	}
	return nil
}

// toIfupdown rewrites f with the stanzas of c, in place of the old ones.
// An interface nothing named before gets a mark line, so that it also
// comes up at boot: allow-hotplug for a port, auto for a bond, which no
// hotplug event raises. first are options for the first stanza, such as
// those of a bond.
func toIfupdown(f ifupdownFile, c Config, mark string, first []keyValue) string {
	name := c.Interface
	indent := "\t"
	var kept []keyValue
	var comments []string
	had4, had6 := false, false
	for _, s := range f.stanzas {
		if s.indent != "" && indent == "\t" {
			indent = s.indent
		}
		for _, o := range s.opts {
			if o.key == "dns-search" || o.key == "dns-domain" {
				kept = append(kept, o)
			}
		}
		comments = append(comments, s.comments...)
		had4 = had4 || s.family == "inet"
		had6 = had6 || s.family == "inet6"
	}
	type stanza struct {
		family string
		lines  []string
	}
	var out []stanza
	addFam := func(family string, fam Family, extra bool) {
		lines := []string{fmt.Sprintf("iface %s %s %s", name, family, fam.Mode)}
		opt := func(k, v string) { lines = append(lines, indent+k+" "+v) }
		if len(out) == 0 {
			for _, o := range first {
				opt(o.key, o.value)
			}
		}
		for _, a := range fam.Addresses {
			opt("address", a)
		}
		if fam.Gateway != "" {
			opt("gateway", fam.Gateway)
		}
		if extra {
			// DNS, the comments and the kept options go in the first
			// stanza written.
			lines = append(lines, comments...)
			if len(c.DNS) > 0 {
				opt("dns-nameservers", strings.Join(c.DNS, " "))
			}
			for _, o := range kept {
				opt(o.key, o.value)
			}
		}
		if c.MTU != 0 && fam.Mode == "static" && (family == "inet" || c.IPv4.Mode != "static") {
			opt("mtu", strconv.Itoa(c.MTU))
		}
		out = append(out, stanza{family, lines})
	}
	if c.IPv4.Mode != "off" {
		addFam("inet", c.IPv4, true)
	}
	if c.IPv6.Mode == "static" || had6 || c.IPv4.Mode == "off" {
		addFam("inet6", c.IPv6, c.IPv4.Mode == "off")
	}

	if len(f.stanzas) == 0 {
		lines := slices.Clone(f.lines)
		for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
			lines = lines[:len(lines)-1]
		}
		lines = append(lines, "", mark+" "+name)
		for _, s := range out {
			lines = append(lines, s.lines...)
		}
		return strings.Join(lines, "\n") + "\n"
	}
	// The new stanzas take the place of the old: each where the one of its
	// family was, else next to the other.
	var lines []string
	placed := map[string]bool{}
	put := func(family string) {
		for _, s := range out {
			if s.family == family && !placed[family] {
				lines = append(lines, s.lines...)
				placed[family] = true
			}
		}
	}
	at := map[int]ifStanza{}
	for _, s := range f.stanzas {
		at[s.start] = s
	}
	for i := 0; i < len(f.lines); i++ {
		s, ok := at[i]
		if !ok {
			lines = append(lines, f.lines[i])
			continue
		}
		if i == f.stanzas[0].start && !f.marked {
			lines = append(lines, mark+" "+name)
		}
		if s.family == "inet6" && !had4 {
			put("inet")
		}
		put(s.family)
		if s.family == "inet" && !had6 {
			put("inet6")
		}
		i = s.end - 1
	}
	return strings.Join(lines, "\n") + "\n"
}

// ifupdownFiles reads the files of ifupdown that say something about the
// interface name. found is false when ifupdown does not set it up.
func (m *Manager) ifupdownFiles(name string) (files []ifupdownFile, found bool) {
	paths := []string{m.Interfaces}
	more, _ := filepath.Glob(filepath.Join(filepath.Dir(m.Interfaces), "interfaces.d", "*"))
	paths = append(paths, more...)
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if f := parseIfupdown(p, string(b), name); f.mentions() {
			files = append(files, f)
		}
	}
	return files, len(files) > 0
}

// ifupdownConfig is the Config of an interface ifupdown sets up.
func ifupdownConfig(name, mac string, files []ifupdownFile) Config {
	var with []ifupdownFile
	marked := false
	for _, f := range files {
		marked = marked || f.marked
		if len(f.stanzas) > 0 || f.odd != "" {
			with = append(with, f)
		}
	}
	base := Config{Interface: name, MAC: mac, Stack: "ifupdown", IPv4: Family{Mode: "off", Addresses: []string{}}, IPv6: Family{Mode: "off", Addresses: []string{}}, DNS: []string{}}
	switch len(with) {
	case 0:
		base.File, base.Why = files[0].path, "an auto line names it, but no iface stanza sets it up"
		return base
	case 1:
	default:
		base.File, base.Why = with[0].path, "its stanzas are in more than one file"
		return base
	}
	f := with[0]
	f.marked = marked
	c, why := fromIfupdown(f, name)
	c.MAC, c.Stack, c.File, c.Writer = mac, "ifupdown", f.path, "ifupdown"
	c.Editable, c.Why = why == "", why
	return c
}

// ifupdownTarget is the file byonas rewrites for the interface name: the
// one with its stanzas, else /etc/network/interfaces.
func (m *Manager) ifupdownTarget(name string) (ifupdownFile, error) {
	files, _ := m.ifupdownFiles(name)
	marked := false
	for _, f := range files {
		marked = marked || f.marked
	}
	for _, f := range files {
		if len(f.stanzas) > 0 {
			f.marked = marked
			return f, nil
		}
	}
	b, err := os.ReadFile(m.Interfaces)
	f := parseIfupdown(m.Interfaces, string(b), name)
	f.marked = marked
	return f, err
}

// ifupdownInstalled says whether ifupdown is there to set up a new port.
func (m *Manager) ifupdownInstalled() bool {
	_, err1 := os.Stat(m.Ifup)
	_, err2 := os.Stat(m.Interfaces)
	return err1 == nil && err2 == nil
}

// dnsHook says whether an if-up.d script hands dns-nameservers on, as
// those of resolvconf and systemd-resolved do. Without one ifupdown
// ignores the option.
func (m *Manager) dnsHook() bool {
	hooks, _ := filepath.Glob(filepath.Join(filepath.Dir(m.Interfaces), "if-up.d", "*"))
	for _, h := range hooks {
		if b, err := os.ReadFile(h); err == nil && strings.Contains(string(b), "IF_DNS_NAMESERVERS") {
			return true
		}
	}
	return false
}

// dropIface takes the interface of f out of its file: its stanzas go, and
// its name leaves the auto and allow- lines (a line naming nothing else
// goes too).
func dropIface(f ifupdownFile, name string) string {
	skip := map[int]bool{}
	for _, s := range f.stanzas {
		for i := s.start; i < s.end; i++ {
			skip[i] = true
		}
	}
	var lines []string
	for i, l := range f.lines {
		if skip[i] {
			continue
		}
		if w := strings.Fields(l); len(w) > 1 && (w[0] == "auto" || strings.HasPrefix(w[0], "allow-")) && slices.Contains(w[1:], name) {
			rest := slices.DeleteFunc(slices.Clone(w[1:]), func(x string) bool { return x == name })
			if len(rest) == 0 {
				continue
			}
			l = w[0] + " " + strings.Join(rest, " ")
		}
		lines = append(lines, l)
	}
	// No run of blank lines where a stanza was.
	out := lines[:0]
	for i, l := range lines {
		if strings.TrimSpace(l) == "" && (i == 0 || strings.TrimSpace(lines[i-1]) == "") {
			continue
		}
		out = append(out, l)
	}
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n") + "\n"
}

// ifenslave says whether ifupdown can make bonds: the ifenslave package
// hooks into it.
func (m *Manager) ifenslave() bool {
	_, err := os.Stat(filepath.Join(filepath.Dir(m.Interfaces), "if-pre-up.d", "ifenslave"))
	return err == nil
}
