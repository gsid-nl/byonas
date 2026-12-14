package nextcloud

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"go.yaml.in/yaml/v3"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// NAS folders show in Nextcloud as External storage of the type Local: the
// folder is mounted into the nextcloud and cron containers at
// /nas/<name>, and the containers join the folder's group (group_add), so
// Nextcloud may write wherever that group may. byonas changes no
// permissions: a folder the group cannot write is read-only in Nextcloud.
// The compose file says which folders are mounted; Nextcloud's own list
// says how each shows.

// nasDir is where the folders are in the containers.
const nasDir = "/nas/"

// Folder is a NAS folder as Nextcloud shows it.
type Folder struct {
	Path   string `json:"path"`   // on the NAS
	Target string `json:"target"` // in the containers
	// Name is the folder's name in Nextcloud; ID its mount there, 0 when
	// Nextcloud does not know it (yet).
	Name string `json:"name,omitempty"`
	ID   int    `json:"id,omitempty"`
	// Everyone: every Nextcloud user sees it; else only the groups.
	Everyone bool     `json:"everyone"`
	Groups   []string `json:"groups,omitempty"`
	// Group is the folder's group on the NAS. Access is what Nextcloud
	// may do there: write, read or none.
	Group  string `json:"group"`
	Access string `json:"access"`
}

// FolderArgs are the arguments of nextcloud.folder.add and .remove.
type FolderArgs struct {
	Path     string `json:"path"`
	Name     string `json:"name,omitempty"`
	Everyone bool   `json:"everyone,omitempty"`
}

