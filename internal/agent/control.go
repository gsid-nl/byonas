package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"time"
)

// What the person at the machine asks of the service, from the tray icon or
// byonas-agent vpn: one line of JSON, and one back, over a socket (a named
// pipe on Windows) that every user of the machine may use. So it takes only
// what everyone at the machine may decide: whether the VPN home is on when
// the machine is away.

// Control is such a request: VPN is "auto" or "off".
type Control struct {
	VPN string `json:"vpn"`
}

type controlAnswer struct {
	Error string `json:"error,omitempty"`
}

const controlTime = 5 * time.Second

// controlLoop answers until ctx ends.
func (a *Agent) controlLoop(ctx context.Context) {
	if a.Dirs.Status == "" {
		return
	}
	ln, err := a.listenControl()
	if err != nil {
		a.Log.Warn("the tray icon cannot reach the service", "err", err)
		return
	}
	context.AfterFunc(ctx, func() { ln.Close() })
	busy := make(chan struct{}, 8)
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() == nil {
				a.Log.Warn("the tray icon cannot reach the service any more", "err", err)
			}
			return
		}
		busy <- struct{}{}
		go func() {
			defer func() { <-busy }()
			a.control(conn)
		}()
	}
}

func (a *Agent) listenControl() (net.Listener, error) {
	if err := os.MkdirAll(a.Dirs.Status, 0o755); err != nil {
		return nil, err
	}
	if err := openDir(a.Dirs.Status); err != nil {
		return nil, err
	}
	return listenControl(a.Dirs)
}

func (a *Agent) control(conn net.Conn) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(controlTime))
	var c Control
	err := json.NewDecoder(io.LimitReader(conn, 4096)).Decode(&c)
	switch {
	case err != nil:
		return
	case c.VPN == "auto" || c.VPN == "off":
		err = a.SwitchVPN(c.VPN == "off")
	default:
		err = errors.New("the service does not know this request")
	}
	a.tellStatus()
	json.NewEncoder(conn).Encode(controlAnswer{Error: text(err)})
}

// Ask sends c to the service.
func Ask(ctx context.Context, d Dirs, c Control) error {
	ctx, cancel := context.WithTimeout(ctx, controlTime)
	defer cancel()
	conn, err := dialControl(ctx, d)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrNoStatus
		}
		return err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(controlTime))
	if err := json.NewEncoder(conn).Encode(c); err != nil {
		return err
	}
	var ans controlAnswer
	if err := json.NewDecoder(io.LimitReader(conn, 4096)).Decode(&ans); err != nil {
		return err
	}
	if ans.Error != "" {
		return errors.New(ans.Error)
	}
	return nil
}
