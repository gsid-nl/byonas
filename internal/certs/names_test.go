package certs

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func TestClouDNSNames(t *testing.T) {
	records := ""
	var changes []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		switch r.URL.Path {
		case "/ip/get-my-ip.json":
			io.WriteString(w, `{"ip":"85.1.2.3"}`)
		case "/dns/get-zone-info.json":
			if r.Form.Get("domain-name") == "example.com" {
				io.WriteString(w, `{"name":"example.com"}`)
				return
			}
			io.WriteString(w, `{"status":"Failed","statusDescription":"Missing domain-name"}`)
		case "/dns/records.json":
			io.WriteString(w, records)
		default:
			changes = append(changes, strings.Join([]string{r.URL.Path, r.Form.Get("domain-name"), r.Form.Get("host"), r.Form.Get("record-type"), r.Form.Get("record-id"), r.Form.Get("record"), r.Form.Get("ttl")}, " "))
			io.WriteString(w, `{"status":"Success"}`)
		}
	}))
	defer srv.Close()
	c := newClouDNS(ClouDNS{AuthID: "1", Password: "pw"})
	c.base = srv.URL + "/"
	ctx := context.Background()
	house := netip.MustParseAddr("85.1.2.3")
	if a, err := c.Address(ctx, srv.Client()); err != nil || a != house {
		t.Errorf("address %v %v", a, err)
	}
	const a1 = `"7":{"id":"7","type":"A","host":"home","record":"1.2.3.4","ttl":"3600","status":1}`
	for _, tc := range []struct{ host, records, change, err string }{
		{"home.example.com", `{}`, "/dns/add-record.json example.com home A  85.1.2.3 300", ""},
		{"home.example.com", `[]`, "/dns/add-record.json example.com home A  85.1.2.3 300", ""},
		{"home.example.com", `{` + a1 + `}`, "/dns/mod-record.json example.com home  7 85.1.2.3 300", ""},
		{"example.com", `{"8":{"id":"8","type":"A","host":"","record":"1.2.3.4","ttl":"60","status":1}}`, "/dns/mod-record.json example.com   8 85.1.2.3 60", ""},
		{"home.example.com", `{` + a1 + `,"8":{"id":"8","type":"A","host":"home","record":"1.2.3.5","ttl":"60","status":1}}`, "", "more than one"},
		{"home.example.com", `{"9":{"id":"9","type":"CNAME","host":"home","record":"x.example.net","ttl":"60","status":1}}`, "", "another name for x.example.net"},
		{"home.example.com", `{"9":{"id":"9","type":"A","host":"home","record":"1.2.3.4","ttl":"60","status":0}}`, "", "switched off"},
		{"home.example.org", `{}`, "", "no zone"},
	} {
		records, changes = tc.records, nil
		r, err := c.Look(ctx, tc.host)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%s %s: %v, want %q", tc.host, tc.records, err, tc.err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tc.host, err)
			continue
		}
		if err := c.Point(ctx, r, house); err != nil || len(changes) != 1 || changes[0] != tc.change {
			t.Errorf("%s %s: %q %v, want %q", tc.host, tc.records, changes, err, tc.change)
		}
	}
	records = `{` + a1 + `,"8":{"id":"8","type":"AAAA","host":"home","record":"2001:db8::1","ttl":"60","status":1}}`
	if r, err := c.Look(ctx, "home.example.com"); err != nil || r.Addr.String() != "1.2.3.4" || len(r.IPv6) != 1 {
		t.Errorf("%+v %v", r, err)
	}
}
