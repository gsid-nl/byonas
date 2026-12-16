package wireguard

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strconv"

	"github.com/gsid-nl/byonas/internal/agentproto"
	"github.com/gsid-nl/byonas/internal/rpc"
)

// A machine with byonas-agent needs no code or file for the VPN: byonas
// already talks to it. The person allows the machine on the VPN page, the
// agent sends the public key of a key it made itself, and gets the rest
// with its check-ins, also after a change in the server's settings.

// AllowArgs are the arguments of vpnserver.allow: whether the machine Agent
// may come in.
type AllowArgs struct {
	Agent string `json:"agent"`
	Allow bool   `json:"allow"`
}

// AgentArgs are the arguments of vpnserver.agent.
type AgentArgs struct {
	Agent     string `json:"agent"`
	PublicKey string `json:"public_key"`
}

// agentName is what a machine on the Backups page is called.
var agentName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

func (c *serverConf) findAgent(agent string) int {
	return slices.IndexFunc(c.Devices, func(d device) bool { return d.Agent == agent })
}

// Allow makes the device of a machine's agent, or takes it away. Both may
// be done already: that is fine.
func (s *Server) Allow(ctx context.Context, a AllowArgs) error {
	s.M.mu.Lock()
	defer s.M.mu.Unlock()
	if !agentName.MatchString(a.Agent) {
		return rpc.BadRequest("%q is not a machine", a.Agent)
	}
	if !a.Allow {
		c, err := s.load()
		if err != nil || c == nil {
			return err
		}
		i := c.findAgent(a.Agent)
		if i < 0 {
			return nil
		}
		c.Devices = slices.Delete(c.Devices, i, i+1)
		if err := s.apply(ctx, c); err != nil {
			return err
		}
		s.M.Log.Info("VPN device removed", "agent", a.Agent)
		return nil
	}
	c, err := s.ready()
	if err != nil || c.findAgent(a.Agent) >= 0 {
		return err
	}
	addr, err := c.freeAddress()
	if err != nil {
		return err
	}
	// The machine's name, unless a device has it: one set up by hand.
	name := a.Agent
	for n := 1; c.find(name) >= 0; n++ {
		name = fmt.Sprintf("%s (%d)", a.Agent, n+1)
	}
	c.Devices = append(c.Devices, device{Name: name, Address: addr, PresharedKey: newKey(), Added: s.M.now().Unix(), Agent: a.Agent})
	if err := s.save(c); err != nil {
		return err
	}
	s.M.Log.Info("VPN device", "name", name, "agent", a.Agent)
	return nil
}

// Agent keeps the key of a machine's agent, and returns how that machine
// connects: not Allowed when it may not.
func (s *Server) Agent(ctx context.Context, a AgentArgs) (agentproto.VPN, error) {
	s.M.mu.Lock()
	defer s.M.mu.Unlock()
	c, err := s.load()
	if err != nil || c == nil {
		return agentproto.VPN{}, err
	}
	i := c.findAgent(a.Agent)
	if i < 0 {
		return agentproto.VPN{}, nil
	}
	if _, err := decodeKey(a.PublicKey); err != nil {
		return agentproto.VPN{}, rpc.BadRequest("the public key %v", err)
	}
	d := &c.Devices[i]
	if d.PublicKey != a.PublicKey {
		if slices.ContainsFunc(c.Devices, func(o device) bool { return o.PublicKey == a.PublicKey }) {
			return agentproto.VPN{}, rpc.BadRequest("another device has this key")
		}
		d.PublicKey = a.PublicKey
		if err := s.apply(ctx, c); err != nil {
			return agentproto.VPN{}, err
		}
		s.M.Log.Info("VPN device has its key", "name", d.Name, "agent", a.Agent)
	}
	pub, err := publicKey(c.PrivateKey)
	if err != nil {
		return agentproto.VPN{}, err
	}
	st, err := s.read(ctx)
	if err != nil {
		return agentproto.VPN{}, err
	}
	local := localAddr(st)
	if local == "" {
		return agentproto.VPN{}, rpc.Unavailable("the NAS has no address at home now")
	}
	return agentproto.VPN{Allowed: true, Address: d.Address, DNS: c.DNS, Endpoint: net.JoinHostPort(c.Endpoint, strconv.Itoa(c.Port)),
		PublicKey: pub, PresharedKey: d.PresharedKey, AllowedIPs: c.routes(local), NAS: c.nas().String(), Home: local}, nil
}

// HandleAllow is vpnserver.allow.
func (s *Server) HandleAllow(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[AllowArgs](raw)
	if err != nil {
		return nil, err
	}
	return done, s.Allow(ctx, a)
}

// HandleAgent is vpnserver.agent.
func (s *Server) HandleAgent(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[AgentArgs](raw)
	if err != nil {
		return nil, err
	}
	return s.Agent(ctx, a)
}
