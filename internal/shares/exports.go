// Package shares manages NFS exports. /etc/exports stays the source: byonas
// reads it, changes only the lines of the exports it is asked to change, and
// keeps every comment and every line it does not understand as it was. After
// a change, exportfs -ra makes the server follow the file; when exportfs
// refuses the new file, the old one is put back.
//
// Files in /etc/exports.d (zfs share writes zfs.exports there, for datasets
// with sharenfs) are shown but not changed.
package shares

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Client is who may mount an export, and how.
type Client struct {
	// Host is a host name, an address or network (192.168.1.0/24), a
	// wildcard (*.lan), a netgroup (@group) or * for everyone.
	Host   string `json:"host"`
	Access string `json:"access"` // rw or ro
	Writes string `json:"writes"` // sync or async
	// Squash is what happens to a client's root user, or to everyone:
	// root_squash, no_root_squash or all_squash.
	Squash string `json:"squash"`
	// Other are further options byonas knows and keeps: anonuid=1000,
	// no_subtree_check, crossmnt, ...
	Other []string `json:"other"`
}

// Export is one exported directory.
type Export struct {
	Path    string   `json:"path"`
	Clients []Client `json:"clients"`
	File    string   `json:"file"` // where it is written
	Line    int      `json:"line"` // its first line there, from 1
	// Editable is false for an export byonas does not change: in another
	// file, or written in a way byonas would not write back unchanged.
	// Why says why.
	Editable bool   `json:"editable"`
	Why      string `json:"why,omitempty"`
	Active   bool   `json:"active"` // in the server's export table now
	Missing  bool   `json:"missing,omitempty"`
}

// entry is one export in a file, with the lines it takes.
type entry struct {
	Export
	first, last int // line indexes in the file, from 0
}

var (
	hostPattern = regexp.MustCompile(`^(\*|@[A-Za-z0-9_.-]+|[A-Za-z0-9*?_][A-Za-z0-9*?._-]*|[0-9.]+/[0-9]{1,2}|[0-9A-Fa-f:]+(/[0-9]{1,3})?|\[[0-9A-Fa-f:]+\](/[0-9]{1,3})?)$`)
	keptOption  = regexp.MustCompile(`^(no_subtree_check|subtree_check|secure|insecure|crossmnt|nohide|hide|no_all_squash|wdelay|no_wdelay|anonuid=[0-9]+|anongid=[0-9]+|fsid=([0-9]+|root|[0-9a-fA-F-]{36})|sec=(sys|krb5|krb5i|krb5p)(:(sys|krb5|krb5i|krb5p))*)$`)
)

// ValidHost reports whether h is a client byonas writes. Never one that
// starts with -: exportfs reads that as default options for the line.
func ValidHost(h string) bool { return len(h) <= 255 && hostPattern.MatchString(h) }

// parseClient reads "host(opt,opt)" or "host". ok is false for a client
// byonas would not write back as it was.
func parseClient(tok string) (c Client, ok bool) {
	host, opts, hasOpts := strings.Cut(tok, "(")
	if hasOpts && !strings.HasSuffix(opts, ")") || host == "" {
		return c, false
	}
	c = Client{Host: host, Access: "ro", Writes: "sync", Squash: "root_squash", Other: []string{}}
	if !ValidHost(host) {
		return c, false
	}
	if !hasOpts {
		return c, true
	}
	for o := range strings.SplitSeq(strings.TrimSuffix(opts, ")"), ",") {
		switch o {
		case "rw", "ro":
			c.Access = o
		case "sync", "async":
			c.Writes = o
		case "root_squash", "no_root_squash", "all_squash":
			c.Squash = o
		default:
			if !keptOption.MatchString(o) {
				return c, false
			}
			c.Other = append(c.Other, o)
		}
	}
	return c, true
}

// format writes a client the way byonas writes them: what differs from the
// defaults is still named, so the line reads the same to anyone.
func (c Client) format() string {
	opts := append([]string{c.Access, c.Writes, c.Squash}, c.Other...)
	if !slices.Contains(c.Other, "subtree_check") && !slices.Contains(c.Other, "no_subtree_check") {
		opts = append(opts, "no_subtree_check") // the default; exportfs warns without it
	}
	return c.Host + "(" + strings.Join(opts, ",") + ")"
}

// formatLine writes an export as one line of /etc/exports.
func formatLine(path string, clients []Client) string {
	p := path
	if strings.ContainsAny(p, " \t") {
		p = `"` + p + `"`
	}
	parts := []string{p}
	for _, c := range clients {
		parts = append(parts, c.format())
	}
	return strings.Join(parts, " ")
}

// fields splits a line into its path and clients: a path may be in double
// quotes; a # outside them starts a comment.
func fields(line string) []string {
	var out []string
	var cur strings.Builder
	quoted := false
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for _, r := range line {
		switch {
		case r == '"':
			quoted = !quoted
		case r == '#' && !quoted:
			flush()
			return out
		case (r == ' ' || r == '\t') && !quoted:
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return out
}

// parse reads an exports file. Lines that are not exports (comments, blank
// lines) are not returned; they stay in the file as they are.
func parse(file string, lines []string) []entry {
	var out []entry
	for i := 0; i < len(lines); i++ {
		first := i
		text := lines[i]
		joined := false
		for strings.HasSuffix(text, `\`) && i+1 < len(lines) {
			i++
			text = strings.TrimSuffix(text, `\`) + " " + lines[i]
			joined = true
		}
		f := fields(text)
		if len(f) == 0 {
			continue
		}
		e := entry{Export: Export{Path: f[0], File: file, Line: first + 1, Clients: []Client{}, Editable: true}, first: first, last: i}
		switch {
		case !strings.HasPrefix(f[0], "/"):
			e.Editable, e.Why = false, "the path is not absolute"
		case joined:
			e.Editable, e.Why = false, "written over several lines"
		case strings.Contains(text, "#"):
			e.Editable, e.Why = false, "has a comment on the same line"
		}
		for _, tok := range f[1:] {
			c, ok := parseClient(tok)
			if !ok && e.Editable {
				e.Editable, e.Why = false, fmt.Sprintf("byonas does not know %q", tok)
			}
			e.Clients = append(e.Clients, c)
		}
		if len(f) == 1 && e.Editable {
			e.Editable, e.Why = false, "no clients"
		}
		out = append(out, e)
	}
	return out
}
