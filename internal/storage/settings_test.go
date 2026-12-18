package storage

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestSettings(t *testing.T) {
	for _, c := range []struct {
		args    string
		did     []string
		refusal string
	}{
		{`{"pool":"tank","autotrim":true}`, []string{"set tank autotrim=on"}, ""},
		{`{"pool":"tank","autotrim":false}`, []string{"set tank autotrim=off"}, ""},
		{`{"pool":"tank","autoreplace":true}`, nil, "unknown field"},
		{`{"pool":"tank"}`, nil, "no setting to change"},
		{`{"pool":"nope","autotrim":true}`, nil, "no pool named nope"},
		{`{"pool":"-x","autotrim":true}`, nil, "invalid pool name"},
	} {
		a, f := actions()
		_, err := a.HandleSettings(context.Background(), json.RawMessage(c.args))
		if c.refusal != "" {
			if err == nil || !strings.Contains(err.Error(), c.refusal) {
				t.Errorf("%s: got %v, want %q", c.args, err, c.refusal)
			}
			continue
		}
		if err != nil || !slices.Equal(f.did, c.did) {
			t.Errorf("%s: did %v, %v; want %v", c.args, f.did, err, c.did)
		}
	}
}

func TestExpand(t *testing.T) {
	a, f := actions()
	f.pools = removePools()
	if _, err := a.HandleExpand(context.Background(), json.RawMessage(`{"pool":"tank"}`)); err == nil || !strings.Contains(err.Error(), "already uses all the space") {
		t.Fatalf("nothing to gain: got %v", err)
	}
	f.pools[0].ExpandSize = 1 << 30
	if _, err := a.HandleExpand(context.Background(), json.RawMessage(`{"pool":"tank"}`)); err != nil {
		t.Fatal(err)
	}
	// Every ONLINE disk that holds data or the log, not the failed one,
	// the cache or the spares.
	if want := []string{"expand tank [g1 g2 g3 g5 g6]"}; !slices.Equal(f.did, want) {
		t.Fatalf("did %v, want %v", f.did, want)
	}
}
