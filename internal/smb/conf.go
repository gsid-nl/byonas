// Package smb manages SMB shares (Samba) and the Samba passwords of the
// accounts that may use them. The shares stay in /etc/samba/smb.conf: byonas
// changes only the sections of the shares changed here, and only sections it
// understands completely; [global] and everything else is left alone.
package smb

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Share is a share section of smb.conf.
type Share struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Comment string `json:"comment"`
	// Users are the valid users: account names and @groups. Empty: every
	// account with a Samba password.
	Users      []string `json:"users"`
	ReadOnly   bool     `json:"read_only"`
	Browseable bool     `json:"browseable"`
	// Group: new files and folders belong to this group and its members
	// may change them (force group, create mask 0664, directory mask
	// 0775). Empty: files belong to whoever writes them.
	Group string `json:"group"`
	// TimeMachine: Macs may back up here (vfs objects catia fruit
	// streams_xattr, fruit:time machine); TimeMachineMax caps the space
	// the backups take, such as 500G.
	TimeMachine    bool   `json:"time_machine"`
	TimeMachineMax string `json:"time_machine_max"`
	// Spotlight: Finder's search field on a Mac searches the share through
	// byonasd's index, instead of the Mac going through every folder.
	Spotlight bool `json:"spotlight"`
	// Editable: byonas understands every line of the section, so it can
	// write it again without losing anything; Why says why not.
	Editable bool   `json:"editable"`
	Why      string `json:"why,omitempty"`
	Line     int    `json:"line"`              // of the [name] line, from 1
	Missing  bool   `json:"missing,omitempty"` // the folder does not exist
	Special  bool   `json:"special,omitempty"` // [homes], [printers], [print$]
}

type param struct {
	key, value string
}

// section is a [name] section: its lines run from first to last, the last
// setting; comments and blank lines after it belong to what follows.
type section struct {
	name        string
	first, last int
	params      []param
	comments    []int // lines of comments inside the section
	odd         string
}

var headerLine = regexp.MustCompile(`^\s*\[([^\]]*)\]\s*$`)

