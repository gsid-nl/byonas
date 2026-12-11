package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"
)

func testServer() *Server {
	s := NewServer(slog.New(slog.NewTextHandler(io.Discard, nil)), time.Second)
	s.Handle("echo", func(ctx context.Context, args json.RawMessage) (any, error) {
		var in struct {
			Name string `json:"name"`
		}
		if err := DecodeArgs(args, &in); err != nil {
			return nil, err
		}
		if in.Name == "" {
			return nil, BadRequest("name is required")
		}
		return map[string]string{"name": in.Name}, nil
	})
	s.Handle("broken", func(ctx context.Context, args json.RawMessage) (any, error) {
		return nil, errors.New("disk on fire")
	})
	return s
}

func TestDispatch(t *testing.T) {
	s := testServer()
	cases := []struct {
		name, action, args, code, result string
	}{
		{"result", "echo", `{"name":"tank"}`, "", `{"name":"tank"}`},
		{"unknown action", "pools.destroy", `{}`, CodeUnknownAction, ""},
		{"unknown argument", "echo", `{"name":"tank","force":true}`, CodeBadRequest, ""},
		{"handler refuses", "echo", `{}`, CodeBadRequest, ""},
		{"no arguments", "echo", ``, CodeBadRequest, ""},
		{"plain error", "broken", ``, CodeInternal, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			resp := s.Dispatch(context.Background(), Request{Action: c.action, Args: json.RawMessage(c.args)})
			if c.code == "" {
				if !resp.OK || string(resp.Result) != c.result {
					t.Fatalf("got ok=%v result=%s error=%v, want result %s", resp.OK, resp.Result, resp.Error, c.result)
				}
				return
			}
			if resp.OK || resp.Error == nil || resp.Error.Code != c.code {
				t.Fatalf("got ok=%v error=%v, want code %s", resp.OK, resp.Error, c.code)
			}
		})
	}
}

func TestReadOnly(t *testing.T) {
	s := testServer()
	s.ReadOnly("echo")
	if r := s.Dispatch(context.Background(), Request{Action: "echo", Args: json.RawMessage(`{"name":"a"}`)}); r.Error != nil {
		t.Errorf("a read refused: %v", r.Error)
	}
	if r := s.Dispatch(context.Background(), Request{Action: "broken"}); r.Error == nil || r.Error.Message != ReadOnlyMessage {
		t.Errorf("a change ran: %+v", r.Error)
	}
	defer func() {
		if recover() == nil {
			t.Error("an unknown read action was accepted")
		}
	}()
	s.ReadOnly("ecko")
}
