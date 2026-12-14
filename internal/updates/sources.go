package updates

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// sourceLine is a one-line entry of sources.list: deb, options, the
// archive, the suite and its components.
var sourceLine = regexp.MustCompile(`^(\s*deb(?:-src)?\s+(?:\[[^\]]*\]\s+)?)(\S+)(\s+)(\S+)(\s+)(.*?)(\s*)$`)

// codename is the release this machine runs, such as trixie.
func (m *Manager) codename() string {
	b, err := os.ReadFile(m.Distro)
	if err != nil {
		return ""
	}
	sc := bufio.NewScanner(strings.NewReader(string(b)))
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "VERSION_CODENAME="); ok {
			return strings.Trim(v, `"'`)
		}
	}
	return ""
}

// debianArchive says that a source is one of Debian's own archives of
// this release: a mirror of /debian or /debian-security (or a mirror list
// of that name), a suite of the release (trixie, trixie-updates,
// trixie-security) and main among its components. Other repositories are
// left alone, even when they also have a main.
func debianArchive(uri, suite string, components []string, codename string) bool {
	if strings.HasPrefix(uri, "cdrom:") {
		return false
	}
	// Debian's cloud images name a mirror list instead:
	// mirror+file:///etc/apt/mirrors/debian.list.
	base := strings.TrimSuffix(filepath.Base(strings.TrimRight(uri, "/")), ".list")
	if base != "debian" && base != "debian-security" {
		return false
	}
	if suite != codename && !strings.HasPrefix(suite, codename+"-") {
		return false
	}
	return slices.Contains(components, "main")
}

// enableComponents adds the archive areas want (non-free, say) to every
// Debian source of this release in AptDir that lacks them, in the deb822
// .sources files and in the one-line .list files alike. A changed file is
// kept as file.byonas-bak first, unless an older backup is there. It
// returns the files it changed.
func (m *Manager) enableComponents(want []string) ([]string, error) {
	if len(want) == 0 {
		return nil, nil
	}
	codename := m.codename()
	if codename == "" {
		return nil, fmt.Errorf("cannot tell which Debian release this is from %s", m.Distro)
	}
	files := []string{filepath.Join(m.AptDir, "sources.list")}
	for _, pat := range []string{"*.list", "*.sources"} {
		more, _ := filepath.Glob(filepath.Join(m.AptDir, "sources.list.d", pat))
		files = append(files, more...)
	}
	var changed []string
	found := false
	for _, f := range files {
		b, err := os.ReadFile(f)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return changed, err
		}
		var out string
		var hit bool
		if strings.HasSuffix(f, ".sources") {
			out, hit = addDeb822(string(b), want, codename)
		} else {
			out, hit = addOneLine(string(b), want, codename)
		}
		found = found || hit
		if out == string(b) {
			continue
		}
		if err := replaceFile(f, b, out); err != nil {
			return changed, err
		}
		changed = append(changed, f)
	}
	if !found {
		return nil, fmt.Errorf("there is no Debian source for %s with main in %s: add %s to it yourself", codename, m.AptDir, strings.Join(want, " "))
	}
	if len(changed) > 0 {
		m.Log.Info("apt components added", "components", want, "files", changed)
	}
	return changed, nil
}

// replaceFile writes out over f, after keeping old as f.byonas-bak when
// there is no backup yet.
func replaceFile(f string, old []byte, out string) error {
	info, err := os.Stat(f)
	if err != nil {
		return err
	}
	if _, err := os.Stat(f + ".byonas-bak"); os.IsNotExist(err) {
		if err := os.WriteFile(f+".byonas-bak", old, info.Mode().Perm()); err != nil {
			return err
		}
	}
	tmp := f + ".byonas-new"
	if err := os.WriteFile(tmp, []byte(out), info.Mode().Perm()); err != nil {
		return err
	}
	return os.Rename(tmp, f)
}

// missing are the components of want that have is without.
func missing(have, want []string) []string {
	var add []string
	for _, w := range want {
		if !slices.Contains(have, w) {
			add = append(add, w)
		}
	}
	return add
}

// addOneLine adds the components to the matching lines of a sources.list
// file. hit says that a Debian source of the release was there at all.
func addOneLine(text string, want []string, codename string) (string, bool) {
	lines := strings.Split(text, "\n")
	hit := false
	for i, l := range lines {
		mm := sourceLine.FindStringSubmatch(l)
		if mm == nil {
			continue
		}
		comps := strings.Fields(mm[6])
		if !debianArchive(mm[2], mm[4], comps, codename) {
			continue
		}
		hit = true
		if add := missing(comps, want); len(add) > 0 {
			lines[i] = mm[1] + mm[2] + mm[3] + mm[4] + mm[5] + strings.Join(append(comps, add...), " ") + mm[7]
		}
	}
	return strings.Join(lines, "\n"), hit
}

// addDeb822 adds the components to the matching stanzas of a .sources
// file: Types with deb, a Debian URI, a suite of the release, main among
// the Components, and not Enabled: no. Only the Components line changes.
func addDeb822(text string, want []string, codename string) (string, bool) {
	lines := strings.Split(text, "\n")
	hit := false
	start := 0
	for i := 0; i <= len(lines); i++ {
		if i < len(lines) && strings.TrimSpace(lines[i]) != "" {
			continue
		}
		if stanzaHit := addStanza(lines[start:i], want, codename); stanzaHit {
			hit = true
		}
		start = i + 1
	}
	return strings.Join(lines, "\n"), hit
}

// addStanza is addDeb822 for one stanza; it changes lines in place.
func addStanza(lines []string, want []string, codename string) bool {
	fields := map[string]string{}
	compLine := -1
	key := ""
	for i, l := range lines {
		if strings.HasPrefix(l, "#") {
			continue
		}
		if l != "" && (l[0] == ' ' || l[0] == '\t') {
			if key != "" {
				fields[key] += " " + strings.TrimSpace(l)
			}
			continue
		}
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			key = ""
			continue
		}
		key = strings.ToLower(strings.TrimSpace(k))
		fields[key] = strings.TrimSpace(v)
		if key == "components" {
			compLine = i
		}
	}
	if compLine < 0 || strings.EqualFold(fields["enabled"], "no") || !slices.Contains(strings.Fields(fields["types"]), "deb") {
		return false
	}
	comps := strings.Fields(fields["components"])
	match := false
	for _, uri := range strings.Fields(fields["uris"]) {
		for _, suite := range strings.Fields(fields["suites"]) {
			if debianArchive(uri, suite, comps, codename) {
				match = true
			}
		}
	}
	if !match {
		return false
	}
	if add := missing(comps, want); len(add) > 0 {
		lines[compLine] = strings.TrimRight(lines[compLine], " \t") + " " + strings.Join(add, " ")
	}
	return true
}
