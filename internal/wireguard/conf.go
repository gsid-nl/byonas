package wireguard

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

// conf is a wg-quick file: the [Interface] and its [Peer]s.
type conf struct {
	PrivateKey string
	Address    []string
	DNS        []string
	MTU        int
	ListenPort int
	Peers      []peerConf
	// why is set when byonas would not write the file back as it is.
	why string
}

type peerConf struct {
	PublicKey    string
	PresharedKey string
	Endpoint     string
	AllowedIPs   []string
	Keepalive    int
}

// notWritten are wg-quick keys byonas leaves to the file. The hooks are
// shell commands that run as root, so a page never writes them.
var notWritten = map[string]string{
	"preup": "PreUp", "postup": "PostUp", "predown": "PreDown", "postdown": "PostDown",
	"table": "Table", "fwmark": "FwMark", "saveconfig": "SaveConfig",
}

// parseConf reads a wg-quick file as wg-quick does: sections and keys in
// any case, # starts a comment, lists split on commas and repeated lines
// add up. A key byonas does not write sets why; a broken file is an error.
func parseConf(text string) (conf, error) {
	var c conf
	section := ""
	for i, line := range strings.Split(text, "\n") {
		if h := strings.IndexByte(line, '#'); h >= 0 {
			line = line[:h]
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") {
			switch strings.ToLower(line) {
			case "[interface]":
				if section != "" {
					return conf{}, fmt.Errorf("line %d: a second [Interface]", i+1)
				}
				section = "interface"
			case "[peer]":
				if section == "" {
					return conf{}, fmt.Errorf("line %d: [Peer] before [Interface]", i+1)
				}
				section = "peer"
				c.Peers = append(c.Peers, peerConf{})
			default:
				return conf{}, fmt.Errorf("line %d: unknown section %s", i+1, line)
			}
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return conf{}, fmt.Errorf("line %d: not a Key = value line", i+1)
		}
		key, v := strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)
		bad := func(what string) error { return fmt.Errorf("line %d: %s is not %s", i+1, strings.TrimSpace(k), what) }
		switch section {
		case "":
			return conf{}, fmt.Errorf("line %d: %s outside a section", i+1, strings.TrimSpace(k))
		case "interface":
			switch key {
			case "privatekey":
				c.PrivateKey = v
			case "address":
				c.Address = append(c.Address, list(v)...)
			case "dns":
				c.DNS = append(c.DNS, list(v)...)
			case "mtu":
				n, err := strconv.Atoi(v)
				if err != nil {
					return conf{}, bad("a number")
				}
				c.MTU = n
			case "listenport":
				n, err := strconv.Atoi(v)
				if err != nil {
					return conf{}, bad("a number")
				}
				c.ListenPort = n
			default:
				c.skip(key, strings.TrimSpace(k))
			}
		case "peer":
			p := &c.Peers[len(c.Peers)-1]
			switch key {
			case "publickey":
				p.PublicKey = v
			case "presharedkey":
				p.PresharedKey = v
			case "endpoint":
				p.Endpoint = v
			case "allowedips":
				p.AllowedIPs = append(p.AllowedIPs, list(v)...)
			case "persistentkeepalive":
				if strings.EqualFold(v, "off") {
					p.Keepalive = 0
					break
				}
				n, err := strconv.Atoi(v)
				if err != nil {
					return conf{}, bad("a number or off")
				}
				p.Keepalive = n
			default:
				c.skip(key, strings.TrimSpace(k))
			}
		}
	}
	if section == "" {
		return conf{}, fmt.Errorf("there is no [Interface] section")
	}
	if c.why == "" && len(c.Peers) != 1 {
		c.why = fmt.Sprintf("it has %d peers, byonas edits tunnels with one", len(c.Peers))
	}
	return c, nil
}

func (c *conf) skip(key, as string) {
	if c.why != "" {
		return
	}
	if name, ok := notWritten[key]; ok {
		c.why = "it has " + name + ", which byonas does not write"
		if strings.HasSuffix(key, "up") || strings.HasSuffix(key, "down") {
			c.why += ": a command that runs as root"
		}
		return
	}
	c.why = "it has " + as + ", which byonas does not know"
}

