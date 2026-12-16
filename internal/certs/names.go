package certs

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// Names is what the DNS provider's API does for a name that follows the
// NAS's address on the internet (package dyndns), with the credentials of
// the certificate.
type Names interface {
	// Provider is its name, for people.
	Provider() string
	// Address is the IPv4 address the provider sees the NAS come from, over
	// client. The provider gets that address anyway, as it goes in the
	// record: so nobody else has to be asked for it.
	Address(ctx context.Context, client *http.Client) (netip.Addr, error)
	// Look reads what host points to now.
	Look(ctx context.Context, host string) (Record, error)
	// Point makes the record that Look read lead to addr.
	Point(ctx context.Context, r Record, addr netip.Addr) error
}

// Record is the A record of a name; ID is empty when there is none yet.
type Record struct {
	Zone, Host, ID string
	Addr           netip.Addr
	TTL            int
	// IPv6 is what its AAAA records say: devices may use those instead.
	IPv6 []string
}

// nameTTL: how long the world may remember the address, in seconds.
const nameTTL = 300

// Names returns the DNS provider's API; nil when its credentials are not
// set.
func (m *Manager) Names() (Names, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.read()
	if err != nil || !s.ready() {
		return nil, err
	}
	return newClouDNS(s.ClouDNS), nil
}

// IsHostName reports whether host looks like a name in a public domain.
func IsHostName(host string) bool { return len(host) <= 253 && hostName.MatchString(host) }

func (c *cloudns) Provider() string { return "ClouDNS" }

func (c *cloudns) Address(ctx context.Context, client *http.Client) (netip.Addr, error) {
	over := *c
	over.http = client
	var v struct {
		IP string `json:"ip"`
	}
	if err := over.call(ctx, "ip/get-my-ip.json", nil, &v); err != nil {
		return netip.Addr{}, err
	}
	a, err := netip.ParseAddr(v.IP)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("ClouDNS gave %q as this house's address", v.IP)
	}
	return a.Unmap(), nil
}

func (c *cloudns) Look(ctx context.Context, host string) (Record, error) {
	zone, err := c.zone(ctx, host, 0)
	if err != nil {
		return Record{}, err
	}
	r := Record{Zone: zone, Host: strings.TrimSuffix(strings.TrimSuffix(host, zone), ".")}
	at := r.Host
	if at == "" {
		at = "@" // the zone's own name
	}
	var raw json.RawMessage
	if err := c.call(ctx, "dns/records.json", url.Values{"domain-name": {zone}, "host": {at}}, &raw); err != nil {
		return Record{}, err
	}
	type record struct {
		ID     string `json:"id"`
		Type   string `json:"type"`
		Host   string `json:"host"`
		Record string `json:"record"`
		TTL    string `json:"ttl"`
		Status int    `json:"status"`
	}
	all := map[string]record{}
	// No records is {} or, in older answers, [].
	if string(raw) != "[]" {
		if err := json.Unmarshal(raw, &all); err != nil {
			return Record{}, fmt.Errorf("the records of %s at ClouDNS: %v", host, err)
		}
	}
	for _, v := range all {
		if v.Host != r.Host {
			continue
		}
		switch v.Type {
		case "CNAME", "ALIAS":
			return Record{}, fmt.Errorf("%s is another name for %s at ClouDNS (%s): remove that record first, or use another name", host, v.Record, v.Type)
		case "AAAA":
			r.IPv6 = append(r.IPv6, v.Record)
		case "A":
			if r.ID != "" {
				return Record{}, fmt.Errorf("%s has more than one address (A record) at ClouDNS: leave one, or use another name", host)
			}
			if v.Status != 1 {
				return Record{}, fmt.Errorf("the A record of %s is switched off at ClouDNS: switch it on or remove it", host)
			}
			r.ID = v.ID
			r.Addr, _ = netip.ParseAddr(v.Record)
			r.TTL, _ = strconv.Atoi(v.TTL)
		}
	}
	return r, nil
}

func (c *cloudns) Point(ctx context.Context, r Record, addr netip.Addr) error {
	ttl := nameTTL
	if r.ID != "" && r.TTL > 0 {
		ttl = min(ttl, r.TTL)
	}
	v := url.Values{"domain-name": {r.Zone}, "host": {r.Host}, "record": {addr.String()}, "ttl": {strconv.Itoa(ttl)}}
	if r.ID == "" {
		v.Set("record-type", "A")
		return c.call(ctx, "dns/add-record.json", v, nil)
	}
	v.Set("record-id", r.ID)
	return c.call(ctx, "dns/mod-record.json", v, nil)
}
