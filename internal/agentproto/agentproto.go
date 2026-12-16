// Package agentproto is what byonas-agent and byonas-web say to each other.
// The agent runs on a machine that backs up to the NAS: it pairs once with a
// one-time code, then checks in every minute over HTTPS with its token. It
// gets its settings back and says how its backups go; the backups themselves
// go from restic on the machine to the REST server on the NAS.
package agentproto

import (
	"strconv"
	"strings"
	"time"
)

// Paths on byonas-web.
const (
	PairPath    = "/api/agent/pair"
	CheckinPath = "/api/agent/checkin"
	// Folder sync: list, hash, mkdir and delete take JSON; SyncFilePath
	// is GET for a download and PUT for an upload, the arguments in the
	// query and the entries in the headers below.
	SyncListPath   = "/api/agent/sync/list"
	SyncHashPath   = "/api/agent/sync/hash"
	SyncMkdirPath  = "/api/agent/sync/mkdir"
	SyncDeletePath = "/api/agent/sync/delete"
	SyncFilePath   = "/api/agent/sync/file"
	// EntryHeader carries the NAS's entry of a downloaded file (JSON);
	// ExpectHeader what the agent expects on the NAS before an upload
	// replaces it (JSON, absent for nothing).
	EntryHeader  = "X-Byonas-Entry"
	ExpectHeader = "X-Byonas-Expect"
)

// CheckinEvery is how often an agent checks in; ProgressEvery while a
// backup runs, so the page can follow it.
const (
	CheckinEvery  = time.Minute
	ProgressEvery = 10 * time.Second
)

// PairRequest is the first thing an agent sends: the code shown in byonas.
type PairRequest struct {
	Code     string `json:"code"`
	Hostname string `json:"hostname"`
	OS       string `json:"os"`
	Version  string `json:"version"`
}

// PairResponse is everything the agent keeps: its name and token for
// byonas-web, and the way to its repository.
type PairResponse struct {
	Name       string     `json:"name"`
	Token      string     `json:"token"`
	Repository Repository `json:"repository"`
	Settings   Settings   `json:"settings"`
}

// Repository is the machine's repository on the NAS's REST server.
type Repository struct {
	Host         string `json:"host"`
	Port         int    `json:"port"`
	Path         string `json:"path"`
	User         string `json:"user"`
	Password     string `json:"password"`
	RepoPassword string `json:"repo_password"`
	// Certificate is the server's self-signed certificate (PEM), for
	// restic's --cacert; "" when the server's certificate is trusted.
	Certificate string `json:"certificate,omitempty"`
}

// URL is the repository for restic, login included.
func (r Repository) URL() string {
	return "rest:https://" + r.User + ":" + r.Password + "@" + r.Host + ":" + strconv.Itoa(r.Port) + r.Path
}

// Settings say what a machine backs up and when. byonas keeps them; the
// agent gets them at every check-in.
type Settings struct {
	Paths    []string `json:"paths"`
	Excludes []string `json:"excludes"`
	// EveryHours: a backup is due this long after the last good one.
	EveryHours int `json:"every_hours"`
	// LimitUploadKiB caps the upload in KiB/s; 0 is no cap.
	LimitUploadKiB int `json:"limit_upload_kib"`
	// OverVPN: backups start by themselves over the VPN too; otherwise
	// they wait until the machine is home.
	OverVPN bool `json:"over_vpn,omitempty"`
}

// DefaultSettings are what a new machine backs up: the users' folders,
// without what is rebuilt or downloaded again anyway. restic also skips
// folders with a CACHEDIR.TAG (as cargo's target) or a .nobackup file.
func DefaultSettings(os string) Settings {
	s := Settings{EveryHours: 24, Excludes: []string{"node_modules", "__pycache__", ".venv", ".cache"}}
	switch os {
	case "windows":
		s.Paths = []string{`C:\Users`}
		s.Excludes = append(s.Excludes, `AppData\Local\Temp`, `AppData\Local\Microsoft\Windows\INetCache`)
	case "darwin":
		s.Paths = []string{"/Users"}
		s.Excludes = append(s.Excludes, "Library/Caches", ".Trash")
	default:
		s.Paths = []string{"/home"}
		s.Excludes = append(s.Excludes, ".local/share/Trash")
	}
	return s
}

