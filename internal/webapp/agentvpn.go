package webapp

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/gsid-nl/byonas/internal/agentproto"
	"github.com/gsid-nl/byonas/internal/dyndns"
	"github.com/gsid-nl/byonas/internal/wireguard"
)

// The VPN of a machine with the agent: the page allows it, byonasd keeps
// its device, and the agent gets how to connect with its check-ins.

// agentVPN is how the machine gets home from outside, for its check-in:
// nil when its agent cannot, or byonasd does not say.
func (a *app) agentVPN(ctx context.Context, name string, req agentproto.CheckinRequest) *agentproto.VPN {
	if req.VPN == nil || !slices.Contains(req.Features, agentproto.FeatureVPN) {
		return nil
	}
	var v agentproto.VPN
	if err := a.daemon.Call(ctx, "vpnserver.agent", wireguard.AgentArgs{Agent: name, PublicKey: req.VPN.PublicKey}, &v); err != nil {
		a.log.Warn("the VPN of a machine", "machine", name, "err", err)
		return nil
	}
	return &v
}

// tellAgents wakes every agent after a change on the VPN page, so it gets
// its new way in, or loses it, within a second.
func (a *app) tellAgents(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		next(w, r)
		for name := range a.agents.info() {
			a.agents.poke(name)
		}
	}
}

// vpnPage is the VPN page: the server and its devices from byonasd, with
// the machines that have the agent, and the name that follows the house's
// address (dynamic DNS).
type vpnPage struct {
	wireguard.ServerStatus
	Agents map[string]vpnAgent `json:"agents"`
	Name   dyndns.Status       `json:"name"`
}

type vpnAgent struct {
	OS   string     `json:"os"`
	Seen *time.Time `json:"seen,omitempty"`
	// Able: this agent can connect its machine. Outdated: it cannot, and
	// byonas has a newer one, which it fetches by itself.
	Able     bool                 `json:"able"`
	Outdated bool                 `json:"outdated,omitempty"`
	State    *agentproto.VPNState `json:"state,omitempty"`
}

// vpnName makes a name follow the house's address, or stops that.
func (a *app) vpnName(w http.ResponseWriter, r *http.Request) {
	var args dyndns.SetArgs
	if !readBody(w, r, &args) {
		return
	}
	var out dyndns.SetResult
	if a.call(w, r, "dyndns.set", args, &out) {
		writeJSON(w, http.StatusOK, out)
	}
}

func (a *app) vpnServer(w http.ResponseWriter, r *http.Request) {
	out := vpnPage{Agents: map[string]vpnAgent{}}
	if !a.call(w, r, "vpnserver.status", nil, &out.ServerStatus) {
		return
	}
	if err := a.daemon.Call(r.Context(), "dyndns.status", nil, &out.Name); err != nil {
		a.log.Warn("dynamic DNS", "err", err)
	}
	for name, i := range a.agents.info() {
		able := i.VPN != nil && slices.Contains(i.Features, agentproto.FeatureVPN)
		out.Agents[name] = vpnAgent{OS: i.OS, Seen: i.Seen, Able: able, State: i.VPN,
			Outdated: !able && agentproto.Newer(a.agentVersion, i.Version)}
	}
	writeJSON(w, http.StatusOK, out)
}
