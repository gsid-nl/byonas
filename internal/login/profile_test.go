package login

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"

	"github.com/gsid-nl/byonas/internal/pam"
)

// TestProfile: the current password is checked before chpasswd runs, the
// name goes through chfn, and only admins change anything.
func TestProfile(t *testing.T) {
	var calls []string
	var stdin string
	pamErr := error(nil)
	admin := true
	c := &Checker{
		Service: "byonas", AdminGroup: "sudo", Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		PAM:     func(_, _, _, _ string) error { return pamErr },
		InGroup: func(string, string) (bool, error) { return admin, nil },
		Run: func(_ context.Context, in []byte, name string, args ...string) ([]byte, error) {
			calls = append(calls, name+" "+fmt.Sprint(args))
			stdin = string(in)
			return nil, nil
		},
	}
	ctx := context.Background()
	pamErr = pam.ErrDenied
	if err := c.SetPassword(ctx, PasswordArgs{User: "guido", Current: "wrong", Password: "newpassword"}); err != ErrWrongPassword {
		t.Errorf("wrong current password: %v", err)
	}
	pamErr = nil
	for name, a := range map[string]PasswordArgs{
		"short":    {User: "guido", Current: "old", Password: "short"},
		"same":     {User: "guido", Current: "samesame1", Password: "samesame1"},
		"newline":  {User: "guido", Current: "old", Password: "new\npassword"},
		"bad user": {User: "gu:ido", Current: "old", Password: "newpassword"},
	} {
		if err := c.SetPassword(ctx, a); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := c.SetName(ctx, NameArgs{User: "guido", FullName: "Smit, Guido"}); err == nil {
		t.Error("a comma in the name")
	}
	if len(calls) != 0 {
		t.Fatalf("calls on refusals: %q", calls)
	}
	if err := c.SetPassword(ctx, PasswordArgs{User: "guido", Current: "old", Password: "newpassword"}); err != nil || stdin != "guido:newpassword\n" {
		t.Errorf("password: %v, stdin %q", err, stdin)
	}
	if err := c.SetName(ctx, NameArgs{User: "guido", FullName: " Guido Smit "}); err != nil {
		t.Fatal(err)
	}
	if calls[1] != "chfn [-f Guido Smit guido]" {
		t.Errorf("calls %q", calls)
	}
	admin = false
	if err := c.SetName(ctx, NameArgs{User: "guido", FullName: "X"}); err == nil {
		t.Error("not an admin, still changed")
	}
}
