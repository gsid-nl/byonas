package passkey

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
)

func TestStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "passkeys.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	u := s.UserFor("guido")
	if len(u.WebAuthnID()) != 32 {
		t.Fatal("no random handle")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("file written before a passkey was added")
	}

	now := time.Now().UTC().Truncate(time.Second)
	if err := s.Add(u, Passkey{Name: "laptop", Created: now, Credential: webauthn.Credential{ID: []byte{1, 2, 3}}}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file: %v, mode %v", err, fi.Mode())
	}

	// A fresh Open sees the same user under the same handle.
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	found, ok := s2.ByHandle(u.WebAuthnID())
	if !ok || found.Name() != "guido" || len(found.WebAuthnCredentials()) != 1 {
		t.Fatalf("ByHandle: %+v, %v", found, ok)
	}

	cred := webauthn.Credential{ID: []byte{1, 2, 3}, Authenticator: webauthn.Authenticator{SignCount: 7}}
	if err := s2.Used("guido", &cred, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if l := s2.List("guido"); len(l) != 1 || l[0].Credential.Authenticator.SignCount != 7 || l[0].LastUsed.IsZero() {
		t.Fatalf("after Used: %+v", l)
	}

	if err := s2.Delete("guido", []byte{9}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete unknown: %v", err)
	}
	if err := s2.Delete("guido", []byte{1, 2, 3}); err != nil {
		t.Fatal(err)
	}
	if _, ok := s2.ByHandle(u.WebAuthnID()); ok {
		t.Fatal("user with no passkeys left still found")
	}
}
