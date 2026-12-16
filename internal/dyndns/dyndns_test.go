package dyndns

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gsid-nl/byonas/internal/certs"
)

// provider is a DNS provider with one record.
type provider struct {
	house   string
	record  string
	err     error
	looks   int
	changes int
}

func (p *provider) Provider() string { return "Test" }

func (p *provider) Address(context.Context, *http.Client) (netip.Addr, error) {
	if p.err != nil {
		return netip.Addr{}, p.err
	}
	return netip.MustParseAddr(p.house), nil
}

func (p *provider) Look(_ context.Context, host string) (certs.Record, error) {
	p.looks++
	if p.record == "" {
		return certs.Record{}, nil
	}
	return certs.Record{ID: "1", Addr: netip.MustParseAddr(p.record)}, nil
}

func (p *provider) Point(_ context.Context, _ certs.Record, a netip.Addr) error {
	p.record = a.String()
	p.changes++
	return nil
}

func testManager(t *testing.T, p *provider) (*Manager, *time.Time) {
	now := time.Unix(1_800_000_000, 0)
	return &Manager{File: filepath.Join(t.TempDir(), "dyndns.json"), Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		names:  func() (certs.Names, error) { return p, nil },
		client: func(context.Context) (*http.Client, error) { return http.DefaultClient, nil },
		now:    func() time.Time { return now }}, &now
}

func TestFollow(t *testing.T) {
	p := &provider{house: "85.1.2.3"}
	m, now := testManager(t, p)
	ctx := context.Background()
	m.look(ctx)
	if p.looks != 0 {
		t.Error("looked while off")
	}
	if r, err := m.Set(ctx, SetArgs{Host: "Home.example.com."}); err != nil || r.Elsewhere != "" || p.record != "85.1.2.3" {
		t.Fatalf("%+v %v %q", r, err, p.record)
	}
	// The same address: the record is left alone, and not even read.
	looks := p.looks
	*now = now.Add(every)
	m.look(ctx)
	if p.looks != looks || p.changes != 1 {
		t.Errorf("looks %d, changes %d", p.looks, p.changes)
	}
	// Another address: the name follows.
	p.house = "85.9.9.9"
	*now = now.Add(every)
	m.look(ctx)
	st, err := m.Status()
	if err != nil || p.record != "85.9.9.9" || st.Host != "home.example.com" || st.Address != "85.9.9.9" || st.Changed != now.Unix() || st.Provider != "Test" {
		t.Errorf("%+v %v, record %s", st, err, p.record)
	}
	// Somebody changed the record: found within a day.
	p.record = "1.1.1.1"
	*now = now.Add(verifyAfter)
	m.look(ctx)
	if p.record != "85.9.9.9" {
		t.Errorf("record %s", p.record)
	}
	// No answer: the error, and since when; then it is fine again.
	p.err = errors.New("no answer")
	*now = now.Add(every)
	m.look(ctx)
	since := now.Unix()
	*now = now.Add(every)
	m.look(ctx)
	if st, _ := m.Status(); st.Error != "no answer" || st.Since != since {
		t.Errorf("%+v", st)
	}
	p.err = nil
	m.look(ctx)
	if st, _ := m.Status(); st.Error != "" || st.Since != 0 || st.Checked != now.Unix() {
		t.Errorf("%+v", st)
	}
	// Off: the record stays.
	if _, err := m.Set(ctx, SetArgs{}); err != nil {
		t.Fatal(err)
	}
	p.house = "85.1.1.1"
	m.look(ctx)
	if st, _ := m.Status(); st.Host != "" || p.record != "85.9.9.9" {
		t.Errorf("%+v, record %s", st, p.record)
	}
}

// TestSetElsewhere: a name that leads to something else, such as a website,
// is not taken without asking.
func TestSetElsewhere(t *testing.T) {
	p := &provider{house: "85.1.2.3", record: "93.184.216.34"}
	m, _ := testManager(t, p)
	ctx := context.Background()
	r, err := m.Set(ctx, SetArgs{Host: "www.example.com"})
	if err != nil || r.Elsewhere != "93.184.216.34" || r.Address != "85.1.2.3" || p.changes != 0 {
		t.Fatalf("%+v %v", r, err)
	}
	if st, _ := m.Status(); st.Host != "" {
		t.Errorf("on already: %+v", st)
	}
	if r, err := m.Set(ctx, SetArgs{Host: "www.example.com", Replace: true}); err != nil || r.Elsewhere != "" || p.record != "85.1.2.3" {
		t.Errorf("%+v %v", r, err)
	}
}

func TestSetRefused(t *testing.T) {
	p := &provider{house: "100.70.1.2"}
	m, _ := testManager(t, p)
	for host, want := range map[string]string{"home": "not a name", "85.1.2.3": "not a name", "home.example.com": "not an address on the internet"} {
		if _, err := m.Set(context.Background(), SetArgs{Host: host}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", host, err)
		}
	}
	m.names = func() (certs.Names, error) { return nil, nil }
	if _, err := m.Set(context.Background(), SetArgs{Host: "home.example.com"}); err == nil || !strings.Contains(err.Error(), "no login") {
		t.Errorf("%v", err)
	}
}
