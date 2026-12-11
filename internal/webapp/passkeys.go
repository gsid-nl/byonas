package webapp

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/gsid-nl/byonas/internal/login"
	"github.com/gsid-nl/byonas/internal/passkey"
)

// ceremonyTTL is how long a started registration or login may take.
const ceremonyTTL = 5 * time.Minute

// Passkeys need a name the browser trusts: a certificate it accepts for the
// host in the address bar, or localhost. byonas-web decides per request,
// through PasskeyHost, and binds every passkey to that host (the WebAuthn
// RP ID). A passkey made on nas.example.org works there, not on its IP.

type ceremony struct {
	kind string // "register" or "login"
	user string // register: who is adding a passkey
	// account is that user as begin saw it: a first passkey gets the random
	// user handle made there, which finish must store.
	account *passkey.User
	host    string
	data    webauthn.SessionData
	expires time.Time
}

type ceremonies struct {
	mu sync.Mutex
	m  map[string]*ceremony
}

func (c *ceremonies) put(cer *ceremony) string {
	b := make([]byte, 24)
	rand.Read(b)
	token := base64.RawURLEncoding.EncodeToString(b)
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	for k, v := range c.m {
		if now.After(v.expires) {
			delete(c.m, k)
		}
	}
	cer.expires = now.Add(ceremonyTTL)
	c.m[token] = cer
	return token
}

// take returns and removes a ceremony: each one can be finished once.
func (c *ceremonies) take(token, kind, host string) (*ceremony, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cer, ok := c.m[token]
	delete(c.m, token)
	if !ok || cer.kind != kind || cer.host != host || time.Now().After(cer.expires) {
		return nil, false
	}
	return cer, true
}

// relyingParty returns the WebAuthn configuration for this request's host,
// or nil when passkeys cannot work here.
func (a *app) relyingParty(r *http.Request) (*webauthn.WebAuthn, string) {
	if a.passkeys == nil || a.passkeyHost == nil {
		return nil, ""
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(r.Host); err == nil {
		host = h
	}
	host = strings.ToLower(host)
	if host == "" || !a.passkeyHost(host) {
		return nil, ""
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	wa, err := webauthn.New(&webauthn.Config{
		RPID:          host,
		RPDisplayName: "byonas",
		RPOrigins:     []string{scheme + "://" + r.Host},
	})
	if err != nil {
		a.log.Warn("passkeys unavailable for host", "host", host, "err", err)
		return nil, ""
	}
	return wa, host
}

type passkeysAvailable struct {
	Available bool `json:"available"`
}

func (a *app) passkeysAvailable(w http.ResponseWriter, r *http.Request) {
	wa, _ := a.relyingParty(r)
	writeJSON(w, http.StatusOK, passkeysAvailable{Available: wa != nil})
}

type beginResponse struct {
	Ceremony string `json:"ceremony"`
	Options  any    `json:"options"`
}

type finishRequest struct {
	Ceremony   string          `json:"ceremony"`
	Name       string          `json:"name"`
	Credential json.RawMessage `json:"credential"`
}

type passkeyView struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Created  time.Time `json:"created"`
	LastUsed time.Time `json:"last_used,omitzero"`
}

var errNoPasskeys = apiError{Error: "Passkeys need a certificate the browser trusts for this address. See /etc/default/byonas-web."}

// postOK applies the checks every state-changing passkey call needs.
func postOK(w http.ResponseWriter, r *http.Request) bool {
	if !sameOrigin(r) || !isJSON(r) {
		writeJSON(w, http.StatusForbidden, apiError{Error: "Cross-site or non-JSON request refused."})
		return false
	}
	return true
}

func readFinish(w http.ResponseWriter, r *http.Request) (finishRequest, bool) {
	var req finishRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, apiError{Error: "Invalid request."})
		return req, false
	}
	return req, true
}

func (a *app) registerBegin(w http.ResponseWriter, r *http.Request) {
	if !postOK(w, r) {
		return
	}
	wa, host := a.relyingParty(r)
	if wa == nil {
		writeJSON(w, http.StatusConflict, errNoPasskeys)
		return
	}
	name, _ := a.currentUser(r)
	u := a.passkeys.UserFor(name)
	exclude := make([]protocol.CredentialDescriptor, 0, len(u.WebAuthnCredentials()))
	for _, c := range u.WebAuthnCredentials() {
		exclude = append(exclude, c.Descriptor())
	}
	options, data, err := wa.BeginRegistration(u,
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			ResidentKey:        protocol.ResidentKeyRequirementRequired,
			RequireResidentKey: protocol.ResidentKeyRequired(),
			UserVerification:   protocol.VerificationRequired,
		}),
		webauthn.WithConveyancePreference(protocol.PreferNoAttestation),
		webauthn.WithExclusions(exclude),
	)
	if err != nil {
		a.internal(w, "passkey registration", err)
		return
	}
	token := a.ceremonies.put(&ceremony{kind: "register", user: name, account: u, host: host, data: *data})
	writeJSON(w, http.StatusOK, beginResponse{Ceremony: token, Options: options})
}

