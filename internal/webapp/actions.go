package webapp

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/gsid-nl/byonas/internal/alerts"
	"github.com/gsid-nl/byonas/internal/backup"
	"github.com/gsid-nl/byonas/internal/certs"
	"github.com/gsid-nl/byonas/internal/cloudsync"
	"github.com/gsid-nl/byonas/internal/disks"
	"github.com/gsid-nl/byonas/internal/foldersync"
	"github.com/gsid-nl/byonas/internal/gpu"
	"github.com/gsid-nl/byonas/internal/hardware"
	"github.com/gsid-nl/byonas/internal/netconf"
	"github.com/gsid-nl/byonas/internal/network"
	"github.com/gsid-nl/byonas/internal/openvpn"
	"github.com/gsid-nl/byonas/internal/periodic"
	"github.com/gsid-nl/byonas/internal/power"
	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/services"
	"github.com/gsid-nl/byonas/internal/shares"
	"github.com/gsid-nl/byonas/internal/smb"
	"github.com/gsid-nl/byonas/internal/stacks"
	"github.com/gsid-nl/byonas/internal/updates"
	"github.com/gsid-nl/byonas/internal/wireguard"
	"github.com/gsid-nl/byonas/internal/zfs"
)

// call runs a byonasd action for a request and writes its result, or its
// error with a status that fits: byonasd's own message reaches the user.
func (a *app) call(w http.ResponseWriter, r *http.Request, action string, args, result any) bool {
	return a.answer(w, action, a.daemon.Call(r.Context(), action, args, result))
}

// answer writes the error of a byonasd action, if any, and reports whether
// there was none.
func (a *app) answer(w http.ResponseWriter, action string, err error) bool {
	if err == nil {
		return true
	}
	var e *rpc.Error
	if !errors.As(err, &e) {
		a.log.Warn("byonasd unreachable", "action", action, "err", err)
		writeJSON(w, http.StatusServiceUnavailable, apiError{Error: "byonasd is not answering. Is the byonasd service running?"})
		return false
	}
	if e.Code == foldersync.CodeChanged {
		writeJSON(w, http.StatusConflict, apiError{Error: e.Message, Code: e.Code})
		return false
	}
	status := http.StatusInternalServerError
	switch e.Code {
	case rpc.CodeBadRequest:
		status = http.StatusBadRequest
	case rpc.CodeFailed:
		status = http.StatusConflict
	case rpc.CodeUnavailable:
		status = http.StatusServiceUnavailable
	}
	writeJSON(w, status, apiError{Error: e.Message})
	return false
}

// readBody decodes a small JSON request body strictly; an empty body is {}.
func readBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if !sameOrigin(r) || !isJSON(r) {
		writeJSON(w, http.StatusForbidden, apiError{Error: "Cross-site or non-JSON request refused."})
		return false
	}
	// As large as byonasd takes: a compose file can be a few hundred KiB.
	dec := json.NewDecoder(io.LimitReader(r.Body, rpc.MaxRequestBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, apiError{Error: "Invalid request: " + err.Error()})
		return false
	}
	return true
}

func (a *app) pools(w http.ResponseWriter, r *http.Request) {
	var pools []zfs.Pool
	if a.call(w, r, "pools.list", nil, &pools) {
		writeJSON(w, http.StatusOK, pools)
	}
}

// poolSchedules says how often each pool is scrubbed and trimmed.
func (a *app) poolSchedules(w http.ResponseWriter, r *http.Request) {
	var list []periodic.Pool
	if a.call(w, r, "pools.schedules", nil, &list) {
		writeJSON(w, http.StatusOK, list)
	}
}

// cloudsync is the Cloud sync page, with how full each account is.
func (a *app) cloudsync(w http.ResponseWriter, r *http.Request) {
	var st cloudsync.Status
	if a.call(w, r, "cloudsync.status", map[string]bool{"usage": true}, &st) {
		writeJSON(w, http.StatusOK, st)
	}
}

func (a *app) services(w http.ResponseWriter, r *http.Request) {
	var list []services.Service
	if a.call(w, r, "services.list", nil, &list) {
		writeJSON(w, http.StatusOK, list)
	}
}

func (a *app) serviceLogs(w http.ResponseWriter, r *http.Request) {
	lines, err := strconv.Atoi(r.URL.Query().Get("lines"))
	if err != nil {
		lines = 100
	}
	var out services.Logs
	if a.call(w, r, "services.logs", services.LogsArgs{Unit: r.PathValue("unit"), Lines: lines}, &out) {
		writeJSON(w, http.StatusOK, out)
	}
}

func (a *app) updates(w http.ResponseWriter, r *http.Request) {
	var st updates.Status
	if a.call(w, r, "updates.status", nil, &st) {
		writeJSON(w, http.StatusOK, st)
	}
}