// CheckinRequest is what the agent says every minute.
type CheckinRequest struct {
	Hostname string `json:"hostname"`
	OS       string `json:"os"`
	Version  string `json:"version"`
	// Arch is the processor (GOARCH), for the agent's own update.
	Arch string `json:"arch,omitempty"`
	// Running is the start of the backup that runs now, nil when none.
	Running *time.Time `json:"running,omitempty"`
	// Progress is how far the running backup is, nil when none runs.
	Progress *Progress `json:"progress,omitempty"`
	// Last is the last backup that ended, nil before the first.
	Last *Run `json:"last,omitempty"`
	// Features are what this agent can do beyond the first version:
	// the Feature constants below.
	Features []string `json:"features,omitempty"`
	// WaitSeconds: byonas may hold its answer this long, until it has
	// something for the agent. The agent then checks in again at once,
	// so byonas reaches it within a second. At most MaxWait.
	WaitSeconds int `json:"wait_seconds,omitempty"`
	// Folders answers CheckinResponse.List.
	Folders []Folder `json:"folders,omitempty"`
	// Restore is the restore that runs, else the last one since the
	// agent started; nil before the first.
	Restore *RestoreRun `json:"restore,omitempty"`
	// Syncs is how each synced folder goes.
	Syncs []SyncState `json:"syncs,omitempty"`
	// VPN is the agent's side of the VPN; nil when this machine cannot
	// (see FeatureVPN).
	VPN *VPNState `json:"vpn,omitempty"`
}

// What an agent can do, in CheckinRequest.Features.
const (
	FeatureWait   = "wait"
	FeatureBrowse = "browse"
	FeatureStop   = "stop"
	// FeatureRestore: the agent puts back files from a backup
	// (CheckinResponse.Restore).
	FeatureRestore = "restore"
	// FeatureSync: the agent keeps folders in sync with the NAS.
	FeatureSync = "sync"
	// FeatureUpdate: the agent replaces itself with the agent byonas
	// serves, when that one is newer (CheckinResponse.Update).
	FeatureUpdate = "update"
	// FeatureVPN: the agent connects the machine to home when it is
	// away, once byonas allows it (CheckinResponse.VPN).
	FeatureVPN = "vpn"
)

// MaxWait is the longest byonas holds a check-in.
const MaxWait = 25 * time.Second

// MaxDirs is the most subfolders an agent sends for one folder.
const MaxDirs = 2000

// Folder is the list of a folder's subfolders, for picking what to back
// up. Path "" is the top: / on Linux and macOS, the drives on Windows.
type Folder struct {
	Path  string `json:"path"`
	Dirs  []Dir  `json:"dirs"`
	Error string `json:"error,omitempty"`
	// More: there are more than MaxDirs subfolders; the first are sent.
	More bool `json:"more,omitempty"`
}

// Dir is one subfolder: its name and full path.
type Dir struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// Progress is restic's last status line of a running backup. Until restic
// has scanned everything, the totals still grow.
type Progress struct {
	Percent          float64  `json:"percent"`
	FilesDone        int      `json:"files_done"`
	TotalFiles       int      `json:"total_files"`
	BytesDone        int64    `json:"bytes_done"`
	TotalBytes       int64    `json:"total_bytes"`
	SecondsElapsed   int      `json:"seconds_elapsed"`
	SecondsRemaining int      `json:"seconds_remaining,omitempty"`
	ErrorCount       int      `json:"error_count,omitempty"`
	CurrentFiles     []string `json:"current_files,omitempty"`
}

// Run is one backup on the machine.
type Run struct {
	Start        time.Time `json:"start"`
	End          time.Time `json:"end"`
	OK           bool      `json:"ok"`
	Error        string    `json:"error,omitempty"`
	Snapshot     string    `json:"snapshot,omitempty"`
	FilesNew     int       `json:"files_new"`
	FilesChanged int       `json:"files_changed"`
	DataAdded    int64     `json:"data_added"`
	// Stopped: byonas stopped it before it was done.
	Stopped bool `json:"stopped,omitempty"`
}

