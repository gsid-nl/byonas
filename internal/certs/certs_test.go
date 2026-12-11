package certs

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testManager(t *testing.T) *Manager {
	m := NewManager(slog.New(slog.NewTextHandler(io.Discard, nil)))
	dir := t.TempDir()
	m.File, m.Dir = filepath.Join(dir, "acme.json"), filepath.Join(dir, "acme")
	m.now = func() time.Time { return time.Unix(1_800_000_000, 0) }
	return m
}

func TestSet(t *testing.T) {
	m := testManager(t)
	good := Config{Host: "NAS.home.example.com.", Provider: "cloudns", ClouDNS: ClouDNS{SubAuthID: "123", Password: "secret"}}
	if err := m.Set(good); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Config{
		{Host: "nas.local", Provider: "cloudns", ClouDNS: ClouDNS{AuthID: "1", Password: "x"}},
		{Host: "nas", Provider: "cloudns", ClouDNS: ClouDNS{AuthID: "1", Password: "x"}},
		{Host: "nas.example.com", Provider: "cloudns", ClouDNS: ClouDNS{AuthID: "1", SubAuthID: "2", Password: "x"}},
	} {
		if m.Set(bad) == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	// An empty password keeps the one set; the status never shows it.
	good.ClouDNS.Password = ""
	if err := m.Set(good); err != nil {
		t.Fatal(err)
	}
	st, err := m.Status(context.Background())
	if err != nil || st.Host != "nas.home.example.com" || !st.HasPassword || st.Next != m.now().Unix() {
		t.Errorf("%+v %v", st, err)
	}
	s, _ := m.read()
	if s.ClouDNS.Password != "secret" {
		t.Errorf("password %q", s.ClouDNS.Password)
	}
	// After a failure, the next attempt waits a day.
	m.last = &Attempt{At: m.now().Unix()}
	if at := m.due(s, nil); at.Sub(m.now()) != retryAfter {
		t.Errorf("retry at %v", at)
	}
}

func TestClouDNSPresent(t *testing.T) {
	var calls []string
	updated := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.Form.Get("sub-auth-id") != "7" || r.Form.Get("auth-password") != "pw" || r.URL.RawQuery != "" {
			t.Errorf("credentials: %v %q", r.Form, r.URL.RawQuery)
		}
		calls = append(calls, r.URL.Path+" "+r.Form.Get("domain-name")+" "+r.Form.Get("host"))
		switch r.URL.Path {
		case "/dns/get-zone-info.json":
			if r.Form.Get("domain-name") == "example.com" {
				io.WriteString(w, `{"name":"example.com","type":"master"}`)
				return
			}
			io.WriteString(w, `{"status":"Failed","statusDescription":"Missing domain-name"}`)
		case "/dns/add-record.json":
			io.WriteString(w, `{"status":"Success","data":{"id":42}}`)
		case "/dns/is-updated.json":
			updated++
			io.WriteString(w, map[bool]string{false: "false", true: "true"}[updated > 1])
		case "/dns/delete-record.json":
			if r.Form.Get("record-id") != "42" {
				t.Errorf("deleted %s", r.Form.Get("record-id"))
			}
			io.WriteString(w, `{"status":"Success"}`)
		}
	}))
	defer srv.Close()
	c := newClouDNS(ClouDNS{SubAuthID: "7", Password: "pw"})
	c.base, c.poll = srv.URL+"/", time.Millisecond
	remove, err := c.present(context.Background(), "_acme-challenge.nas.home.example.com", "v", func(string, ...any) {})
	if err != nil {
		t.Fatal(err)
	}
	remove()
	got := strings.Join(calls, "\n")
	for _, want := range []string{"/dns/get-zone-info.json home.example.com", "/dns/add-record.json example.com _acme-challenge.nas.home", "/dns/delete-record.json example.com"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
}