// parse splits the lines of smb.conf into sections.
func parse(lines []string) []section {
	var secs []section
	for i, l := range lines {
		if m := headerLine.FindStringSubmatch(l); m != nil {
			secs = append(secs, section{name: strings.TrimSpace(m[1]), first: i, last: i})
			continue
		}
		if len(secs) == 0 {
			continue
		}
		s := &secs[len(secs)-1]
		t := strings.TrimSpace(l)
		switch {
		case t == "":
		case t[0] == '#' || t[0] == ';':
			s.comments = append(s.comments, i)
		default:
			s.last = i
			k, v, ok := strings.Cut(t, "=")
			switch {
			case !ok:
				s.odd = fmt.Sprintf("line %d is not a setting", i+1)
			case strings.HasSuffix(t, `\`):
				s.odd = fmt.Sprintf("line %d goes on on the next line", i+1)
			default:
				s.params = append(s.params, param{key: strings.TrimSpace(k), value: strings.TrimSpace(v)})
			}
		}
	}
	for i := range secs {
		s := &secs[i]
		if s.odd == "" && slices.ContainsFunc(s.comments, func(c int) bool { return c < s.last }) {
			s.odd = "it has comments, which byonas would lose"
		}
	}
	return secs
}

// normKey is how Samba compares parameter names: case and spaces do not
// count.
func normKey(k string) string {
	return strings.ToLower(strings.NewReplacer(" ", "", "_", "", "\t", "").Replace(k))
}

func parseBool(v string) (bool, bool) {
	switch strings.ToLower(v) {
	case "yes", "true", "1", "on":
		return true, true
	case "no", "false", "0", "off":
		return false, true
	}
	return false, false
}

var special = []string{"global", "homes", "printers", "print$"}

// share reads a section as a share. Settings Samba has defaults for are
// set to those first: read only = yes, browseable = yes.
func (s section) share() Share {
	sh := Share{Name: s.name, Users: []string{}, ReadOnly: true, Browseable: true, Editable: true, Line: s.first + 1}
	if slices.Contains(special, strings.ToLower(s.name)) {
		sh.Special, sh.Editable = true, false
		sh.Why = map[string]string{
			"homes":    "Samba's section for every account's home folder",
			"printers": "Samba's section for printers",
			"print$":   "Samba's section for printer drivers",
		}[strings.ToLower(s.name)]
	}
	refuse := func(why string) {
		if sh.Editable {
			sh.Editable, sh.Why = false, why
		}
	}
	if s.odd != "" {
		refuse(s.odd)
	}
	seen := map[string]bool{}
	spotlight := 0 // of the settings in searchParams, those that are there
	for _, p := range s.params {
		k := normKey(p.key)
		switch k {
		case "directory":
			k = "path"
		case "browsable":
			k = "browseable"
		case "writable", "writeok":
			k = "writeable"
		}
		if seen[k] || k == "writeable" && seen["readonly"] || k == "readonly" && seen["writeable"] {
			refuse(fmt.Sprintf("it sets %s twice", p.key))
		}
		seen[k] = true
		switch k {
		case "path":
			sh.Path = p.value
		case "comment":
			sh.Comment = p.value
		case "validusers":
			if strings.ContainsAny(p.value, `"%`) {
				refuse("its valid users use quotes or %")
			}
			sh.Users = strings.FieldsFunc(p.value, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' })
		case "forcegroup":
			sh.Group = p.value
		case "createmask", "directorymask":
			want := map[string]int64{"createmask": 0o664, "directorymask": 0o775}[k]
			if v, err := strconv.ParseInt(p.value, 8, 32); err != nil || v != want {
				refuse(fmt.Sprintf("%s = %s is not what byonas writes (%04o)", p.key, p.value, want))
			}
		case "vfsobjects":
			if strings.Join(strings.Fields(p.value), " ") != fruitObjects {
				refuse(fmt.Sprintf("vfs objects = %s is not what byonas writes for Time Machine", p.value))
			}
		case "fruit:timemachine":
			b, ok := parseBool(p.value)
			if !ok || !b {
				refuse(fmt.Sprintf("%s = %s is not what byonas writes", p.key, p.value))
			}
			sh.TimeMachine = true
		case "fruit:timemachinemaxsize":
			if !maxSize.MatchString(p.value) {
				refuse(fmt.Sprintf("%s = %s is not a size byonas writes, such as 500G", p.key, p.value))
			}
			sh.TimeMachineMax = p.value
		case "readonly", "writeable", "browseable":
			b, ok := parseBool(p.value)
			if !ok {
				refuse(fmt.Sprintf("%s = %s is not yes or no", p.key, p.value))
			}
			switch k {
			case "readonly":
				sh.ReadOnly = b
			case "writeable":
				sh.ReadOnly = !b
			default:
				sh.Browseable = b
			}
		default:
			i := slices.IndexFunc(searchParams, func(q param) bool { return normKey(q.key) == k })
			switch {
			case i < 0:
				refuse(fmt.Sprintf("it sets %s, which byonas does not handle", p.key))
			case strings.EqualFold(p.value, searchParams[i].value):
				spotlight++
			default:
				refuse(fmt.Sprintf("%s = %s is not what byonas writes for Spotlight search", p.key, p.value))
			}
		}
	}
	sh.Spotlight = spotlight == len(searchParams)
	if spotlight > 0 && !sh.Spotlight {
		refuse("it sets Spotlight settings apart; byonas writes them together")
	}
	if sh.Path == "" && !sh.Special {
		refuse("it has no path")
	}
	// Settings byonas only writes together.
	if (sh.Group != "") != seen["createmask"] || seen["createmask"] != seen["directorymask"] {
		refuse("it sets force group, create mask and directory mask apart; byonas writes them together")
	}
	if sh.TimeMachine != seen["vfsobjects"] || sh.TimeMachineMax != "" && !sh.TimeMachine {
		refuse("it sets vfs objects or Time Machine settings apart; byonas writes them together")
	}
	return sh
}

// fruitObjects are the modules Time Machine needs, in the order Samba's
// vfs_fruit manual gives them.
const fruitObjects = "catia fruit streams_xattr"

// Where byonasd answers Samba's searches.
const (
	SearchAddress = "127.0.0.1"
	SearchPort    = "29200"
)

// searchParams have Samba pass on the searches in a share to byonasd, which
// answers as an Elasticsearch server does. Samba stops at 100 files unless
// told otherwise.
var searchParams = []param{
	{"spotlight", "yes"},
	{"spotlight backend", "elasticsearch"},
	{"elasticsearch:address", SearchAddress},
	{"elasticsearch:port", SearchPort},
	{"elasticsearch:max results", "5000"},
}

// searchGlobals are for [global], the only place Samba reads them: without
// them a search fails as soon as Finder names a property or a kind of file
// Samba does not know.
var searchGlobals = []param{
	{"elasticsearch:ignore unknown attribute", "yes"},
	{"elasticsearch:ignore unknown type", "yes"},
}

// setGlobals puts searchGlobals in [global] when a share has Spotlight search
// on, unless they are there already, and takes out the lines it put there
// when no share has it any more.
func setGlobals(lines []string) []string {
	secs := parse(lines)
	g := slices.IndexFunc(secs, func(s section) bool { return strings.EqualFold(s.name, "global") })
	if g < 0 {
		return lines
	}
	on, used := false, false
	for _, s := range secs {
		on = on || s.share().Spotlight
		used = used || slices.ContainsFunc(s.params, func(p param) bool { return normKey(p.key) == "spotlight" })
	}
	next := slices.Clone(lines)
	for _, p := range searchGlobals {
		line := "   " + p.key + " = " + p.value
		there := slices.ContainsFunc(secs[g].params, func(q param) bool { return normKey(q.key) == normKey(p.key) })
		switch {
		case on && !there:
			next = slices.Insert(next, secs[g].last+1, line)
		case !used && there:
			if i := slices.Index(next, line); i > secs[g].first && i <= secs[g].last {
				next = slices.Delete(next, i, i+1)
			}
		}
		secs = parse(next)
	}
	return next
}

var maxSize = regexp.MustCompile(`^[1-9][0-9]{0,5}[MGT]$`)

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// format writes a share the way Debian's smb.conf writes its sections.
func format(sh Share) []string {
	lines := []string{"[" + sh.Name + "]"}
	add := func(k, v string) { lines = append(lines, "   "+k+" = "+v) }
	if sh.Comment != "" {
		add("comment", sh.Comment)
	}
	add("path", sh.Path)
	if len(sh.Users) > 0 {
		add("valid users", strings.Join(sh.Users, " "))
	}
	add("read only", yesNo(sh.ReadOnly))
	add("browseable", yesNo(sh.Browseable))
	if sh.Group != "" {
		add("force group", sh.Group)
		add("create mask", "0664")
		add("directory mask", "0775")
	}
	if sh.TimeMachine {
		add("vfs objects", fruitObjects)
		add("fruit:time machine", "yes")
		if sh.TimeMachineMax != "" {
			add("fruit:time machine max size", sh.TimeMachineMax)
		}
	}
	if sh.Spotlight {
		for _, p := range searchParams {
			add(p.key, p.value)
		}
	}
	return lines
}

// replace returns lines with the section at index i (of secs) replaced by
// repl, removed when repl is nil, or appended when i < 0.
func replace(lines []string, secs []section, i int, repl []string) []string {
	next := slices.Clone(lines)
	switch {
	case i < 0:
		// After the last line that is not blank, behind a blank line; blank
		// lines at the end of the file stay at the end, so that removing the
		// section gives the file back as it was.
		end := len(next)
		for end > 0 && strings.TrimSpace(next[end-1]) == "" {
			end--
		}
		out := slices.Clone(next[:end])
		if end > 0 {
			out = append(out, "")
		}
		out = append(out, repl...)
		return append(out, next[end:]...)
	case repl == nil:
		first := secs[i].first
		// The blank line before the section goes with it.
		if first > 0 && strings.TrimSpace(next[first-1]) == "" {
			first--
		}
		return slices.Delete(next, first, secs[i].last+1)
	default:
		return slices.Replace(next, secs[i].first, secs[i].last+1, repl...)
	}
}
