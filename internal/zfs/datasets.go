package zfs

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Prop is a dataset property with where its value comes from.
type Prop struct {
	Value  string `json:"value"`
	Source string `json:"source"`         // local, inherited, default, received, temporary or none
	From   string `json:"from,omitempty"` // for inherited: the dataset it comes from
}

// Dataset is a filesystem or volume.
type Dataset struct {
	Name        string `json:"name"`
	Type        string `json:"type"` // filesystem or volume
	Pool        string `json:"pool"`
	Used        uint64 `json:"used"`
	Available   uint64 `json:"available"`
	Referenced  uint64 `json:"referenced"`
	Quota       uint64 `json:"quota"` // 0: none
	Mountpoint  string `json:"mountpoint,omitempty"`
	Mounted     bool   `json:"mounted"`
	Compression Prop   `json:"compression"`
	Atime       Prop   `json:"atime"`
	// Schedule is the automatic snapshot schedule (ScheduleProperty);
	// Value "-" when not set anywhere.
	Schedule Prop `json:"schedule"`
}

// ScheduleProperty is the ZFS user property for automatic snapshots; see
// package schedule.
const ScheduleProperty = "byonas:snapshots"

// Snapshot is one snapshot of a dataset.
type Snapshot struct {
	Name       string `json:"name"`    // pool/data@name
	Dataset    string `json:"dataset"` // pool/data
	Snapshot   string `json:"snapshot"`
	Used       uint64 `json:"used"`
	Referenced uint64 `json:"referenced"`
	Created    int64  `json:"created"` // unix seconds
}

type rawProp struct {
	Value  json.RawMessage `json:"value"`
	Source struct {
		Type string `json:"type"`
		Data string `json:"data"`
	} `json:"source"`
}

type rawDataset struct {
	Name       string             `json:"name"`
	Type       string             `json:"type"`
	Pool       string             `json:"pool"`
	Dataset    string             `json:"dataset"`
	Snapshot   string             `json:"snapshot_name"`
	Properties map[string]rawProp `json:"properties"`
}

func (r rawDataset) str(name string) string {
	p, ok := r.Properties[name]
	if !ok {
		return ""
	}
	var s string
	if json.Unmarshal(p.Value, &s) == nil {
		return s
	}
	return string(p.Value) // a number
}

func (r rawDataset) num(name string) uint64 {
	var n uint64
	if p, ok := r.Properties[name]; ok {
		json.Unmarshal(p.Value, &n)
	}
	return n
}

func (r rawDataset) prop(name string) Prop {
	p := r.Properties[name]
	out := Prop{Value: r.str(name), Source: strings.ToLower(p.Source.Type)}
	if out.Source == "inherited" {
		out.From = p.Source.Data
	}
	return out
}

