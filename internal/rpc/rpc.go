// Package rpc is the protocol between byonas-web and byonasd: one JSON request
// and one JSON response per connection, over a unix socket. A stream action
// (a download) sends its bytes after the response, see stream.go.
//
// byonasd runs as root and only ever listens on that socket. Every action it
// offers is registered by name with Server.Handle; a request for any other name
// is refused. Handlers get their arguments as raw JSON and decode them into a
// typed struct themselves, so each action validates exactly what it accepts.
package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"syscall"
	"time"
)

// MaxRequestBytes caps a request. Actions take names and small option sets;
// anything larger is a mistake or an attack.
const MaxRequestBytes = 1 << 20

// Request asks byonasd to run one action.
type Request struct {
	Action string          `json:"action"`
	Args   json.RawMessage `json:"args,omitempty"`
}

// Response is the answer to one Request: Result when OK, Error otherwise.
type Response struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

// Error is an error that crosses the socket. Code is stable and meant for
// programs; Message is for people.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// Error codes.
const (
	CodeBadRequest    = "bad_request"
	CodeUnknownAction = "unknown_action"
	CodeUnavailable   = "unavailable"
	// CodeFailed: the system refused the action (zpool or zfs said no);
	// Message is its own explanation.
	CodeFailed   = "failed"
	CodeInternal = "internal"
)

// BadRequest is what a handler returns for arguments it will not accept.
func BadRequest(format string, a ...any) *Error {
	return &Error{Code: CodeBadRequest, Message: fmt.Sprintf(format, a...)}
}

// Unavailable is what a handler returns when the tool it needs is missing,
// such as zpool on a machine without ZFS.
func Unavailable(format string, a ...any) *Error {
	return &Error{Code: CodeUnavailable, Message: fmt.Sprintf(format, a...)}
}

// Handler runs one action. args is the raw "args" value of the request, nil
// when it had none.
type Handler func(ctx context.Context, args json.RawMessage) (any, error)

// Server dispatches requests to the registered handlers.
type Server struct {
	log      *slog.Logger
	timeout  time.Duration
	mu       sync.RWMutex
	handlers map[string]Handler
	streams  map[string]StreamHandler
	uploads  map[string]UploadHandler
	// reads, when set: the server runs read-only, only these actions.
	reads map[string]bool
}

// ReadOnlyMessage is the answer to a change while the server is read-only.
const ReadOnlyMessage = "byonas runs read-only and changes nothing. To allow changes, remove -read-only from /etc/default/byonasd and restart byonasd."

// ReadOnly lets only the actions named run, all of them registered: the
// server shows, but changes nothing. Any other action is refused, so one
// added later is refused too until it is named here.
func (s *Server) ReadOnly(actions ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads = map[string]bool{}
	for _, a := range actions {
		if !s.registered(a) {
			panic("rpc: read-only action not registered: " + a)
		}
		s.reads[a] = true
	}
}

// NewServer returns a server with no actions. timeout bounds one request,
// from accepting the connection to writing the response.
func NewServer(log *slog.Logger, timeout time.Duration) *Server {
	return &Server{log: log, timeout: timeout, handlers: map[string]Handler{}, streams: map[string]StreamHandler{}, uploads: map[string]UploadHandler{}}
}

// registered says whether an action is registered, of any kind. Call with
// s.mu held.
func (s *Server) registered(action string) bool {
	_, h := s.handlers[action]
	_, st := s.streams[action]
	_, up := s.uploads[action]
	return h || st || up
}

// Handle registers h under action. Registering a name twice is a programming
// error and panics.
func (s *Server) Handle(action string, h Handler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.registered(action) {
		panic("rpc: action registered twice: " + action)
	}
	s.handlers[action] = h
}

// Serve accepts connections until ctx is done or ln fails.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	go func() {
		<-ctx.Done()
		ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go s.serveConn(ctx, conn)
	}
}

func (s *Server) serveConn(parent context.Context, conn net.Conn) {
	defer conn.Close()
	ctx, cancel := context.WithTimeout(parent, s.timeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	conn.SetDeadline(deadline)

	var req Request
	resp := Response{}
	dec := json.NewDecoder(io.LimitReader(conn, MaxRequestBytes))
	if err := dec.Decode(&req); err != nil {
		resp.Error = BadRequest("request is not valid JSON")
	} else if h, ok := s.stream(req.Action); ok {
		s.serveStream(parent, conn, req, h)
		return
	} else if h, ok := s.upload(req.Action); ok {
		s.serveUpload(parent, conn, req, h, dec.Buffered())
		return
	} else {
		resp = s.Dispatch(ctx, req)
	}
	s.log.Info("action", "action", req.Action, "peer_uid", peerUID(conn), "ok", resp.OK,
		"error", errorCode(resp.Error))
	if err := json.NewEncoder(conn).Encode(resp); err != nil {
		s.log.Warn("writing response", "action", req.Action, "err", err)
	}
}

// Dispatch runs one request. It is the whole server minus the socket, which
// makes it the piece to test.
func (s *Server) Dispatch(ctx context.Context, req Request) Response {
	s.mu.RLock()
	h, ok := s.handlers[req.Action]
	refused := s.reads != nil && !s.reads[req.Action]
	s.mu.RUnlock()
	if !ok {
		return Response{Error: &Error{Code: CodeUnknownAction, Message: "no such action: " + req.Action}}
	}
	if refused {
		return Response{Error: &Error{Code: CodeFailed, Message: ReadOnlyMessage}}
	}
	result, err := h(ctx, req.Args)
	return s.result(req.Action, result, err)
}

// result is the response to a handler's result and error.
func (s *Server) result(action string, result any, err error) Response {
	if err != nil {
		var rpcErr *Error
		if errors.As(err, &rpcErr) {
			return Response{Error: rpcErr}
		}
		s.log.Error("action failed", "action", action, "err", err)
		return Response{Error: &Error{Code: CodeInternal, Message: err.Error()}}
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return Response{Error: &Error{Code: CodeInternal, Message: "encoding result: " + err.Error()}}
	}
	return Response{OK: true, Result: raw}
}

// DecodeArgs decodes args into v and refuses unknown fields, so a typo in a
// caller is an error instead of a silently ignored option.
func DecodeArgs(args json.RawMessage, v any) error {
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return BadRequest("invalid arguments: %v", err)
	}
	return nil
}

// peerUID is the uid of the process on the other end of a unix socket, or -1.
// Logged with every action, so the journal says who asked for what.
func peerUID(conn net.Conn) int {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return -1
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return -1
	}
	uid := -1
	raw.Control(func(fd uintptr) {
		if cred, err := syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED); err == nil {
			uid = int(cred.Uid)
		}
	})
	return uid
}

func errorCode(e *Error) string {
	if e == nil {
		return ""
	}
	return e.Code
}

// Call runs action inside the process, the way Client.Call runs it over
// the socket: for byonasd's own checks, which read what the pages read.
func (s *Server) Call(ctx context.Context, action string, args, result any) error {
	req := Request{Action: action}
	if args != nil {
		raw, err := json.Marshal(args)
		if err != nil {
			return fmt.Errorf("encoding arguments: %w", err)
		}
		req.Args = raw
	}
	resp := s.Dispatch(ctx, req)
	if !resp.OK {
		return resp.Error
	}
	if result == nil {
		return nil
	}
	return json.Unmarshal(resp.Result, result)
}
