package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"
)

// failAfter gives data, then fails the way a restic that dies halfway does.
type failAfter struct {
	r   io.Reader
	err error
}

func (f *failAfter) Read(p []byte) (int, error) {
	n, err := f.r.Read(p)
	if err == io.EOF {
		return n, f.err
	}
	return n, err
}

func (f *failAfter) Close() error { return nil }

func TestStream(t *testing.T) {
	data := bytes.Repeat([]byte("byonas "), 50_000) // several frames
	s := testServer()
	closed := make(chan struct{}, 4)
	s.HandleStream("file", func(ctx context.Context, args json.RawMessage) (any, io.ReadCloser, error) {
		var in struct {
			Fail, Refuse bool
		}
		if err := DecodeArgs(args, &in); err != nil {
			return nil, nil, err
		}
		if in.Refuse {
			return nil, nil, BadRequest("no such file")
		}
		var r io.Reader = bytes.NewReader(data)
		if in.Fail {
			r = &failAfter{r: r, err: &Error{Code: CodeFailed, Message: "restic dump: pack missing"}}
		}
		go func() {
			<-ctx.Done()
			closed <- struct{}{}
		}()
		return map[string]string{"name": "f.txt"}, io.NopCloser(r), nil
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

	var meta struct{ Name string }
	body, err := c.Stream(ctx, "file", map[string]bool{"Fail": false}, &meta)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(body)
	body.Close()
	if err != nil || !bytes.Equal(got, data) || meta.Name != "f.txt" {
		t.Fatalf("got %d bytes, err %v, meta %+v; want %d bytes", len(got), err, meta, len(data))
	}
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the handler's context outlived its stream")
	}

	body, err = c.Stream(ctx, "file", map[string]bool{"Fail": true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err = io.ReadAll(body)
	body.Close()
	var rerr *Error
	if !errors.As(err, &rerr) || rerr.Code != CodeFailed || len(got) != len(data) {
		t.Errorf("a stream that broke off: %d bytes, err %v", len(got), err)
	}

	if _, err := c.Stream(ctx, "file", map[string]bool{"Refuse": true}, nil); !errors.As(err, &rerr) || rerr.Code != CodeBadRequest {
		t.Errorf("a refused stream: %v", err)
	}

	s.ReadOnly("echo")
	if _, err := c.Stream(ctx, "file", map[string]bool{}, nil); !errors.As(err, &rerr) || rerr.Message != ReadOnlyMessage {
		t.Errorf("a stream that is not a read ran read-only: %v", err)
	}
}
