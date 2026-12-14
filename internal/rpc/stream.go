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

// A stream action answers with bytes, such as a file to download, after its
// JSON response. The bytes go in frames: a 4-byte big-endian length and that
// many bytes. A frame of length 0 ends the stream, followed by one JSON line:
// null when every byte was sent, else the *Error that cut it short. A
// connection that ends without that frame broke off.

// StreamHandler runs a stream action. meta is the JSON result, body the
// bytes that follow it; body is closed once it is sent or the caller is
// gone. ctx lives as long as the stream, not just the request.
type StreamHandler func(ctx context.Context, args json.RawMessage) (meta any, body io.ReadCloser, err error)

// StreamIdle is how long one write of a stream may block before byonasd
// gives up on the reader.
const StreamIdle = 2 * time.Minute

const frameSize = 64 << 10

// HandleStream registers a stream action under action.
func (s *Server) HandleStream(action string, h StreamHandler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, dup := s.handlers[action]
	if _, dupStream := s.streams[action]; dup || dupStream {
		panic("rpc: action registered twice: " + action)
	}
	s.streams[action] = h
}

func (s *Server) stream(action string) (StreamHandler, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	h, ok := s.streams[action]
	return h, ok
}

// serveStream answers a stream action: the response, then the frames. The
// handler has the server's timeout to start; the stream itself may take as
// long as it takes while the reader keeps reading.
func (s *Server) serveStream(ctx context.Context, conn net.Conn, req Request, h StreamHandler) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s.mu.RLock()
	refused := s.reads != nil && !s.reads[req.Action]
	s.mu.RUnlock()

	var resp Response
	var body io.ReadCloser
	if refused {
		resp.Error = &Error{Code: CodeFailed, Message: ReadOnlyMessage}
	} else {
		late := time.AfterFunc(s.timeout, cancel)
		meta, b, err := h(ctx, req.Args)
		late.Stop()
		body = b
		resp = s.result(req.Action, meta, err)
	}
	if body != nil {
		defer body.Close()
	}
	s.log.Info("action", "action", req.Action, "peer_uid", peerUID(conn), "ok", resp.OK, "error", errorCode(resp.Error))
	conn.SetDeadline(time.Time{})
	w := idleWriter{conn}
	if err := json.NewEncoder(w).Encode(resp); err != nil || !resp.OK || body == nil {
		return
	}
	n, err := sendFrames(w, body)
	var end *Error
	if err != nil {
		var we writeError
		if errors.As(err, &we) {
			s.log.Warn("stream reader gone", "action", req.Action, "sent", n, "err", err)
			return
		}
		s.log.Error("stream failed", "action", req.Action, "sent", n, "err", err)
		if !errors.As(err, &end) {
			end = &Error{Code: CodeFailed, Message: err.Error()}
		}
	}
	var trailer [4]byte
	if _, err := w.Write(trailer[:]); err == nil {
		json.NewEncoder(w).Encode(end)
	}
}

// writeError is a failed write to the reader, as opposed to a failed read
// of the body.
type writeError struct{ error }

func (e writeError) Unwrap() error { return e.error }

// sendFrames copies body to w in frames, up to the end frame.
func sendFrames(w io.Writer, body io.Reader) (int64, error) {
	buf := make([]byte, 4+frameSize)
	var sent int64
	for {
		n, rerr := body.Read(buf[4:])
		if n > 0 {
			binary.BigEndian.PutUint32(buf[:4], uint32(n))
			if _, err := w.Write(buf[:4+n]); err != nil {
				return sent, writeError{err}
			}
			sent += int64(n)
		}
		if rerr == io.EOF {
			return sent, nil
		}
		if rerr != nil {
			return sent, rerr
		}
	}
}

// idleWriter gives every write StreamIdle, so a reader that stops reading
// does not hold byonasd's process forever, while a slow one still gets
// everything.
type idleWriter struct{ conn net.Conn }

func (w idleWriter) Write(p []byte) (int, error) {
	w.conn.SetWriteDeadline(time.Now().Add(StreamIdle))
	return w.conn.Write(p)
}

// Stream runs a stream action: meta gets the JSON result, and the bytes
// come from the returned reader, which ends with io.EOF only when byonasd
// sent everything. Close it when done; ctx ending also ends it.
func (c *Client) Stream(ctx context.Context, action string, args, meta any) (io.ReadCloser, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.Socket)
	if err != nil {
		return nil, fmt.Errorf("connecting to byonasd: %w", err)
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	fail := func(err error) (io.ReadCloser, error) {
		stop()
		conn.Close()
		return nil, err
	}
	req := Request{Action: action}
	if args != nil {
		raw, err := json.Marshal(args)
		if err != nil {
			return fail(fmt.Errorf("encoding arguments: %w", err))
		}
		req.Args = raw
	}
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return fail(fmt.Errorf("sending request: %w", err))
	}
	br := bufio.NewReaderSize(conn, 4+frameSize)
	line, err := br.ReadBytes('\n')
	if err != nil {
		return fail(fmt.Errorf("reading response: %w", err))
	}
	var resp Response
	if err := json.Unmarshal(line, &resp); err != nil {
		return fail(fmt.Errorf("reading response: %w", err))
	}
	if !resp.OK {
		if resp.Error == nil {
			return fail(&Error{Code: CodeInternal, Message: "byonasd answered without a result or an error"})
		}
		return fail(resp.Error)
	}
	if meta != nil {
		if err := json.Unmarshal(resp.Result, meta); err != nil {
			return fail(fmt.Errorf("reading response: %w", err))
		}
	}
	return &frameReader{r: br, conn: conn, stop: stop}, nil
}

// frameReader reads the frames of a stream.
type frameReader struct {
	r    *bufio.Reader
	conn net.Conn
	stop func() bool
	left int // bytes left in the current frame
	err  error
}

func (f *frameReader) Read(p []byte) (int, error) {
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
			f.err = f.end()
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

// end reads what follows the end frame: io.EOF when the stream is whole.
func (f *frameReader) end() error {
	line, err := f.r.ReadBytes('\n')
	if err != nil {
		return broke(err)
	}
	var e *Error
	if err := json.Unmarshal(line, &e); err != nil {
		return fmt.Errorf("reading the end of the stream: %w", err)
	}
	if e != nil {
		return e
	}
	return io.EOF
}

func broke(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

func (f *frameReader) Close() error {
	f.stop()
	return f.conn.Close()
}