func (a *app) registerFinish(w http.ResponseWriter, r *http.Request) {
	if !postOK(w, r) {
		return
	}
	wa, host := a.relyingParty(r)
	if wa == nil {
		writeJSON(w, http.StatusConflict, errNoPasskeys)
		return
	}
	req, ok := readFinish(w, r)
	if !ok {
		return
	}
	name, _ := a.currentUser(r)
	cer, ok := a.ceremonies.take(req.Ceremony, "register", host)
	if !ok || cer.user != name {
		writeJSON(w, http.StatusBadRequest, apiError{Error: "This request has expired. Try again."})
		return
	}
	label := strings.TrimSpace(req.Name)
	if label == "" || len(label) > 64 {
		writeJSON(w, http.StatusBadRequest, apiError{Error: "Give the passkey a name of at most 64 characters."})
		return
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(req.Credential)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, apiError{Error: "The passkey was not accepted."})
		return
	}
	u := cer.account
	cred, err := wa.CreateCredential(u, cer.data, parsed)
	if err != nil {
		a.log.Info("passkey registration refused", "user", name, "err", err)
		writeJSON(w, http.StatusBadRequest, apiError{Error: "The passkey was not accepted."})
		return
	}
	pk := passkey.Passkey{Name: label, Created: time.Now().UTC(), Credential: *cred}
	if err := a.passkeys.Add(u, pk); err != nil {
		a.internal(w, "saving passkey", err)
		return
	}
	a.log.Info("passkey added", "user", name, "name", label, "host", host)
	writeJSON(w, http.StatusOK, viewOf(pk))
}

func (a *app) listPasskeys(w http.ResponseWriter, r *http.Request) {
	if a.passkeys == nil {
		writeJSON(w, http.StatusOK, []passkeyView{})
		return
	}
	name, _ := a.currentUser(r)
	list := a.passkeys.List(name)
	out := make([]passkeyView, len(list))
	for i, p := range list {
		out[i] = viewOf(p)
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *app) deletePasskey(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		writeJSON(w, http.StatusForbidden, apiError{Error: "Cross-site request refused."})
		return
	}
	id, err := base64.RawURLEncoding.DecodeString(r.PathValue("id"))
	if err != nil || a.passkeys == nil {
		writeJSON(w, http.StatusNotFound, apiError{Error: "No such passkey."})
		return
	}
	name, _ := a.currentUser(r)
	switch err := a.passkeys.Delete(name, id); {
	case errors.Is(err, passkey.ErrNotFound):
		writeJSON(w, http.StatusNotFound, apiError{Error: "No such passkey."})
	case err != nil:
		a.internal(w, "deleting passkey", err)
	default:
		a.log.Info("passkey removed", "user", name)
		w.WriteHeader(http.StatusNoContent)
	}
}

func (a *app) loginBegin(w http.ResponseWriter, r *http.Request) {
	if !postOK(w, r) {
		return
	}
	wa, host := a.relyingParty(r)
	if wa == nil {
		writeJSON(w, http.StatusConflict, errNoPasskeys)
		return
	}
	options, data, err := wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		a.internal(w, "passkey login", err)
		return
	}
	token := a.ceremonies.put(&ceremony{kind: "login", host: host, data: *data})
	writeJSON(w, http.StatusOK, beginResponse{Ceremony: token, Options: options})
}

func (a *app) loginFinish(w http.ResponseWriter, r *http.Request) {
	if !postOK(w, r) {
		return
	}
	wa, host := a.relyingParty(r)
	if wa == nil {
		writeJSON(w, http.StatusConflict, errNoPasskeys)
		return
	}
	addr := clientAddr(r)
	if a.tooManyFailures(w, addr) {
		return
	}
	req, ok := readFinish(w, r)
	if !ok {
		return
	}
	cer, ok := a.ceremonies.take(req.Ceremony, "login", host)
	if !ok {
		writeJSON(w, http.StatusBadRequest, apiError{Error: "This request has expired. Try again."})
		return
	}
	refused := func() {
		a.throttle.fail(addr)
		writeJSON(w, http.StatusUnauthorized, apiError{Error: "This passkey is not known here."})
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(req.Credential)
	if err != nil {
		refused()
		return
	}
	found, cred, err := wa.ValidatePasskeyLogin(func(_, handle []byte) (webauthn.User, error) {
		u, ok := a.passkeys.ByHandle(handle)
		if !ok {
			return nil, errors.New("unknown user handle")
		}
		return u, nil
	}, cer.data, parsed)
	if err != nil || cred.Authenticator.CloneWarning {
		a.log.Info("passkey login refused", "remote", addr, "err", err)
		refused()
		return
	}
	u := found.(*passkey.User)

	// The passkey is right; may this account log in now?
	var res login.Result
	if err := a.daemon.Call(r.Context(), "auth.account", login.AccountArgs{User: u.Name(), Remote: addr}, &res); err != nil {
		a.log.Error("account check failed", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, apiError{Error: "The login could not be checked. Is the byonasd service running?"})
		return
	}
	if !res.OK {
		a.refuse(w, addr, res.Reason)
		return
	}
	if err := a.passkeys.Used(u.Name(), cred, time.Now().UTC()); err != nil {
		a.log.Warn("recording passkey use", "err", err)
	}
	a.startSession(w, r, addr, res.User)
}

func viewOf(p passkey.Passkey) passkeyView {
	return passkeyView{
		ID:       base64.RawURLEncoding.EncodeToString(p.Credential.ID),
		Name:     p.Name,
		Created:  p.Created,
		LastUsed: p.LastUsed,
	}
}

func (a *app) internal(w http.ResponseWriter, what string, err error) {
	a.log.Error(what, "err", err)
	writeJSON(w, http.StatusInternalServerError, apiError{Error: "Something went wrong in byonas-web; the journal has the details."})
}
