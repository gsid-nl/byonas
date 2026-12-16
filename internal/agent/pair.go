package agent

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/gsid-nl/byonas/internal/atomicfile"
)

// Paired says whether this machine has a config, also one that cannot be
// read.
func Paired(d Dirs) bool {
	_, err := os.Stat(d.file())
	return err == nil
}

// Replace makes c the config of this machine after a new pairing. The one
// it had stays beside it as agent.json.old: it has the password of the old
// backups. What folder sync knew goes, as byonas gives every synced folder
// of a newly paired machine a new ID. The agent must not be running: it
// would write its old config back.
func (c *Config) Replace(d Dirs) error {
	old, err := os.ReadFile(d.file())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil {
		if err := atomicfile.Write(d.file()+".old", old, 0o600); err != nil {
			return err
		}
	}
	if err := c.Save(d); err != nil {
		return err
	}
	archives, _ := filepath.Glob(filepath.Join(d.State, "sync-*.json"))
	for _, f := range archives {
		os.Remove(f)
	}
	return nil
}