// CheckinResponse is byonas's answer: the settings, and whether to back up
// now instead of waiting until one is due.
type CheckinResponse struct {
	// Update: byonas has a newer agent for this machine.
	Update   *Update  `json:"update,omitempty"`
	Settings Settings `json:"settings"`
	RunNow   bool     `json:"run_now"`
	// Stop the backup that runs.
	Stop bool `json:"stop,omitempty"`
	// List: the folders whose subfolders byonas wants, for the next
	// check-in's Folders.
	List []string `json:"list,omitempty"`
	// Wait: byonas holds check-ins (WaitSeconds), so the agent can check
	// in again at once. An older byonas does not, and the agent waits
	// CheckinEvery between check-ins.
	Wait bool `json:"wait,omitempty"`
	// Restore: put files back from a backup. byonas hands it out until
	// the agent reports a RestoreRun with its ID.
	Restore *Restore `json:"restore,omitempty"`
	// Syncs are the folders this machine keeps in sync with the NAS: nil
	// when byonas does not say (an older byonas, or byonasd not
	// answering), empty for none.
	Syncs []Sync `json:"syncs"`
	// TLS is how the agent knows byonas and the backup server now: nil
	// when byonas does not say.
	TLS *TLS `json:"tls,omitempty"`
	// VPN is how this machine gets home from outside, not Allowed when it
	// may not; nil when byonas does not say, and the agent keeps what it
	// has.
	VPN *VPN `json:"vpn,omitempty"`
}

// VPN is how a machine connects to the NAS's WireGuard server. The private
// key is the agent's own: byonas has only VPNState.PublicKey.
type VPN struct {
	Allowed      bool     `json:"allowed"`
	Address      string   `json:"address,omitempty"` // of the machine, in the VPN
	DNS          []string `json:"dns,omitempty"`
	Endpoint     string   `json:"endpoint,omitempty"`
	PublicKey    string   `json:"public_key,omitempty"` // of the server
	PresharedKey string   `json:"preshared_key,omitempty"`
	AllowedIPs   []string `json:"allowed_ips,omitempty"`
	// NAS is the NAS's address in the VPN, Home its address at home: the
	// agent is home when the NAS answers there.
	NAS  string `json:"nas,omitempty"`
	Home string `json:"home,omitempty"`
}

// VPNState is how the VPN goes on the machine.
type VPNState struct {
	PublicKey string `json:"public_key"`
	// Off: the person at the machine switched it off.
	Off bool `json:"off,omitempty"`
	// On is since when the machine is connected, nil when it is not.
	On *time.Time `json:"on,omitempty"`
	// Home: the NAS answers without the VPN.
	Home bool `json:"home,omitempty"`
	// Error is why the VPN does not work on this machine.
	Error string `json:"error,omitempty"`
}

// TLS goes with every check-in, so a renewed self-signed certificate, or
// one from Let's Encrypt, reaches the agent while it still trusts byonas.
type TLS struct {
	// Fingerprint is the SHA-256 of the certificate byonas-web serves at
	// the address the agent uses, KeyPin that of its public key (the
	// DER SubjectPublicKeyInfo); both "" when the system trusts it.
	Fingerprint string `json:"fingerprint,omitempty"`
	KeyPin      string `json:"key_pin,omitempty"`
	// Repo is the backup server's certificate; nil when byonas cannot
	// tell, and the agent keeps what it has.
	Repo *RepoTLS `json:"repo,omitempty"`
}

// RepoTLS is the certificate restic checks the backup server by: the
// self-signed one in Certificate, or "" when it has one from Let's Encrypt
// for Host.
type RepoTLS struct {
	Certificate string `json:"certificate,omitempty"`
	Host        string `json:"host,omitempty"`
}

// Sync is a folder on the machine kept the same as a folder on the NAS.
type Sync struct {
	ID     string `json:"id"`
	Local  string `json:"local"`
	Paused bool   `json:"paused,omitempty"`
	// Allow is when the person said yes to a large delete. A round that
	// stopped for one goes on once Allow is newer than its stop.
	Allow *time.Time `json:"allow,omitempty"`
	// Watched: byonas sees changes on the NAS as they happen, and
	// Changed goes up with each; otherwise the agent looks every minute.
	Watched bool   `json:"watched,omitempty"`
	Changed uint64 `json:"changed,omitempty"`
}

