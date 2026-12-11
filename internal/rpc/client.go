package rpc

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
)

// Client calls byonasd over its unix socket.
type Client struct {
	Socket string
}

// Call runs action with args and decodes the result into result (which may be
// nil). An error from byonasd comes back as *Error.
func (c *Client) Call(ctx context.Context, action string, args, result any) error {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.Socket)
	if err != nil {
		return fmt.Errorf("connecting to byonasd: %w", err)
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		conn.SetDeadline(deadline)
	}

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

	var resp Response
	if err := json.NewDecoder(io.LimitReader(conn, 64<<20)).Decode(&resp); err != nil {
		return fmt.Errorf("reading response: %w", err)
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