func parseList(out []byte) ([]rawDataset, error) {
	var doc struct {
		Datasets map[string]rawDataset `json:"datasets"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		return nil, fmt.Errorf("zfs list -j: %w (byonas needs OpenZFS 2.3 or later)", err)
	}
	list := make([]rawDataset, 0, len(doc.Datasets))
	for _, d := range doc.Datasets {
		list = append(list, d)
	}
	return list, nil
}

// ListDatasets returns every filesystem and volume, parents before children.
func ListDatasets(ctx context.Context) ([]Dataset, error) {
	out, err := run(ctx, "zfs", "list", "-j", "--json-int", "-t", "filesystem,volume",
		"-o", "name,used,available,referenced,quota,mountpoint,mounted,compression,atime,"+ScheduleProperty)
	if err != nil {
		return nil, err
	}
	return parseDatasets(out)
}

func parseDatasets(out []byte) ([]Dataset, error) {
	raw, err := parseList(out)
	if err != nil {
		return nil, err
	}
	list := make([]Dataset, 0, len(raw))
	for _, r := range raw {
		d := Dataset{
			Name: r.Name, Type: strings.ToLower(r.Type), Pool: r.Pool,
			Used: r.num("used"), Available: r.num("available"), Referenced: r.num("referenced"),
			Quota: r.num("quota"), Mounted: r.str("mounted") == "yes",
			Compression: r.prop("compression"), Atime: r.prop("atime"),
			Schedule: r.prop(ScheduleProperty),
		}
		if mp := r.str("mountpoint"); mp != "-" && mp != "none" {
			d.Mountpoint = mp
		}
		list = append(list, d)
	}
	// "pool/a" < "pool/a/b" < "pool/a-x" would put a sibling between a
	// parent and its child; compare per path component instead.
	sort.Slice(list, func(i, j int) bool {
		return strings.ReplaceAll(list[i].Name, "/", "\x00") < strings.ReplaceAll(list[j].Name, "/", "\x00")
	})
	return list, nil
}

// ListSnapshots returns every snapshot, per dataset, oldest first; given
// datasets, only theirs. On a pool with many snapshots and a cold cache the
// whole list can take most of a minute.
func ListSnapshots(ctx context.Context, datasets ...string) ([]Snapshot, error) {
	args := []string{"list", "-j", "--json-int", "-t", "snapshot", "-o", "name,used,referenced,creation"}
	if len(datasets) > 0 {
		args = append(append(args, "-d", "1"), datasets...)
	}
	out, err := run(ctx, "zfs", args...)
	if err != nil {
		return nil, err
	}
	return parseSnapshots(out)
}

func parseSnapshots(out []byte) ([]Snapshot, error) {
	raw, err := parseList(out)
	if err != nil {
		return nil, err
	}
	list := make([]Snapshot, 0, len(raw))
	for _, r := range raw {
		list = append(list, Snapshot{
			Name: r.Name, Dataset: r.Dataset, Snapshot: r.Snapshot,
			Used: r.num("used"), Referenced: r.num("referenced"), Created: int64(r.num("creation")),
		})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Dataset != list[j].Dataset {
			return list[i].Dataset < list[j].Dataset
		}
		if list[i].Created != list[j].Created {
			return list[i].Created < list[j].Created
		}
		return list[i].Snapshot < list[j].Snapshot
	})
	return list, nil
}

var (
	component = `[A-Za-z0-9_.:-]+`
	// datasetName is a pool name plus components, as zfs create accepts
	// them, without spaces (allowed by ZFS, trouble in every script).
	datasetName  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.:-]*(/` + component + `)*$`)
	snapshotName = regexp.MustCompile(`^` + component + `$`)
)

// ValidDatasetName reports whether name is a dataset name byonas accepts.
func ValidDatasetName(name string) bool {
	if len(name) > 200 || !datasetName.MatchString(name) {
		return false
	}
	for _, c := range strings.Split(name, "/") {
		if c == "." || c == ".." || strings.HasPrefix(c, "-") {
			return false
		}
	}
	return true
}

// ValidSnapshotName reports whether name is a snapshot name (the part after
// the @) byonas accepts.
func ValidSnapshotName(name string) bool {
	return len(name) <= 100 && snapshotName.MatchString(name) && !strings.HasPrefix(name, "-") && name != "." && name != ".."
}

// CreateDataset creates a filesystem with properties set at creation.
func CreateDataset(ctx context.Context, name string, props map[string]string) error {
	args := []string{"create"}
	for _, k := range sortedKeys(props) {
		args = append(args, "-o", k+"="+props[k])
	}
	_, err := run(ctx, "zfs", append(args, "--", name)...)
	return err
}

// SetProps sets properties on a dataset; an empty value inherits it from the
// parent again.
func SetProps(ctx context.Context, name string, props map[string]string) error {
	var set []string
	for _, k := range sortedKeys(props) {
		if props[k] == "" {
			if _, err := run(ctx, "zfs", "inherit", k, name); err != nil {
				return err
			}
			continue
		}
		set = append(set, k+"="+props[k])
	}
	if len(set) == 0 {
		return nil
	}
	_, err := run(ctx, "zfs", append(append([]string{"set"}, set...), name)...)
	return err
}

// Destroy destroys a dataset or a snapshot. recursive also destroys the
// dataset's children and snapshots; without it zfs refuses a dataset that
// has any.
func Destroy(ctx context.Context, name string, recursive bool) error {
	args := []string{"destroy"}
	if recursive {
		args = append(args, "-r")
	}
	_, err := run(ctx, "zfs", append(args, "--", name)...)
	return err
}

// TakeSnapshots takes several snapshots (dataset@name each) in one zfs
// command: those in one pool are taken at the same moment.
func TakeSnapshots(ctx context.Context, names []string) error {
	_, err := run(ctx, "zfs", append([]string{"snapshot", "--"}, names...)...)
	return err
}

// TakeSnapshot takes a snapshot dataset@name; recursive also of every child,
// at the same moment.
func TakeSnapshot(ctx context.Context, dataset, name string, recursive bool) error {
	args := []string{"snapshot"}
	if recursive {
		args = append(args, "-r")
	}
	_, err := run(ctx, "zfs", append(args, "--", dataset+"@"+name)...)
	return err
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
