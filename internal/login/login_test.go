package login

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/gsid-nl/byonas/internal/pam"
	"github.com/gsid-nl/byonas/internal/rpc"
)

func checker(pamErr error, admin bool) *Checker {
	return &Checker{
		Service:    "byonas",
		AdminGroup: "sudo",
		Log:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		PAM:        func(string, string, string, string) error { return pamErr },
		InGroup:    func(string, string) (bool, error) { return admin, nil },
	}
}

func call(t *testing.T, c *Checker, args string) (Result, error) {
	t.Helper()
	res, err := c.Handle(context.Background(), json.RawMessage(args))
	if err != nil {
		return Result{}, err
	}
	return res.(Result), nil
}

func TestLogin(t *testing.T) {
	const args = `{"user":"guido","password":"secret","remote":"127.0.0.1"}`
	cases := []struct {
		name   string
		pamErr error
		admin  bool
		want   Result
	}{
		{"ok", nil, true, Result{OK: true, User: "guido"}},
		{"wrong password", pam.ErrDenied, true, Result{Reason: ReasonDenied}},
		{"expired", pam.ErrPasswordExpired, true, Result{Reason: ReasonExpired}},
		{"not admin", nil, false, Result{Reason: ReasonNotAdmin}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := call(t, checker(c.pamErr, c.admin), args)
			if err != nil || got != c.want {
				t.Fatalf("got %+v, %v; want %+v", got, err, c.want)
			}
		})
	}
}

func TestLoginPAMFault(t *testing.T) {
	_, err := call(t, checker(errors.New("pam: module unknown"), true), `{"user":"guido","password":"x"}`)
	if err == nil {
		t.Fatal("a PAM fault must be an error, not a refused login")
	}
}

func TestLoginBadArgs(t *testing.T) {
	for _, args := range []string{
		`{"user":"-rf","password":"x"}`,
		`{"user":"","password":"x"}`,
		`{"user":"a b","password":"x"}`,
		`{"user":"guido","password":""}`,
		`{"user":"guido","password":"a\u0000b"}`,
		`{"user":"guido","password":"x","extra":1}`,
	} {
		_, err := call(t, checker(nil, true), args)
		var rpcErr *rpc.Error
		if !errors.As(err, &rpcErr) || rpcErr.Code != rpc.CodeBadRequest {
			t.Errorf("%s: got %v, want bad_request", args, err)
		}
	}
}

func TestLockedIn(t *testing.T) {
	shadow := "root:*:20000:0:99999:7:::\nguido:$y$j9T$abc:20000:0:99999:7:::\nold:!$y$j9T$abc:20000:0:99999:7:::\n"
	if lockedIn(shadow, "guido") || !lockedIn(shadow, "old") || lockedIn(shadow, "nobody") {
		t.Fatal("wrong lock state")
	}
}

func TestAccount(t *testing.T) {
	c := checker(nil, true)
	c.Account = func(string, string, string) error { return nil }
	c.Locked = func(string) (bool, error) { return false, nil }
	// root always exists, so the user lookup passes on any test machine.
	res, err := c.HandleAccount(context.Background(), json.RawMessage(`{"user":"root"}`))
	if err != nil || res.(Result) != (Result{OK: true, User: "root"}) {
		t.Fatalf("got %+v, %v", res, err)
	}
	c.Locked = func(string) (bool, error) { return true, nil }
	if res, _ := c.HandleAccount(context.Background(), json.RawMessage(`{"user":"root"}`)); res.(Result).OK {
		t.Fatal("locked account passed")
	}
	c.Locked = func(string) (bool, error) { return false, nil }
	c.Account = func(string, string, string) error { return pam.ErrAccountExpired }
	if res, _ := c.HandleAccount(context.Background(), json.RawMessage(`{"user":"root"}`)); res.(Result).Reason != ReasonExpired {
		t.Fatalf("expired account: got %+v", res)
	}
	if res, _ := c.HandleAccount(context.Background(), json.RawMessage(`{"user":"no-such-user-here"}`)); res.(Result).Reason != ReasonDenied {
		t.Fatalf("unknown user: got %+v", res)
	}
}
