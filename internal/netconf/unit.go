package netconf

import (
	"fmt"
	"strings"
)

// unitFile is a systemd-style INI file, such as a .network file of
// systemd-networkd: comments before the first section, then sections of
// Key=Value lines.
type unitFile struct {
	header   []string // comment and blank lines before the first section
	sections []unitSection
	odd      string // why byonas would not write it back as it is
}

type unitSection struct {
	name string
	keys []keyValue
}

type keyValue struct {
	key, value string
}

func parseUnit(text string) unitFile {
	var f unitFile
	for i, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		t := strings.TrimSpace(line)
		switch {
		case len(f.sections) == 0 && (t == "" || t[0] == '#' || t[0] == ';'):
			f.header = append(f.header, line)
		case t == "":
		case t[0] == '#' || t[0] == ';':
			if f.odd == "" {
				f.odd = fmt.Sprintf("line %d is a comment inside a section, which byonas would lose", i+1)
			}
		case strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]"):
			f.sections = append(f.sections, unitSection{name: strings.TrimSpace(t[1 : len(t)-1])})
		case len(f.sections) == 0:
			if f.odd == "" {
				f.odd = fmt.Sprintf("line %d comes before any section", i+1)
			}
		case strings.HasSuffix(t, `\`):
			if f.odd == "" {
				f.odd = fmt.Sprintf("line %d goes on on the next line", i+1)
			}
		default:
			k, v, ok := strings.Cut(t, "=")
			if !ok {
				if f.odd == "" {
					f.odd = fmt.Sprintf("line %d is not a setting", i+1)
				}
				continue
			}
			s := &f.sections[len(f.sections)-1]
			s.keys = append(s.keys, keyValue{strings.TrimSpace(k), strings.TrimSpace(v)})
		}
	}
	// Blank lines between the header and the first section are layout.
	for len(f.header) > 0 && strings.TrimSpace(f.header[len(f.header)-1]) == "" {
		f.header = f.header[:len(f.header)-1]
	}
	return f
}

// format writes the file the way systemd's own examples look: a blank
// line between sections.
func (f unitFile) format() string {
	var b strings.Builder
	for _, l := range f.header {
		b.WriteString(l + "\n")
	}
	for i, s := range f.sections {
		if i > 0 || len(f.header) > 0 {
			b.WriteString("\n")
		}
		b.WriteString("[" + s.name + "]\n")
		for _, kv := range s.keys {
			b.WriteString(kv.key + "=" + kv.value + "\n")
		}
	}
	return b.String()
}
