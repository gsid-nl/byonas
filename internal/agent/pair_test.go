package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPairAgain: a machine that is paired again gets the new config, keeps
// the old one beside it, and starts its folder syncs from nothing.
func TestPairAgain(t *testing.T) {
	d := Dirs{Config: t.TempDir(), State: t.TempDir()}
	if Paired(d) {
		t.Error("paired without a config")
	}
	if err := (&Config{Name: "laptop", Token: "old"}).Replace(d); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(d.file() + ".old"); err == nil {
		t.Error("the first pairing left an old config")
	}
	archive := filepath.Join(d.State, "sync-0011.json")
	if err := os.WriteFile(archive, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (&Config{Name: "laptop", Token: "new"}).Replace(d); err != nil {
		t.Fatal(err)
	}
	if c, err := Load(d); err != nil || c.Token != "new" || !Paired(d) {
		t.Errorf("config %+v, %v", c, err)
	}
	if b, err := os.ReadFile(d.file() + ".old"); err != nil || !strings.Contains(string(b), `"token": "old"`) {
		t.Errorf("old config %s, %v", b, err)
	}
	if _, err := os.Stat(archive); err == nil {
		t.Error("the archive of a sync of the old pairing is still there")
	}
}
