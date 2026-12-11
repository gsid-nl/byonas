package disks

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/gsid-nl/byonas/internal/rpc"
)

func TestHandleTest(t *testing.T) {
	cases := []struct {
		name, args, want string // want: the path tested, or "" when refused
	}{
		{"short", `{"disk":"sda","test":"short"}`, "/dev/sda short"},
		{"long", `{"disk":"sda","test":"long"}`, "/dev/sda long"},
		{"no self-tests", `{"disk":"vda","test":"short"}`, ""},
		{"unknown disk", `{"disk":"sdz","test":"short"}`, ""},
		{"a path", `{"disk":"/dev/sda","test":"short"}`, ""},
		{"bad test", `{"disk":"sda","test":"conveyance"}`, ""},
		{"unknown field", `{"disk":"sda","test":"short","force":true}`, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var did string
			a := &Actions{
				Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
				Reader: NewReader(),
				list: func(context.Context) ([]Disk, error) {
					return []Disk{
						{Name: "sda", Path: "/dev/sda", SMART: &SMART{Available: true, CanTest: true}},
						{Name: "vda", Path: "/dev/vda", SMART: &SMART{}},
					}, nil
				},
				test: func(_ context.Context, path, kind string) error { did = path + " " + kind; return nil },
			}
			_, err := a.HandleTest(context.Background(), json.RawMessage(c.args))
			var e *rpc.Error
			switch {
			case c.want == "" && (!errors.As(err, &e) || e.Code != rpc.CodeBadRequest || did != ""):
				t.Fatalf("err %v, did %q; want bad_request and nothing done", err, did)
			case c.want != "" && (err != nil || did != c.want):
				t.Fatalf("err %v, did %q; want %q", err, did, c.want)
			}
		})
	}
}
