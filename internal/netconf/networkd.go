package netconf

import (
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

// networkdKeys are the settings byonas reads and writes, per section.
var networkdKeys = map[string][]string{
	"Match":   {"Name", "MACAddress"},
	"Link":    {"MTUBytes"},
	"Network": {"DHCP", "Address", "Gateway", "DNS", "IPv6AcceptRA", "LinkLocalAddressing", "Bond"},
	"Address": {"Address"},
	"Route":   {"Gateway", "Destination"},
}

// refusedSections and refusedNetworkKeys change what an interface is (a
// bridge or VLAN port, a tunnel) or where its traffic goes: byonas does not
// write such a file. Any other setting it does not handle itself is kept
// as it is when it writes the file (keptOf).
var (
	refusedSections    = []string{"RoutingPolicyRule", "NextHop", "Bridge", "BridgeVLAN", "BridgeFDB", "BridgeMDB", "SR-IOV", "IPoIB", "CAN"}
	refusedNetworkKeys = []string{"Bridge", "VLAN", "MACVLAN", "MACVTAP", "IPVLAN", "IPVTAP", "VXLAN", "Tunnel", "VRF", "Xfrm", "MACsec", "BatmanAdvanced"}
)

// keptOf returns the settings of a .network file that byonas does not
// handle and keeps when it writes the file: the other keys of [Link] and
// [Network], and whole sections such as [DHCPv4] and [IPv6AcceptRA].
// [Match] is kept apart (matchOf).
func keptOf(text string) []unitSection {
	var out []unitSection
	for _, s := range parseUnit(text).sections {
		known, ok := networkdKeys[s.name]
		switch {
		case s.name == "Match" || slices.Contains(refusedSections, s.name):
		case !ok:
			out = append(out, s)
		case s.name == "Link" || s.name == "Network":
			k := unitSection{name: s.name}
			for _, kv := range s.keys {
				if !slices.Contains(known, kv.key) {
					k.keys = append(k.keys, kv)
				}
			}
			if len(k.keys) > 0 {
				out = append(out, k)
			}
		}
	}
	return out
}

// keptLines are the kept settings for people: "[DHCPv4] UseDNS=no".
func keptLines(kept []unitSection) []string {
	var out []string
	for _, s := range kept {
		for _, kv := range s.keys {
			out = append(out, "["+s.name+"] "+kv.key+"="+kv.value)
		}
		if len(s.keys) == 0 {
			out = append(out, "["+s.name+"]")
		}
	}
	return out
}

func parseBool(v string) (bool, bool) {
	switch strings.ToLower(v) {
	case "yes", "true", "1", "on":
		return true, true
	case "no", "false", "0", "off":
		return false, true
	}
	return false, false
}

// fromNetworkd reads a .network file as the Config of one interface (name,
// with hardware address mac). why is not empty when byonas would not write
// the file back: a setting it does not handle, or a [Match] that could
// name other interfaces too.
func fromNetworkd(text, name, mac string) (c Config, why string) {
	f := parseUnit(text)
	c = Config{Interface: name, IPv4: Family{Mode: "off", Addresses: []string{}}, IPv6: Family{Mode: "auto", Addresses: []string{}}, DNS: []string{}}
	refuse := func(format string, a ...any) {
		if why == "" {
			why = fmt.Sprintf(format, a...)
		}
	}
	if f.odd != "" {
		refuse("%s", f.odd)
	}
	dhcp4 := false
	acceptRA, linkLocal := "", ""
	matches := 0
	addAddr := func(v string) {
		p, err := netip.ParsePrefix(v)
		if err != nil {
			refuse("Address=%s is not an address with a prefix length", v)
			return
		}
		if p.Addr().Is4() {
			c.IPv4.Addresses = append(c.IPv4.Addresses, p.String())
		} else {
			c.IPv6.Addresses = append(c.IPv6.Addresses, p.String())
		}
	}
	addGateway := func(v string) {
		a, err := netip.ParseAddr(v)
		if err != nil {
			refuse("Gateway=%s is not an address", v)
			return
		}
		fam := &c.IPv6
		if a.Is4() {
			fam = &c.IPv4
		}
		if fam.Gateway != "" {
			refuse("it has more than one %s gateway", map[bool]string{true: "IPv4", false: "IPv6"}[a.Is4()])
		}
		fam.Gateway = a.String()
	}
	for _, s := range f.sections {
		known, ok := networkdKeys[s.name]
		if slices.Contains(refusedSections, s.name) {
			refuse("it has a [%s] section, which byonas does not handle", s.name)
			continue
		}
		if !ok {
			continue // kept as it is
		}
		var routeGW, routeDest string
		for _, kv := range s.keys {
			if s.name == "Network" && slices.Contains(refusedNetworkKeys, kv.key) {
				refuse("it sets %s in [Network]: this interface is part of something byonas does not handle", kv.key)
				continue
			}
			if !slices.Contains(known, kv.key) {
				// Kept as they are in [Match], [Link] and [Network]; in
				// [Address] and [Route] they change what byonas reads.
				if s.name == "Address" || s.name == "Route" {
					refuse("it sets %s in [%s], which byonas does not handle", kv.key, s.name)
				}
				continue
			}
			switch s.name + "." + kv.key {
			case "Match.Name":
				matches++
				if kv.value != name {
					refuse("its [Match] Name=%s can match other interfaces than %s", kv.value, name)
				}
			case "Match.MACAddress":
				matches++
				if !strings.EqualFold(kv.value, mac) {
					refuse("its [Match] MACAddress=%s names more than this interface", kv.value)
				}
			case "Link.MTUBytes":
				n, err := strconv.Atoi(kv.value)
				if err != nil {
					refuse("MTUBytes=%s is not a number of bytes byonas reads", kv.value)
				}
				c.MTU = n
			case "Network.DHCP":
				switch strings.ToLower(kv.value) {
				case "yes", "true", "ipv4":
					dhcp4 = true
				case "ipv6", "no", "false":
				default:
					refuse("DHCP=%s is not a value byonas reads", kv.value)
				}
			case "Network.Address", "Address.Address":
				addAddr(kv.value)
			case "Network.Gateway":
				addGateway(kv.value)
			case "Network.DNS":
				for _, d := range strings.Fields(kv.value) {
					a, err := netip.ParseAddr(d)
					if err != nil {
						refuse("DNS=%s is not a plain address", d)
						continue
					}
					c.DNS = append(c.DNS, a.String())
				}
			case "Network.Bond":
				c.Master = kv.value
			case "Network.IPv6AcceptRA":
				if _, ok := parseBool(kv.value); !ok {
					refuse("IPv6AcceptRA=%s is not yes or no", kv.value)
				}
				acceptRA = strings.ToLower(kv.value)
			case "Network.LinkLocalAddressing":
				linkLocal = strings.ToLower(kv.value)
			case "Route.Gateway":
				routeGW = kv.value
			case "Route.Destination":
				routeDest = kv.value
			}
		}
		if s.name == "Route" {
			if routeDest != "" && routeDest != "0.0.0.0/0" && routeDest != "::/0" {
				refuse("it has a route to %s, which byonas does not handle", routeDest)
			} else if routeGW != "" {
				addGateway(routeGW)
			}
		}
	}
	if matches != 1 {
		refuse("its [Match] does not name exactly one interface by Name= or MACAddress=")
	}
	ra, _ := parseBool(acceptRA)
	switch {
	case dhcp4 && len(c.IPv4.Addresses) > 0:
		refuse("it has DHCP and fixed IPv4 addresses together")
	case dhcp4:
		c.IPv4.Mode = "dhcp"
	case len(c.IPv4.Addresses) > 0:
		c.IPv4.Mode = "static"
	}
	if c.IPv4.Mode != "static" && c.IPv4.Gateway != "" {
		refuse("it has an IPv4 gateway without a fixed IPv4 address")
	}
	switch {
	case len(c.IPv6.Addresses) > 0 && (acceptRA == "" || ra):
		refuse("it has fixed IPv6 addresses and router advertisements together")
	case len(c.IPv6.Addresses) > 0:
		c.IPv6.Mode = "static"
	case acceptRA != "" && !ra && (linkLocal == "no" || linkLocal == "ipv4"):
		c.IPv6.Mode = "off"
	case acceptRA != "" && !ra:
		refuse("it switches router advertisements off without fixed IPv6 addresses")
	case linkLocal != "" && linkLocal != "yes" && linkLocal != "ipv6":
		refuse("LinkLocalAddressing=%s with router advertisements on", linkLocal)
	}
	if c.IPv6.Mode != "static" && c.IPv6.Gateway != "" {
		refuse("it has an IPv6 gateway without a fixed IPv6 address")
	}
	c.Kept = keptLines(keptOf(text))
	return c, why
}

// matchOf returns the [Match] lines of a .network file, to write back as
// they were.
func matchOf(text string) []keyValue {
	for _, s := range parseUnit(text).sections {
		if s.name == "Match" {
			return s.keys
		}
	}
	return nil
}

// toNetworkd writes c as a .network file. match are the [Match] lines to
// keep; nil matches by name. header lines (comments) stay on top, and the
// kept settings (keptOf) go back in.
func toNetworkd(c Config, match []keyValue, header []string, kept []unitSection) string {
	if match == nil {
		match = []keyValue{{"Name", c.Interface}}
	}
	keptIn := func(name string) []keyValue {
		for _, s := range kept {
			if s.name == name {
				return s.keys
			}
		}
		return nil
	}
	f := unitFile{header: header, sections: []unitSection{{name: "Match", keys: match}}}
	var link []keyValue
	if c.MTU > 0 {
		link = append(link, keyValue{"MTUBytes", strconv.Itoa(c.MTU)})
	}
	if link = append(link, keptIn("Link")...); len(link) > 0 {
		f.sections = append(f.sections, unitSection{name: "Link", keys: link})
	}
	var n []keyValue
	if c.IPv4.Mode == "dhcp" {
		n = append(n, keyValue{"DHCP", "ipv4"})
	}
	for _, fam := range []Family{c.IPv4, c.IPv6} {
		if fam.Mode != "static" {
			continue
		}
		for _, a := range fam.Addresses {
			n = append(n, keyValue{"Address", a})
		}
		if fam.Gateway != "" {
			n = append(n, keyValue{"Gateway", fam.Gateway})
		}
	}
	for _, d := range c.DNS {
		n = append(n, keyValue{"DNS", d})
	}
	switch c.IPv6.Mode {
	case "static":
		n = append(n, keyValue{"IPv6AcceptRA", "no"})
	case "off":
		n = append(n, keyValue{"IPv6AcceptRA", "no"}, keyValue{"LinkLocalAddressing", "no"})
	}
	f.sections = append(f.sections, unitSection{name: "Network", keys: append(n, keptIn("Network")...)})
	for _, s := range kept {
		if s.name != "Link" && s.name != "Network" {
			f.sections = append(f.sections, s)
		}
	}
	return f.format()
}

// bondKeys are the settings of a bond's .netdev that byonas reads and
// writes.
var bondKeys = map[string][]string{
	"NetDev": {"Name", "Kind", "MACAddress"},
	"Bond":   {"Mode", "MIIMonitorSec", "TransmitHashPolicy", "LACPTransmitRate"},
}

// fromNetdev reads a bond's .netdev file: its name and mode. why is not
// empty when byonas would not write it back.
func fromNetdev(text string) (name, mode, why string) {
	f := parseUnit(text)
	why = f.odd
	kind := ""
	for _, s := range f.sections {
		known, ok := bondKeys[s.name]
		if !ok {
			if why == "" {
				why = fmt.Sprintf("its .netdev has a [%s] section, which byonas does not handle", s.name)
			}
			continue
		}
		for _, kv := range s.keys {
			if !slices.Contains(known, kv.key) {
				if why == "" {
					why = fmt.Sprintf("its .netdev sets %s in [%s], which byonas does not handle", kv.key, s.name)
				}
				continue
			}
			switch kv.key {
			case "Name":
				name = kv.value
			case "Kind":
				kind = kv.value
			case "Mode":
				mode = kv.value
			}
		}
	}
	if kind != "bond" && why == "" {
		why = "its .netdev is not of a bond"
	}
	if mode == "" {
		mode = "balance-rr" // the kernel's default
	}
	return name, mode, why
}

// toNetdev writes the .netdev of a bond. mac is the hardware address it
// takes, that of its first port: a DHCP server then knows it as before.
// MIIMonitorSec has the bond watch the links of its ports, which the
// kernel does not do by default.
func toNetdev(name, mac, mode string, header []string) string {
	nd := []keyValue{{"Name", name}, {"Kind", "bond"}}
	if mac != "" {
		nd = append(nd, keyValue{"MACAddress", mac})
	}
	b := []keyValue{{"Mode", mode}, {"MIIMonitorSec", "100ms"}}
	if mode == "802.3ad" {
		b = append(b, keyValue{"LACPTransmitRate", "fast"}, keyValue{"TransmitHashPolicy", "layer3+4"})
	}
	return unitFile{header: header, sections: []unitSection{{name: "NetDev", keys: nd}, {name: "Bond", keys: b}}}.format()
}

// toBondPort writes the .network of a port of the bond: no addresses of
// its own, only the bond it is part of.
func toBondPort(port, bond string, match []keyValue, header []string) string {
	if match == nil {
		match = []keyValue{{"Name", port}}
	}
	return unitFile{header: header, sections: []unitSection{{name: "Match", keys: match}, {name: "Network", keys: []keyValue{{"Bond", bond}}}}}.format()
}