// SyncState is how a synced folder goes on the machine.
type SyncState struct {
	ID string `json:"id"`
	// Running is the start of the round that runs now.
	Running *time.Time `json:"running,omitempty"`
	// Last is the end of the last round, nil before the first.
	Last *time.Time `json:"last,omitempty"`
	// Error is why the last round failed as a whole.
	Error string `json:"error,omitempty"`
	// Deletes: the last round did not delete this many files and
	// folders, and waits for the person to allow it.
	Deletes int `json:"deletes,omitempty"`
	// Stopped is when the round stopped for Deletes.
	Stopped *time.Time `json:"stopped,omitempty"`
	// What the rounds did since the agent started.
	Uploaded     int `json:"uploaded,omitempty"`
	Downloaded   int `json:"downloaded,omitempty"`
	DeletedHere  int `json:"deleted_here,omitempty"`
	DeletedThere int `json:"deleted_there,omitempty"`
	Conflicts    int `json:"conflicts,omitempty"`
	// Changed is when a round last copied or deleted something.
	Changed *time.Time `json:"changed,omitempty"`
	// Watching: the agent sees changes on the machine as they happen.
	Watching bool `json:"watching,omitempty"`
	// Skipped and Problems are the last round's: files it left for the
	// next round, and what went wrong with single files.
	Skipped  int      `json:"skipped,omitempty"`
	Problems []string `json:"problems,omitempty"`
}

// Restore asks the agent to put a file or folder of a backup back, in a
// new folder: Target must not exist yet, and gets the last element of
// Path in it. Nothing that is on the machine now is overwritten.
type Restore struct {
	ID       string `json:"id"`
	Snapshot string `json:"snapshot"`
	// Path is the file or folder in the snapshot, / for all of it.
	Path   string `json:"path"`
	Target string `json:"target"`
}

// RestoreRun is how a restore goes, or went.
type RestoreRun struct {
	Restore
	Start time.Time `json:"start"`
	// End is nil while the restore runs.
	End   *time.Time `json:"end,omitempty"`
	OK    bool       `json:"ok"`
	Error string     `json:"error,omitempty"`
	// Progress while it runs: restic's last status line.
	Progress *Progress `json:"progress,omitempty"`
	// Files and Bytes are what restic restored, once it is done.
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
}

// Update is a newer agent for the machine, at AgentPath+File on byonas.
type Update struct {
	Version string `json:"version"`
	File    string `json:"file"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
}

// AgentPath is where byonas-web serves the agent builds.
const AgentPath = "/agent/"

// Newer says whether version a comes after version b. Versions are those
// of the byonas package: 0.1.0, 0.1.0+git20261214174415.9396437 (a build
// after the 0.1.0 tag) or 0.0.0~git20261214174415.9396437 (before any
// tag). A version that does not read like that (a "dev" build) is never
// newer, nor older.
func Newer(a, b string) bool {
	va, oka := parseVersion(a)
	vb, okb := parseVersion(b)
	if !oka || !okb {
		return false
	}
	for i := range va {
		if va[i] != vb[i] {
			return va[i] > vb[i]
		}
	}
	return false
}

// parseVersion makes a version comparable: major, minor, patch, then -1
// before the tag (~), 0 on it, 1 after it (+), then the build time.
func parseVersion(v string) ([5]int64, bool) {
	var out [5]int64
	core, build, sep := v, "", byte(0)
	if i := strings.IndexAny(v, "~+"); i >= 0 {
		core, build, sep = v[:i], v[i+1:], v[i]
	}
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.ParseInt(p, 10, 64)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	if sep == 0 {
		return out, true
	}
	ts, _, _ := strings.Cut(strings.TrimPrefix(build, "git"), ".")
	n, err := strconv.ParseInt(ts, 10, 64)
	if !strings.HasPrefix(build, "git") || err != nil {
		return out, false
	}
	out[3], out[4] = 1, n
	if sep == '~' {
		out[3] = -1
	}
	return out, true
}