// byonas answers with byonas's own version and the newest release.
func (a *app) byonas(w http.ResponseWriter, r *http.Request) {
	var st updates.SelfStatus
	if a.call(w, r, "byonas.status", nil, &st) {
		writeJSON(w, http.StatusOK, st)
	}
}

func (a *app) gpu(w http.ResponseWriter, r *http.Request) {
	var st gpu.Status
	if a.call(w, r, "gpu.status", nil, &st) {
		writeJSON(w, http.StatusOK, st)
	}
}

func (a *app) power(w http.ResponseWriter, r *http.Request) {
	var st power.Status
	if a.call(w, r, "power.status", nil, &st) {
		writeJSON(w, http.StatusOK, st)
	}
}

func (a *app) network(w http.ResponseWriter, r *http.Request) {
	var st network.Status
	if a.call(w, r, "network.status", nil, &st) {
		writeJSON(w, http.StatusOK, st)
	}
}

func (a *app) alerts(w http.ResponseWriter, r *http.Request) {
	var st alerts.Status
	if a.call(w, r, "alerts.status", nil, &st) {
		writeJSON(w, http.StatusOK, st)
	}
}

// backupAdd makes a machine and answers with its passwords, which byonas
// does not show again.
func (a *app) backupAdd(w http.ResponseWriter, r *http.Request) {
	var args backup.NameArgs
	if !readBody(w, r, &args) {
		return
	}
	var out backup.Added
	if a.call(w, r, "backup.add", args, &out) {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, out)
	}
}

func (a *app) shares(w http.ResponseWriter, r *http.Request) {
	var st shares.Status
	if a.call(w, r, "shares.list", nil, &st) {
		writeJSON(w, http.StatusOK, st)
	}
}

// hardwareHistory is the last hour (range=hour) or day (range=day) of the
// processor, memory, graphics chips and disks.
func (a *app) hardwareHistory(w http.ResponseWriter, r *http.Request) {
	span := r.URL.Query().Get("range")
	if span != "day" {
		span = "hour"
	}
	var h hardware.History
	if a.call(w, r, "hardware.history", hardware.HistoryArgs{Range: span}, &h) {
		writeJSON(w, http.StatusOK, h)
	}
}

// disksActivity is what each disk did over the last few seconds.
func (a *app) disksActivity(w http.ResponseWriter, r *http.Request) {
	var act hardware.Activity
	if a.call(w, r, "hardware.disks", nil, &act) {
		writeJSON(w, http.StatusOK, act)
	}
}

func (a *app) netconf(w http.ResponseWriter, r *http.Request) {
	var st netconf.Status
	if a.call(w, r, "netconf.list", nil, &st) {
		writeJSON(w, http.StatusOK, st)
	}
}

// netconfSet changes an interface and answers with the confirmation token.
func (a *app) netconfSet(w http.ResponseWriter, r *http.Request) {
	var args netconf.SetArgs
	if !readBody(w, r, &args) {
		return
	}
	args.Interface = r.PathValue("iface")
	var res netconf.SetResult
	if a.call(w, r, "netconf.set", args, &res) {
		writeJSON(w, http.StatusOK, res)
	}
}

// netconfBond makes or changes a bond and answers with the confirmation
// token.
func (a *app) netconfBond(w http.ResponseWriter, r *http.Request) {
	var args netconf.BondArgs
	if !readBody(w, r, &args) {
		return
	}
	args.Name = r.PathValue("name")
	var res netconf.SetResult
	if a.call(w, r, "netconf.bond", args, &res) {
		writeJSON(w, http.StatusOK, res)
	}
}

// netconfUnbond takes a bond apart and answers with the confirmation
// token.
func (a *app) netconfUnbond(w http.ResponseWriter, r *http.Request) {
	if !readBody(w, r, &struct{}{}) {
		return
	}
	var res netconf.SetResult
	if a.call(w, r, "netconf.unbond", netconf.NameArgs{Name: r.PathValue("name")}, &res) {
		writeJSON(w, http.StatusOK, res)
	}
}

func (a *app) netconfRelease(w http.ResponseWriter, r *http.Request) {
	if !readBody(w, r, &struct{}{}) {
		return
	}
	var res netconf.SetResult
	if a.call(w, r, "netconf.release", netconf.NameArgs{Name: r.PathValue("iface")}, &res) {
		writeJSON(w, http.StatusOK, res)
	}
}

func (a *app) certs(w http.ResponseWriter, r *http.Request) {
	var st certs.Status
	if a.call(w, r, "certs.status", nil, &st) {
		writeJSON(w, http.StatusOK, st)
	}
}

func (a *app) openvpn(w http.ResponseWriter, r *http.Request) {
	var st openvpn.Status
	if a.call(w, r, "openvpn.list", nil, &st) {
		writeJSON(w, http.StatusOK, st)
	}
}

