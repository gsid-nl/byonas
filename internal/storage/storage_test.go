package storage

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/zfs"
)

// fake returns Actions over one pool, "tank", recording what they do.
func fake(did *[]string) *Actions {
	return &Actions{
		Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		Pools: func(context.Context) ([]zfs.Pool, error) { return []zfs.Pool{{Name: "tank"}}, nil },
		Scrub: func(_ context.Context, pool string, stop bool) error {
			if stop {
				*did = append(*did, "stop "+pool)
			} else {
				*did = append(*did, "scrub "+pool)
			}
			return nil
		},
	}
}

func badRequest(err error) bool {
	var e *rpc.Error
	return errors.As(err, &e) && e.Code == rpc.CodeBadRequest
}

func TestScrub(t *testing.T) {
	var did []string
	a := fake(&did)
	for _, args := range []string{`{"pool":"tank"}`, `{"pool":"tank","stop":true}`} {
		if _, err := a.HandleScrub(context.Background(), json.RawMessage(args)); err != nil {
			t.Fatalf("%s: %v", args, err)
		}
	}
	if len(did) != 2 || did[0] != "scrub tank" || did[1] != "stop tank" {
		t.Fatalf("did %v", did)
	}
	for _, args := range []string{`{"pool":"other"}`, `{"pool":"-x"}`, `{"pool":"tank/data"}`, `{"pool":""}`} {
		if _, err := a.HandleScrub(context.Background(), json.RawMessage(args)); !badRequest(err) {
			t.Errorf("%s: got %v, want bad_request", args, err)
		}
	}
	if len(did) != 2 {
		t.Fatalf("refused requests still acted: %v", did)
	}
}
