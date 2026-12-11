// Package passkey keeps the passkeys of byonas users: per Linux user name a
// random user handle and the registered credentials, in one JSON file owned
// by byonas-web (/var/lib/byonas/passkeys.json).
//
// A passkey only proves who is at the keyboard. Whether that account may
// still log in (exists, not locked or expired, still an admin) is asked of
// byonasd on every passkey login.
package passkey

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
)

// Passkey is one registered credential.
type Passkey struct {
	Name       string              `json:"name"`
	Created    time.Time           `json:"created"`
	LastUsed   time.Time           `json:"last_used,omitzero"`
	Credential webauthn.Credential `json:"credential"`
}

type account struct {
	// Handle is the WebAuthn user handle: random, so it says nothing about
	// the account and does not carry over when a uid is reused.
	Handle   []byte    `json:"handle"`
	Passkeys []Passkey `json:"passkeys"`
}

type file struct {
	Users map[string]*account `json:"users"`
}

// Store is the passkey file, loaded at start and written on every change.
type Store struct {
	path string
	mu   sync.Mutex
	data file
}

// Open loads path; a missing file is an empty store.
func Open(path string) (*Store, error) {
	s := &Store{path: path, data: file{Users: map[string]*account{}}}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &s.data); err != nil {
		return nil, err
	}
	if s.data.Users == nil {
		s.data.Users = map[string]*account{}
	}
	return s, nil
}

// save writes the file atomically. Called with mu held.
func (s *Store) save() error {
	b, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".passkeys-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path)
}

// User is a webauthn.User for one Linux account.
type User struct {
	name     string
	handle   []byte
	passkeys []Passkey
}

func (u *User) WebAuthnID() []byte          { return u.handle }
func (u *User) WebAuthnName() string        { return u.name }
func (u *User) WebAuthnDisplayName() string { return u.name }
func (u *User) WebAuthnCredentials() []webauthn.Credential {
	creds := make([]webauthn.Credential, len(u.passkeys))
	for i, p := range u.passkeys {
		creds[i] = p.Credential
	}
	return creds
}

// Name is the Linux user name.
func (u *User) Name() string { return u.name }

// UserFor returns name's user, with a new handle if it has no passkeys yet.
// Nothing is written until a passkey is added.
func (s *Store) UserFor(name string) *User {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a, ok := s.data.Users[name]; ok {
		return &User{name: name, handle: a.Handle, passkeys: append([]Passkey(nil), a.Passkeys...)}
	}
	handle := make([]byte, 32)
	rand.Read(handle)
	return &User{name: name, handle: handle}
}

// ByHandle finds the user a passkey login names.
func (s *Store) ByHandle(handle []byte) (*User, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for name, a := range s.data.Users {
		if len(handle) > 0 && bytes.Equal(a.Handle, handle) {
			return &User{name: name, handle: a.Handle, passkeys: append([]Passkey(nil), a.Passkeys...)}, true
		}
	}
	return nil, false
}

// Add stores a new passkey for u.
func (s *Store) Add(u *User, p Passkey) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.data.Users[u.name]
	if !ok {
		a = &account{Handle: u.handle}
		s.data.Users[u.name] = a
	}
	if !bytes.Equal(a.Handle, u.handle) {
		return errors.New("passkey: user handle changed during registration")
	}
	a.Passkeys = append(a.Passkeys, p)
	return s.save()
}

// Used records a login with credential id: its sign counter and when.
func (s *Store) Used(name string, cred *webauthn.Credential, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.data.Users[name]
	if !ok {
		return errors.New("passkey: no such user")
	}
	for i := range a.Passkeys {
		if bytes.Equal(a.Passkeys[i].Credential.ID, cred.ID) {
			a.Passkeys[i].Credential.Authenticator.SignCount = cred.Authenticator.SignCount
			a.Passkeys[i].Credential.Flags = cred.Flags
			a.Passkeys[i].LastUsed = at
			return s.save()
		}
	}
	return errors.New("passkey: no such credential")
}

// List returns name's passkeys, newest first.
func (s *Store) List(name string) []Passkey {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.data.Users[name]
	if !ok {
		return []Passkey{}
	}
	out := append([]Passkey(nil), a.Passkeys...)
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out
}

// ErrNotFound is returned by Delete for a passkey name does not have.
var ErrNotFound = errors.New("passkey: not found")

// Delete removes one of name's passkeys.
func (s *Store) Delete(name string, id []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.data.Users[name]
	if !ok {
		return ErrNotFound
	}
	for i := range a.Passkeys {
		if bytes.Equal(a.Passkeys[i].Credential.ID, id) {
			a.Passkeys = append(a.Passkeys[:i], a.Passkeys[i+1:]...)
			if len(a.Passkeys) == 0 {
				delete(s.data.Users, name)
			}
			return s.save()
		}
	}
	return ErrNotFound
}
