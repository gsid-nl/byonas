package webapp

import (
	"context"
	"os"
	"sync"
	"time"

	"github.com/gsid-nl/byonas/internal/agentproto"
	"github.com/gsid-nl/byonas/internal/backup"
	"github.com/gsid-nl/byonas/internal/certs"
)

// agentTLS is what an agent that reaches byonas-web at host trusts byonas
// and the backup server by, for its check-in: so a renewed self-signed
// certificate, or Let's Encrypt, reaches it while it still trusts byonas.
// nil when byonas-web cannot tell.
func (a *app) agentTLS(ctx context.Context, host string) *agentproto.TLS {
	if a.certFingerprint == nil || a.certKeyPin == nil {
		return nil
	}
	t := &agentproto.TLS{}
	if a.passkeyHost == nil || !a.passkeyHost(host) {
		// Not a certificate the system trusts for host: pin it.
		t.Fingerprint, t.KeyPin = a.certFingerprint(host), a.certKeyPin(host)
		if t.Fingerprint == "" || t.KeyPin == "" {
			return nil
		}
	}
	t.Repo = a.repoTLS.get(ctx, a)
	return t
}

// repoTLSCache keeps the backup server's certificate as an agent needs
// it, read again when the file changes.
type repoTLSCache struct {
	file string

	mu    sync.Mutex
	stamp string
	repo  *agentproto.RepoTLS
}

func (c *repoTLSCache) get(ctx context.Context, a *app) *agentproto.RepoTLS {
	fi, err := os.Stat(c.file)
	if err != nil {
		return nil
	}
	stamp := fi.ModTime().String() + "/" + fi.Name()
	c.mu.Lock()
	defer c.mu.Unlock()
	if stamp == c.stamp {
		return c.repo
	}
	b, err := os.ReadFile(c.file)
	if err != nil {
		return nil
	}
	var repo *agentproto.RepoTLS
	switch kind, _, cert := backup.CertInfo(b); kind {
	case "self-signed":
		repo = &agentproto.RepoTLS{Certificate: cert}
	case "letsencrypt":
		// restic has to use the name the certificate is for.
		var cs certs.Status
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if err := a.daemon.Call(cctx, "certs.status", nil, &cs); err != nil || cs.Host == "" {
			return nil
		}
		repo = &agentproto.RepoTLS{Host: cs.Host}
	default:
		return nil
	}
	c.stamp, c.repo = stamp, repo
	return repo
}