func list(v string) []string {
	var out []string
	for s := range strings.SplitSeq(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// format writes c as wg-quick reads it.
func (c conf) format() string {
	return "# Written by byonas. It rewrites this file when the tunnel is changed on its page.\n" + c.lines()
}

// lines is format without its comment.
func (c conf) lines() string {
	var b strings.Builder
	b.WriteString("[Interface]\n")
	line := func(k, v string) {
		if v != "" {
			fmt.Fprintf(&b, "%s = %s\n", k, v)
		}
	}
	num := func(k string, n int) {
		if n > 0 {
			line(k, strconv.Itoa(n))
		}
	}
	line("PrivateKey", c.PrivateKey)
	line("Address", strings.Join(c.Address, ", "))
	line("DNS", strings.Join(c.DNS, ", "))
	num("MTU", c.MTU)
	num("ListenPort", c.ListenPort)
	for _, p := range c.Peers {
		b.WriteString("\n[Peer]\n")
		line("PublicKey", p.PublicKey)
		line("PresharedKey", p.PresharedKey)
		line("Endpoint", p.Endpoint)
		line("AllowedIPs", strings.Join(p.AllowedIPs, ", "))
		num("PersistentKeepalive", p.Keepalive)
	}
	return b.String()
}

// check refuses what wg-quick would refuse, or would read otherwise.
func (c conf) check() error {
	if _, err := publicKey(c.PrivateKey); err != nil {
		return fmt.Errorf("the private key %v", err)
	}
	if len(c.Address) == 0 || len(c.Address) > 8 {
		return fmt.Errorf("give the tunnel 1 to 8 addresses")
	}
	for _, a := range c.Address {
		if !isAddress(a) {
			return fmt.Errorf("%q is not an address, such as 10.8.0.2/32", a)
		}
	}
	if len(c.DNS) > 8 {
		return fmt.Errorf("name at most 8 DNS servers")
	}
	for _, d := range c.DNS {
		if _, err := netip.ParseAddr(d); err != nil && !domain.MatchString(d) {
			return fmt.Errorf("%q is not a DNS server or search domain", d)
		}
	}
	if c.MTU != 0 && (c.MTU < 576 || c.MTU > 9000) {
		return fmt.Errorf("the MTU is 576 to 9000, or empty for wg-quick's choice")
	}
	if c.ListenPort < 0 || c.ListenPort > 65535 {
		return fmt.Errorf("the listen port is 1 to 65535")
	}
	if len(c.Peers) != 1 {
		return fmt.Errorf("byonas sets up tunnels with one peer")
	}
	p := c.Peers[0]
	if _, err := decodeKey(p.PublicKey); err != nil {
		return fmt.Errorf("the peer's public key %v", err)
	}
	if p.PresharedKey != "" {
		if _, err := decodeKey(p.PresharedKey); err != nil {
			return fmt.Errorf("the preshared key %v", err)
		}
	}
	if !isEndpoint(p.Endpoint) {
		return fmt.Errorf("the endpoint is a host or address with a port, such as vpn.example.com:51820")
	}
	if len(p.AllowedIPs) == 0 || len(p.AllowedIPs) > 64 {
		return fmt.Errorf("name 1 to 64 networks to send through the tunnel, or 0.0.0.0/0 for all traffic")
	}
	for _, a := range p.AllowedIPs {
		if !isAddress(a) {
			return fmt.Errorf("%q is not a network, such as 192.168.10.0/24", a)
		}
	}
	if p.Keepalive < 0 || p.Keepalive > 65535 {
		return fmt.Errorf("keepalive is 0 to 65535 seconds")
	}
	return nil
}

var domain = regexp.MustCompile(`^([a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?\.)*[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

// isAddress is an address with a prefix length, or one without, as both
// Address and AllowedIPs take.
func isAddress(s string) bool {
	if _, err := netip.ParsePrefix(s); err == nil {
		return true
	}
	_, err := netip.ParseAddr(s)
	return err == nil && !strings.Contains(s, "%")
}

func isEndpoint(s string) bool {
	host, port, err := net.SplitHostPort(s)
	if err != nil {
		return false
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return !strings.Contains(host, "%")
	}
	return len(host) <= 253 && domain.MatchString(host)
}

// full: the tunnel takes all traffic of a family, not some networks.
func (p peerConf) full() bool {
	for _, a := range p.AllowedIPs {
		if pr, err := netip.ParsePrefix(a); err == nil && pr.Bits() == 0 {
			return true
		}
	}
	return false
}

func decodeKey(s string) ([]byte, error) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(b) != 32 {
		return nil, fmt.Errorf("is not a WireGuard key: 44 characters of base64")
	}
	return b, nil
}

// publicKey derives the public key, as wg pubkey does.
func publicKey(private string) (string, error) {
	b, err := decodeKey(private)
	if err != nil {
		return "", err
	}
	k, err := ecdh.X25519().NewPrivateKey(b)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(k.PublicKey().Bytes()), nil
}

// newKey makes a private key, clamped as wg genkey does.
func newKey() string {
	b := make([]byte, 32)
	rand.Read(b)
	b[0] &= 248
	b[31] = b[31]&127 | 64
	return base64.StdEncoding.EncodeToString(b)
}