func (a *app) openvpnLogs(w http.ResponseWriter, r *http.Request) {
	var out openvpn.Logs
	if a.call(w, r, "openvpn.logs", openvpn.NameArgs{Name: r.PathValue("name")}, &out) {
		writeJSON(w, http.StatusOK, out)
	}
}

func (a *app) wireguard(w http.ResponseWriter, r *http.Request) {
	var st wireguard.Status
	if a.call(w, r, "wireguard.list", nil, &st) {
		writeJSON(w, http.StatusOK, st)
	}
}

// vpnDevice answers with the device's file: its private key is in it, and
// is not shown again.
func (a *app) vpnDevice(w http.ResponseWriter, r *http.Request) {
	var args wireguard.DeviceArgs
	if !readBody(w, r, &args) {
		return
	}
	var out wireguard.DeviceFile
	if a.call(w, r, "vpnserver.device", args, &out) {
		writeJSON(w, http.StatusOK, out)
	}
}

func (a *app) smb(w http.ResponseWriter, r *http.Request) {
	var st smb.Status
	if a.call(w, r, "smb.list", nil, &st) {
		writeJSON(w, http.StatusOK, st)
	}
}

func (a *app) disks(w http.ResponseWriter, r *http.Request) {
	var list []disks.Disk
	if a.call(w, r, "disks.list", nil, &list) {
		writeJSON(w, http.StatusOK, list)
	}
}

// disksSeen is what byonas remembers of the disks of pools, by guid: which
// disk a guid was, also once it is taken out.
func (a *app) disksSeen(w http.ResponseWriter, r *http.Request) {
	var seen map[string]disks.Known
	if a.call(w, r, "disks.seen", nil, &seen) {
		writeJSON(w, http.StatusOK, seen)
	}
}

func (a *app) stacks(w http.ResponseWriter, r *http.Request) {
	var list []stacks.Stack
	if a.call(w, r, "stacks.list", nil, &list) {
		writeJSON(w, http.StatusOK, list)
	}
}

func (a *app) stackLogs(w http.ResponseWriter, r *http.Request) {
	lines, err := strconv.Atoi(r.URL.Query().Get("lines"))
	if err != nil {
		lines = 300
	}
	var out stacks.Logs
	if a.call(w, r, "stacks.logs", stacks.LogsArgs{Stack: r.PathValue("stack"), Lines: lines}, &out) {
		writeJSON(w, http.StatusOK, out)
	}
}

func (a *app) stackCompose(w http.ResponseWriter, r *http.Request) {
	var out stacks.ComposeFile
	if a.call(w, r, "stacks.compose", stacks.StackArgs{Stack: r.PathValue("stack")}, &out) {
		writeJSON(w, http.StatusOK, out)
	}
}

func (a *app) packageJob(w http.ResponseWriter, r *http.Request) {
	var out updates.Job
	if a.call(w, r, "packages.job", nil, &out) {
		writeJSON(w, http.StatusOK, out)
	}
}

func (a *app) imageVersions(w http.ResponseWriter, r *http.Request) {
	var out stacks.Versions
	if a.call(w, r, "stacks.versions", stacks.VersionsArgs{Image: r.URL.Query().Get("image")}, &out) {
		writeJSON(w, http.StatusOK, out)
	}
}

func (a *app) imageInfo(w http.ResponseWriter, r *http.Request) {
	var out stacks.ImageInfo
	if a.call(w, r, "stacks.image", stacks.ImageArgs{Image: r.URL.Query().Get("image")}, &out) {
		writeJSON(w, http.StatusOK, out)
	}
}

func (a *app) imageSearch(w http.ResponseWriter, r *http.Request) {
	var out stacks.Search
	if a.call(w, r, "stacks.search", stacks.SearchArgs{Query: r.URL.Query().Get("q")}, &out) {
		writeJSON(w, http.StatusOK, out)
	}
}

func (a *app) datasets(w http.ResponseWriter, r *http.Request) {
	var list []zfs.Dataset
	if a.call(w, r, "datasets.list", nil, &list) {
		writeJSON(w, http.StatusOK, list)
	}
}

func (a *app) snapshots(w http.ResponseWriter, r *http.Request) {
	var list []zfs.Snapshot
	if a.call(w, r, "snapshots.list", nil, &list) {
		writeJSON(w, http.StatusOK, list)
	}
}

// act reads the request body into args and runs action with it, answering
// 204 when it worked.
func act[T any](a *app, action string, fill func(*T, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var args T
		if !readBody(w, r, &args) {
			return
		}
		if fill != nil {
			fill(&args, r)
		}
		if a.call(w, r, action, args, nil) {
			w.WriteHeader(http.StatusNoContent)
		}
	}
}