var folderName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 _.-]{0,63}$`)

// systemDirs never go into Nextcloud.
var systemDirs = []string{"/etc", "/root", "/boot", "/usr", "/bin", "/sbin", "/lib", "/lib64", "/proc", "/sys", "/dev", "/run", "/var", "/opt"}

// occ runs Nextcloud's occ in its container.
func (m *Manager) occ(ctx context.Context, args ...string) (string, error) {
	return m.Stacks.Exec(ctx, Name, "nextcloud", "www-data", append([]string{"php", "occ"}, args...)...)
}

// mount is a mount in Nextcloud's list of External storage.
type mount struct {
	ID     int    `json:"mount_id"`
	Point  string `json:"mount_point"`
	Config struct {
		Datadir string `json:"datadir"`
	} `json:"configuration"`
	Users  any `json:"applicable_users"`
	Groups any `json:"applicable_groups"`
}

// mounts is Nextcloud's list of admin-defined External storage.
func (m *Manager) mounts(ctx context.Context) ([]mount, error) {
	out, err := m.occ(ctx, "files_external:list", "--output=json")
	if err != nil {
		return nil, err
	}
	i := strings.IndexByte(out, '[')
	if i < 0 {
		return nil, fmt.Errorf("occ files_external:list said %q", strings.TrimSpace(out))
	}
	var list []mount
	if err := json.NewDecoder(strings.NewReader(out[i:])).Decode(&list); err != nil {
		return nil, fmt.Errorf("reading occ files_external:list: %v", err)
	}
	return list, nil
}

// names is Nextcloud's list of users or groups: a list, or a string
// ("All", or names separated by commas) in older versions.
func names(v any) []string {
	switch v := v.(type) {
	case []any:
		var out []string
		for _, x := range v {
			out = append(out, fmt.Sprint(x))
		}
		return out
	case string:
		if v == "" || v == "All" {
			return nil
		}
		return strings.Split(v, ", ")
	}
	return nil
}

// Folders lists the NAS folders in the compose file, with how Nextcloud
// shows them. Nextcloud must run to say.
func (m *Manager) Folders(ctx context.Context) ([]Folder, error) {
	doc, err := m.composeDoc()
	if err != nil {
		return nil, err
	}
	gids := groupAdds(doc)
	list, err := m.mounts(ctx)
	if err != nil {
		return nil, err
	}
	out := []Folder{}
	for _, v := range volumes(doc, "nextcloud") {
		src, dst, _ := strings.Cut(v, ":")
		dst, _, _ = strings.Cut(dst, ":")
		if !strings.HasPrefix(dst, nasDir) {
			continue
		}
		f := Folder{Path: src, Target: dst, Everyone: true}
		f.Group, f.Access = access(src, gids)
		if i := slices.IndexFunc(list, func(x mount) bool { return x.Config.Datadir == dst }); i >= 0 {
			mt := list[i]
			f.ID, f.Name = mt.ID, strings.TrimPrefix(mt.Point, "/")
			f.Groups = names(mt.Groups)
			f.Everyone = len(f.Groups) == 0 && len(names(mt.Users)) == 0
		}
		out = append(out, f)
	}
	return out, nil
}

// access says, from a folder's owner, group and mode, what www-data in
// containers that joined gids may do there.
func access(path string, gids []string) (group, what string) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", "none"
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return "", "none"
	}
	gid := strconv.FormatUint(uint64(st.Gid), 10)
	group = gid
	if g, err := user.LookupGroupId(gid); err == nil {
		group = g.Name
	}
	mode := fi.Mode().Perm()
	member := st.Gid != 0 && slices.Contains(gids, gid)
	switch {
	case st.Uid == wwwData && mode&0o300 == 0o300, member && mode&0o030 == 0o030, mode&0o003 == 0o003:
		return group, "write"
	case st.Uid == wwwData && mode&0o500 == 0o500, member && mode&0o050 == 0o050, mode&0o005 == 0o005:
		return group, "read"
	}
	return group, "none"
}

// checkFolder validates a NAS folder for Nextcloud.
func (m *Manager) checkFolder(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", rpc.BadRequest("give the folder's full path, such as /tank/media")
	}
	path = filepath.Clean(path)
	if path == "/" || slices.ContainsFunc(systemDirs, func(d string) bool { return path == d || strings.HasPrefix(path, d+"/") }) {
		return "", rpc.BadRequest("%s is a system folder: Nextcloud gets folders with your files only", path)
	}
	fi, err := os.Stat(path)
	if err != nil || !fi.IsDir() {
		return "", rpc.BadRequest("no folder %s on the NAS", path)
	}
	return path, nil
}

// AddFolder shows a NAS folder in Nextcloud, to everyone or to its admin
// group only. Nextcloud restarts to mount it.
func (m *Manager) AddFolder(ctx context.Context, a FolderArgs) error {
	st, err := m.status(ctx)
	if err != nil {
		return err
	}
	if !st.Set || !st.Installed {
		return rpc.BadRequest("Nextcloud is not set up yet")
	}
	path, err := m.checkFolder(a.Path)
	if err != nil {
		return err
	}
	if !folderName.MatchString(a.Name) {
		return rpc.BadRequest("the name in Nextcloud: letters, digits, spaces and _ . -, at most 64")
	}
	doc, err := m.composeDoc()
	if err != nil {
		return err
	}
	// Nextcloud's own files are not a NAS folder.
	for _, v := range volumes(doc, "nextcloud") {
		src, dst, _ := strings.Cut(v, ":")
		dst, _, _ = strings.Cut(dst, ":")
		inside := path == src || strings.HasPrefix(path, src+"/") || strings.HasPrefix(src, path+"/")
		switch {
		case strings.HasPrefix(dst, nasDir) && path == src:
			return rpc.BadRequest("%s is in Nextcloud already", path)
		case !strings.HasPrefix(dst, nasDir) && strings.HasPrefix(src, "/") && inside:
			return rpc.BadRequest("%s holds Nextcloud's own files", path)
		}
	}
	list, err := m.mounts(ctx)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(list, func(x mount) bool { return strings.EqualFold(strings.TrimPrefix(x.Point, "/"), a.Name) }) {
		return rpc.BadRequest("Nextcloud has a folder named %s already", a.Name)
	}
	target := nasDir + slug(a.Name, volumes(doc, "nextcloud"))

	out, err := m.occ(ctx, "files_external:create", "--output=json", "--config=datadir="+target, a.Name, "local", "null::null")
	if err != nil {
		return err
	}
	id, err := strconv.Atoi(strings.TrimSpace(out[strings.LastIndexAny(out, "\n")+1:]))
	if err != nil {
		if id, err = strconv.Atoi(strings.TrimSpace(out)); err != nil {
			return fmt.Errorf("occ files_external:create said %q", strings.TrimSpace(out))
		}
	}
	undo := func() { m.occ(context.WithoutCancel(ctx), "files_external:delete", "--yes", strconv.Itoa(id)) }
	if !a.Everyone {
		if _, err := m.occ(ctx, "files_external:applicable", "--add-group=admin", strconv.Itoa(id)); err != nil {
			undo()
			return err
		}
	}

	var gid uint32
	if fi, err := os.Stat(path); err == nil {
		if s, ok := fi.Sys().(*syscall.Stat_t); ok {
			gid = s.Gid
		}
	}
	for _, svc := range []string{"nextcloud", "cron"} {
		addVolume(doc, svc, path+":"+target)
		if gid != 0 {
			addGroup(doc, svc, strconv.FormatUint(uint64(gid), 10))
		}
	}
	if err := m.saveDoc(ctx, doc); err != nil {
		undo()
		return err
	}
	m.Log.Info("nas folder added to nextcloud", "path", path, "name", a.Name, "everyone", a.Everyone)
	return m.Stacks.Start(Name, "up")
}

// RemoveFolder takes a NAS folder out of Nextcloud; the folder itself
// stays as it is.
func (m *Manager) RemoveFolder(ctx context.Context, a FolderArgs) error {
	doc, err := m.composeDoc()
	if err != nil {
		return err
	}
	var target string
	for _, v := range volumes(doc, "nextcloud") {
		src, dst, _ := strings.Cut(v, ":")
		dst, _, _ = strings.Cut(dst, ":")
		if src == filepath.Clean(a.Path) && strings.HasPrefix(dst, nasDir) {
			target = dst
		}
	}
	if target == "" {
		return rpc.BadRequest("%s is not in Nextcloud", a.Path)
	}
	list, err := m.mounts(ctx)
	if err != nil {
		return err
	}
	for _, mt := range list {
		if mt.Config.Datadir == target {
			if _, err := m.occ(ctx, "files_external:delete", "--yes", strconv.Itoa(mt.ID)); err != nil {
				return err
			}
		}
	}
	for _, svc := range []string{"nextcloud", "cron"} {
		removeVolume(doc, svc, func(v string) bool {
			_, dst, _ := strings.Cut(v, ":")
			dst, _, _ = strings.Cut(dst, ":")
			return dst == target
		})
	}
	// A group no folder needs any more goes too.
	need := map[string]bool{}
	for _, v := range volumes(doc, "nextcloud") {
		src, dst, _ := strings.Cut(v, ":")
		if !strings.HasPrefix(dst, nasDir) {
			continue
		}
		if fi, err := os.Stat(src); err == nil {
			if s, ok := fi.Sys().(*syscall.Stat_t); ok {
				need[strconv.FormatUint(uint64(s.Gid), 10)] = true
			}
		}
	}
	for _, svc := range []string{"nextcloud", "cron"} {
		removeGroups(doc, svc, func(g string) bool { return !need[g] })
	}
	if err := m.saveDoc(ctx, doc); err != nil {
		return err
	}
	m.Log.Info("nas folder removed from nextcloud", "path", a.Path)
	return m.Stacks.Start(Name, "up")
}

// slug is a folder's name in the containers: lower case, unique.
func slug(name string, vols []string) string {
	base := strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(name), "-"), "-")
	if base == "" {
		base = "folder"
	}
	taken := func(s string) bool {
		return slices.ContainsFunc(vols, func(v string) bool {
			_, dst, _ := strings.Cut(v, ":")
			dst, _, _ = strings.Cut(dst, ":")
			return dst == nasDir+s
		})
	}
	s := base
	for i := 2; taken(s); i++ {
		s = fmt.Sprintf("%s-%d", base, i)
	}
	return s
}

// The compose file as a YAML document, so comments and order stay.

func (m *Manager) composeDoc() (*yaml.Node, error) {
	b, err := os.ReadFile(filepath.Join(m.dir(), "compose.yaml"))
	if err != nil {
		return nil, rpc.BadRequest("Nextcloud is not set up by byonas: no %s", filepath.Join(m.dir(), "compose.yaml"))
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, rpc.BadRequest("reading Nextcloud's compose file: %v", err)
	}
	if service(&doc, "nextcloud") == nil {
		return nil, rpc.BadRequest("Nextcloud's compose file has no service nextcloud")
	}
	return &doc, nil
}

func (m *Manager) saveDoc(ctx context.Context, doc *yaml.Node) error {
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return err
	}
	return m.Stacks.Save(ctx, Name, b.String())
}

// get is the value of key in mapping n, nil when it has none.
func get(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

// list is the sequence at key in mapping n, made when there is none.
func list(n *yaml.Node, key string) *yaml.Node {
	if v := get(n, key); v != nil {
		return v
	}
	v := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, v)
	return v
}

func service(doc *yaml.Node, name string) *yaml.Node {
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return nil
	}
	return get(get(doc.Content[0], "services"), name)
}

// volumes are a service's volumes in short form; long ones are skipped.
func volumes(doc *yaml.Node, svc string) []string {
	var out []string
	if v := get(service(doc, svc), "volumes"); v != nil {
		for _, e := range v.Content {
			if e.Kind == yaml.ScalarNode {
				out = append(out, e.Value)
			}
		}
	}
	return out
}

func groupAdds(doc *yaml.Node) []string {
	var out []string
	if v := get(service(doc, "nextcloud"), "group_add"); v != nil {
		for _, e := range v.Content {
			out = append(out, e.Value)
		}
	}
	return out
}

func addVolume(doc *yaml.Node, svc, v string) {
	if s := service(doc, svc); s != nil {
		l := list(s, "volumes")
		l.Content = append(l.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v})
	}
}

func addGroup(doc *yaml.Node, svc, gid string) {
	s := service(doc, svc)
	if s == nil {
		return
	}
	l := list(s, "group_add")
	for _, e := range l.Content {
		if e.Value == gid {
			return
		}
	}
	l.Content = append(l.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: gid, Style: yaml.DoubleQuotedStyle})
}

func removeVolume(doc *yaml.Node, svc string, drop func(string) bool) {
	if l := get(service(doc, svc), "volumes"); l != nil {
		l.Content = slices.DeleteFunc(l.Content, func(e *yaml.Node) bool { return e.Kind == yaml.ScalarNode && drop(e.Value) })
	}
}

func removeGroups(doc *yaml.Node, svc string, drop func(string) bool) {
	s := service(doc, svc)
	l := get(s, "group_add")
	if l == nil {
		return
	}
	l.Content = slices.DeleteFunc(l.Content, func(e *yaml.Node) bool { return drop(e.Value) })
	if len(l.Content) == 0 {
		for i := 0; i+1 < len(s.Content); i += 2 {
			if s.Content[i].Value == "group_add" {
				s.Content = slices.Delete(s.Content, i, i+2)
				break
			}
		}
	}
}

// HandleFolders is the rpc handler for nextcloud.folders.
func (m *Manager) HandleFolders(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := decode[struct{}](raw); err != nil {
		return nil, err
	}
	return m.Folders(ctx)
}

// HandleAddFolder is the rpc handler for nextcloud.folder.add.
func (m *Manager) HandleAddFolder(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[FolderArgs](raw)
	if err != nil {
		return nil, err
	}
	return struct{}{}, m.AddFolder(ctx, a)
}

// HandleRemoveFolder is the rpc handler for nextcloud.folder.remove.
func (m *Manager) HandleRemoveFolder(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[FolderArgs](raw)
	if err != nil {
		return nil, err
	}
	return struct{}{}, m.RemoveFolder(ctx, a)
}
