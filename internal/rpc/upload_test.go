package rpc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"
	"testing"
)

// TestUpload: every byte arrives over several frames; a handler that
// refuses early, and a body that fails on the caller's side, both end it
// cleanly.
func TestUpload(t *testing.T) {
	data := bytes.Repeat([]byte("byonas "), 50_000)
	s := testServer()
	gotErr := make(chan error, 1)
	s.HandleUpload("put", func(ctx context.Context, args json.RawMessage, body io.Reader) (any, error) {
		var in struct{ Refuse bool }
		if err := DecodeArgs(args, &in); err != nil {
			return nil, err
		}
		if in.Refuse {
			return nil, BadRequest("no room")
		}
		h := sha256.New()
		n, err := io.Copy(h, body)
		if err != nil {
			gotErr <- err
			return nil, err
		}
		return map[string]any{"size": n, "sha256": hex.EncodeToString(h.Sum(nil))}, nil
	})
	sock := filepath.Join(t.TempDir(), "s.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Serve(ctx, ln)
	c := &Client{Socket: sock}

	var out struct {
		Size   int64
		SHA256 string
	}
	if err := c.Upload(ctx, "put", map[string]bool{}, bytes.NewReader(data), &out); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if out.Size != int64(len(data)) || out.SHA256 != hex.EncodeToString(sum[:]) {
		t.Errorf("upload arrived as %d bytes %s", out.Size, out.SHA256)
	}

	var rerr *Error
	if err := c.Upload(ctx, "put", map[string]bool{"Refuse": true}, bytes.NewReader(data), nil); !errors.As(err, &rerr) || rerr.Code != CodeBadRequest {
		t.Errorf("refused upload: %v", err)
	}

	broken := &failAfter{r: bytes.NewReader(data[:100_000]), err: errors.New("disk read error")}
	if err := c.Upload(ctx, "put", map[string]bool{}, broken, nil); err == nil || err.Error() != "disk read error" {
		t.Errorf("caller's body failed: %v", err)
	}
	if err := <-gotErr; !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("handler saw %v, want io.ErrUnexpectedEOF", err)
	}
}
