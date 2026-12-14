package rpc

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

// An upload action takes bytes after its request, such as a file to write:
// the frames of a stream (stream.go), from the caller, ended by a frame of
// length 0. The handler reads them as its body; one JSON response follows
// once it is done. A caller that stops halfway closes its side, and the
// body then ends with io.ErrUnexpectedEOF instead of io.EOF.

// UploadHandler runs an upload action. body ends with io.EOF only when
// every byte arrived; ctx lives as long as the upload.
type UploadHandler func(ctx context.Context, args json.RawMessage, body io.Reader) (any, error)

// HandleUpload registers an upload action under action.
func (s *Server) HandleUpload(action string, h UploadHandler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.registered(action) {
		panic("rpc: action registered twice: " + action)
	}
	s.uploads[action] = h
}

func (s *Server) upload(action string) (UploadHandler, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	h, ok := s.uploads[action]
	return h, ok
}

// serveUpload runs an upload action: the body may take as long as it takes
// while the caller keeps sending.
func (s *Server) serveUpload(ctx context.Context, conn net.Conn, req Request, h UploadHandler, buffered io.Reader) {
	s.mu.RLock()
	refused := s.reads != nil && !s.reads[req.Action]
	s.mu.RUnlock()
	conn.SetDeadline(time.Time{})
	var resp Response
	if refused {
		resp.Error = &Error{Code: CodeFailed, Message: ReadOnlyMessage}
	} else {
		// The request's own line ends with a newline the decoder left.
		br := bufio.NewReaderSize(io.MultiReader(buffered, idleReader{conn}), 4+frameSize)
		if b, err := br.Peek(1); err == nil && b[0] == '\n' {
			br.Discard(1)
		}
		body := &frameBody{r: br}
		result, err := h(ctx, req.Args, body)
		resp = s.result(req.Action, result, err)
	}
	s.log.Info("action", "action", req.Action, "peer_uid", peerUID(conn), "ok", resp.OK, "error", errorCode(resp.Error))
	if err := json.NewEncoder(idleWriter{conn}).Encode(resp); err != nil {
		s.log.Warn("writing response", "action", req.Action, "err", err)
	}
}

// idleReader gives every read StreamIdle, so a caller that stops sending
// does not hold byonasd forever.
type idleReader struct{ conn net.Conn }

func (r idleReader) Read(p []byte) (int, error) {
	r.conn.SetReadDeadline(time.Now().Add(StreamIdle))
	return r.conn.Read(p)
}

// frameBody reads the frames of an upload, up to the end frame.
type frameBody struct {
	r    io.Reader
	left int
	err  error
}

func (f *frameBody) Read(p []byte) (int, error) {
	if f.err != nil {
		return 0, f.err
	}
	if f.left == 0 {
		var hdr [4]byte
		if _, err := io.ReadFull(f.r, hdr[:]); err != nil {
			f.err = broke(err)
			return 0, f.err
		}
		f.left = int(binary.BigEndian.Uint32(hdr[:]))
		if f.left == 0 {
			f.err = io.EOF
			return 0, f.err
		}
		if f.left > frameSize {
			f.err = errors.New("upload frame too large")
			return 0, f.err
		}
	}
	n, err := f.r.Read(p[:min(len(p), f.left)])
	f.left -= n
	if err != nil {
		f.err = broke(err)
		if n > 0 {
			return n, nil
		}
		return 0, f.err
	}
	return n, nil
}

// Upload runs an upload action: body goes to byonasd in frames, and
// result gets its answer. An error reading body is returned as it is,
// after byonasd was told the upload broke off.
func (c *Client) Upload(ctx context.Context, action string, args any, body io.Reader, result any) error {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.Socket)
	if err != nil {
		return fmt.Errorf("connecting to byonasd: %w", err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	req := Request{Action: action}
	if args != nil {
		raw, err := json.Marshal(args)
		if err != nil {
			return fmt.Errorf("encoding arguments: %w", err)
		}
		req.Args = raw
	}
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return fmt.Errorf("sending request: %w", err)
	}
	_, sendErr := sendFrames(conn, body)
	var we writeError
	switch {
	case sendErr == nil:
		var end [4]byte
		if _, err := conn.Write(end[:]); err != nil {
			sendErr = writeError{err}
		}
	case !errors.As(sendErr, &we):
		// The body failed here: byonasd sees the upload end early.
		if uc, ok := conn.(*net.UnixConn); ok {
			uc.CloseWrite()
		}
	}
	var resp Response
	if err := json.NewDecoder(io.LimitReader(conn, 64<<20)).Decode(&resp); err != nil {
		if sendErr != nil {
			return sendErr
		}
		return fmt.Errorf("reading response: %w", err)
	}
	if sendErr != nil && !errors.As(sendErr, &we) {
		return sendErr
	}
	if !resp.OK {
		if resp.Error == nil {
			return &Error{Code: CodeInternal, Message: "byonasd answered without a result or an error"}
		}
		return resp.Error
	}
	if result == nil {
		return nil
	}
	return json.Unmarshal(resp.Result, result)
}
