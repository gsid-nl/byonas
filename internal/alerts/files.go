// Package alerts sets up the mail that carries a NAS's alerts, and says who
// sends them. Everything stays in the files Debian uses: msmtp reads
// /etc/msmtprc, its aliases file sends the mail for root (and for any other
// local user) to your address, and zed, smartd and mdadm mail root as
// Debian sets them up. byonas changes only the settings it shows, in those
// files, and keeps every other line and comment as it was.
package alerts

import (
	"slices"
	"strings"
)

// confLine splits a line of an msmtp configuration file into its command
// and argument; cmd is "" for a blank line or a comment. msmtp takes the
// rest of the line as the argument, and drops one pair of double quotes
// around it (there for blanks at either end): nothing in it is escaped.
func confLine(s string) (cmd, arg string) {
	t := strings.TrimLeft(s, " \t")
	if t == "" || t[0] == '#' {
		return "", ""
	}
	i := strings.IndexAny(t, " \t")
	if i < 0 {
		return t, ""
	}
	arg = strings.Trim(t[i:], " \t")
	if len(arg) >= 2 && arg[0] == '"' && arg[len(arg)-1] == '"' {
		arg = arg[1 : len(arg)-1]
	}
	return t[:i], arg
}

// section is a defaults section (account "") or an account of an msmtp
// configuration file.
type section struct {
	account string
	parents []string // the accounts it copies: account a : b, c
	head    int      // the index of its defaults or account line
	end     int      // the index after its last line
}

func sections(lines []string) []section {
	var out []section
	for i, l := range lines {
		switch cmd, arg := confLine(l); cmd {
		case "defaults":
			out = append(out, section{head: i})
		case "account":
			name, from, _ := strings.Cut(arg, ":")
			s := section{account: strings.TrimSpace(name), head: i}
			for p := range strings.SplitSeq(from, ",") {
				if p = strings.TrimSpace(p); p != "" {
					s.parents = append(s.parents, p)
				}
			}
			out = append(out, s)
		}
	}
	for i := range out {
		out[i].end = len(lines)
		if i+1 < len(out) {
			out[i].end = out[i+1].head
		}
	}
	return out
}

func findAccount(secs []section, name string) (section, bool) {
	i := slices.IndexFunc(secs, func(s section) bool { return s.head >= 0 && s.account == name && name != "" })
	if i < 0 {
		return section{}, false
	}
	return secs[i], true
}

// own returns the value a section sets for key itself; the last one counts.
func own(lines []string, s section, key string) (string, bool) {
	v, ok := "", false
	for _, l := range lines[s.head+1 : s.end] {
		if cmd, arg := confLine(l); cmd == key {
			v, ok = arg, true
		}
	}
	return v, ok
}

// get returns the value of key for an account as msmtp sees it: its own,
// else that of the accounts it copies (the last one first), else that of
// the defaults sections before it.
func get(lines []string, secs []section, s section, key string) (string, bool) {
	if v, ok := own(lines, s, key); ok {
		return v, true
	}
	for _, p := range slices.Backward(s.parents) {
		if ps, ok := findAccount(secs, p); ok && ps.head < s.head {
			if v, ok := get(lines, secs, ps, key); ok {
				return v, true
			}
		}
	}
	for _, d := range slices.Backward(secs) {
		if d.account == "" && d.head < s.head {
			if v, ok := own(lines, d, key); ok {
				return v, true
			}
		}
	}
	return "", false
}

// hasCommands reports whether a section sets anything itself.
func hasCommands(lines []string, s section) bool {
	for _, l := range lines[s.head+1 : s.end] {
		if cmd, _ := confLine(l); cmd != "" {
			return true
		}
	}
	return false
}

// target names the account byonas edits: the one msmtp uses when no
// account is named, "default", or the one account it only copies
// (account default : gmail). Without a default account it is "byonas",
// and the file needs "account default : byonas" after it.
func target(lines []string) (name string, needDefault bool) {
	secs := sections(lines)
	d, ok := findAccount(secs, "default")
	if !ok {
		return "byonas", true
	}
	if len(d.parents) == 1 && !hasCommands(lines, d) {
		if p, ok := findAccount(secs, d.parents[0]); ok && p.head < d.head {
			return p.account, false
		}
	}
	return "default", false
}

// setKey sets key in account to value, or removes it when value is "":
// the first line that sets it is replaced and any later ones removed; a
// new key goes after the account's last command.
func setKey(lines []string, account, key, value string) []string {
	s, ok := findAccount(sections(lines), account)
	if !ok {
		return lines
	}
	var at []int
	last := s.head
	for i := s.head + 1; i < s.end; i++ {
		cmd, _ := confLine(lines[i])
		if cmd == key {
			at = append(at, i)
		}
		if cmd != "" {
			last = i
		}
	}
	text := key + " " + value
	switch {
	case len(at) == 0 && value == "":
		return lines
	case len(at) == 0:
		return slices.Insert(lines, last+1, text)
	}
	for _, i := range slices.Backward(at[1:]) {
		lines = slices.Delete(lines, i, i+1)
	}
	if value == "" {
		return slices.Delete(lines, at[0], at[0]+1)
	}
	lines[at[0]] = text
	return lines
}

// quote writes a value msmtp reads back exactly: it drops one pair of
// quotes and keeps everything between them.
func quote(v string) string { return `"` + v + `"` }

// aliasGet returns the addresses an aliases file gives a local name.
func aliasGet(lines []string, name string) (string, bool) {
	for _, l := range lines {
		if n, v, ok := aliasLine(l); ok && n == name {
			return v, true
		}
	}
	return "", false
}

func aliasLine(l string) (name, value string, ok bool) {
	l, _, _ = strings.Cut(l, "#")
	n, v, ok := strings.Cut(l, ":")
	if !ok || strings.TrimSpace(n) == "" {
		return "", "", false
	}
	return strings.TrimSpace(n), strings.TrimSpace(v), true
}

// aliasSet gives a local name its addresses: its line is replaced (later
// ones for the same name removed), or added at the end.
func aliasSet(lines []string, name, value string) []string {
	text := name + ": " + value
	found := false
	out := lines[:0:0]
	for _, l := range lines {
		if n, _, ok := aliasLine(l); ok && n == name {
			if !found {
				out = append(out, text)
				found = true
			}
			continue
		}
		out = append(out, l)
	}
	if !found {
		out = append(out, text)
	}
	return out
}

// rcGet returns a variable of a shell file such as zed.rc: the last line
// that sets it and is not a comment, without the quotes around the value.
func rcGet(lines []string, key string) (string, bool) {
	v, ok := "", false
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if val, found := strings.CutPrefix(t, key+"="); found {
			v, ok = unquoteShell(val), true
		}
	}
	return v, ok
}

func unquoteShell(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
		return v[1 : len(v)-1]
	}
	return v
}

// rcSet sets a variable of a shell file: the line that sets it is
// replaced (later ones removed); else the new line goes right after the
// commented-out example (#KEY=...) the file has, else at the end.
func rcSet(lines []string, key, value string) []string {
	text := key + "=" + value
	if strings.Trim(value, "0123456789") != "" {
		text = key + `="` + value + `"`
	}
	found := false
	out := lines[:0:0]
	for _, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), key+"=") {
			if !found {
				out = append(out, text)
				found = true
			}
			continue
		}
		out = append(out, l)
	}
	if found {
		return out
	}
	for i, l := range out {
		if t := strings.TrimLeft(strings.TrimSpace(l), "# "); strings.HasPrefix(t, key+"=") {
			return slices.Insert(out, i+1, text)
		}
	}
	return append(out, text)
}
