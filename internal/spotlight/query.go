package spotlight

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// star stands for a * wildcard in a word read from a query: a * in a name is
// an ordinary character, and no file name holds a NUL.
const star = "\x00"

// fold is how names are compared: without case and accents, so that resume
// finds Résumé.
func fold(s string) string {
	ascii := true
	for i := 0; i < len(s) && ascii; i++ {
		ascii = s[i] < 0x80
	}
	if ascii {
		return strings.ToLower(s)
	}
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return unicode.ToLower(r)
	}, norm.NFD.String(s))
}

// where turns the query Samba makes of a Spotlight search into an SQL
// condition on entry e in folder d. Samba writes Lucene's syntax, but only a
// small part of it (es_parser.y): words, field:value, field:(type type),
// ranges as {a TO b} and [a TO b], NOT, AND, OR and brackets, with a \ in
// front of every special character that stands for itself.
func where(query string) (string, []any, error) {
	if strings.Contains(query, star) {
		return "", nil, fmt.Errorf("the query holds a NUL")
	}
	p := &parser{s: query}
	sql, err := p.or()
	if err != nil {
		return "", nil, err
	}
	if p.skip(); p.i < len(p.s) {
		return "", nil, p.bad("more after the end of the query")
	}
	return sql, p.args, nil
}

type parser struct {
	s     string
	i     int
	depth int
	args  []any
}

func (p *parser) bad(what string) error { return fmt.Errorf("%s at %d in %q", what, p.i, p.s) }

func (p *parser) skip() {
	for p.i < len(p.s) && p.s[p.i] == ' ' {
		p.i++
	}
}

// next takes the character c, after spaces.
func (p *parser) next(c byte) bool {
	p.skip()
	if p.i < len(p.s) && p.s[p.i] == c {
		p.i++
		return true
	}
	return false
}

// keyword takes AND, OR, NOT or TO, which a space follows.
func (p *parser) keyword(w string) bool {
	p.skip()
	if strings.HasPrefix(p.s[p.i:], w+" ") {
		p.i += len(w)
		return true
	}
	return false
}

func (p *parser) list(op string, part func() (string, error)) (string, error) {
	first, err := part()
	if err != nil {
		return "", err
	}
	all := []string{first}
	for p.keyword(op) {
		more, err := part()
		if err != nil {
			return "", err
		}
		all = append(all, more)
	}
	if len(all) == 1 {
		return first, nil
	}
	return "(" + strings.Join(all, " "+op+" ") + ")", nil
}

func (p *parser) or() (string, error)  { return p.list("OR", p.and) }
func (p *parser) and() (string, error) { return p.list("AND", p.one) }

func (p *parser) one() (string, error) {
	// Finder nests a few deep; SQLite stops at a depth of 1000.
	if p.depth++; p.depth > 100 {
		return "", p.bad("nested too deep")
	}
	defer func() { p.depth-- }()
	if p.keyword("NOT") {
		sql, err := p.one()
		return "(NOT " + sql + ")", err
	}
	if p.next('(') {
		sql, err := p.or()
		if err == nil && !p.next(')') {
			err = p.bad("a ) is missing")
		}
		return sql, err
	}
	w, err := p.word(" ():")
	if err != nil {
		return "", err
	}
	if p.i < len(p.s) && p.s[p.i] == ':' {
		p.i++
		return p.field(w)
	}
	return p.anywhere(w), nil
}

// word reads up to one of the characters in stop: \ makes the one after it
// ordinary, and a * without one becomes star.
func (p *parser) word(stop string) (string, error) {
	p.skip()
	var b strings.Builder
	for p.i < len(p.s) && !strings.Contains(stop, p.s[p.i:p.i+1]) {
		switch c := p.s[p.i]; {
		case c == '\\' && p.i+1 < len(p.s):
			p.i++
			b.WriteByte(p.s[p.i])
		case c == '*':
			b.WriteString(star)
		default:
			b.WriteByte(c)
		}
		p.i++
	}
	if b.Len() == 0 {
		return "", p.bad("a word is missing")
	}
	return b.String(), nil
}

func (p *parser) arg(sql string, args ...any) string {
	p.args = append(p.args, args...)
	return sql
}

// glob is a word as a pattern for SQLite's GLOB.
func glob(w string) string {
	return strings.NewReplacer(star, "*", "*", "[*]", "?", "[?]", "[", "[[]").Replace(w)
}

// anywhere is what someone types in Finder's search field: every word of it
// is somewhere in the name. A Mac looks at the beginnings of words only, which
// misses the report in jaarrapport.pdf.
func (p *parser) anywhere(w string) string {
	var all []string
	for _, part := range strings.Fields(fold(w)) {
		part = strings.Trim(part, star)
		switch {
		case part == "":
		case strings.Contains(part, star):
			all = append(all, p.arg("e.fold GLOB ?", "*"+glob(part)+"*"))
		default:
			all = append(all, p.arg("instr(e.fold, ?) > 0", part))
		}
	}
	if len(all) == 0 {
		return "1"
	}
	return "(" + strings.Join(all, " AND ") + ")"
}

func (p *parser) field(name string) (string, error) {
	switch name {
	case "file.content_type":
		return p.types()
	case "file.filesize":
		return p.numbers("e.size", func(s string) (int64, error) { return strconv.ParseInt(s, 10, 64) })
	case "file.last_modified":
		return p.numbers("e.modified", seconds)
	case "file.created":
		return p.numbers("e.created", seconds)
	}
	w, err := p.word(" ()")
	if err != nil {
		return "", err
	}
	switch name {
	case "file.filename":
		w = fold(w)
		if inner := strings.Trim(w, star); inner != "" && w == star+inner+star && !strings.Contains(inner, star) {
			return p.arg("instr(e.fold, ?) > 0", inner), nil
		}
		return p.arg("e.fold GLOB ?", glob(w)), nil
	case "path.real":
		return p.arg("d.path || '/' || e.name GLOB ?", glob(w)), nil
	}
	// The text in a file, its author and so on: not in the index.
	return "0", nil
}

func seconds(s string) (int64, error) {
	t, err := time.Parse("2006-01-02T15:04:05Z", s)
	return t.Unix(), err
}

// types reads (type type), where a type is like application/pdf or image/*.
func (p *parser) types() (string, error) {
	if !p.next('(') {
		return "", p.bad("a ( is missing")
	}
	var any []string
	var text, mail bool
	for !p.next(')') {
		t, err := p.word(" ()")
		if err != nil {
			return "", err
		}
		if strings.Contains(t, star) {
			text = text || t == "text/"+star
			any = append(any, p.arg("(e.type GLOB ? AND e.type <> '"+folderType+"')", glob(t)))
		} else {
			mail = mail || t == "message/rfc822"
			any = append(any, p.arg("e.type = ?", t))
		}
	}
	if len(any) == 0 {
		return "", p.bad("a type is missing")
	}
	// Samba's list for Finder's Document forgets word processors and
	// spreadsheets. It is the only list with both mail and text.
	if text && mail {
		any = append(any, "e.type GLOB 'application/vnd.*'")
	}
	return "(" + strings.Join(any, " OR ") + ")", nil
}

// numbers reads one value, {a TO b} without the ends or [a TO b] with them; *
// is no limit.
func (p *parser) numbers(column string, parse func(string) (int64, error)) (string, error) {
	value := func(stop string) (int64, bool, error) {
		w, err := p.word(stop)
		if err != nil || w == star {
			return 0, false, err
		}
		n, err := parse(w)
		if err != nil {
			err = p.bad("not a number or a date")
		}
		return n, true, err
	}
	above, below, end := " > ?", " < ?", byte('}')
	if !p.next('{') {
		if !p.next('[') {
			n, _, err := value(" ()")
			return p.arg(column+" = ?", n), err
		}
		above, below, end = " >= ?", " <= ?", ']'
	}
	from, low, err := value(" ")
	if err != nil {
		return "", err
	}
	if !p.keyword("TO") {
		return "", p.bad("TO is missing")
	}
	to, high, err := value(" " + string(end))
	if err != nil {
		return "", err
	}
	if !p.next(end) {
		return "", p.bad("the end of a range is missing")
	}
	all := []string{column + " IS NOT NULL"}
	if low {
		all = append(all, p.arg(column+above, from))
	}
	if high {
		all = append(all, p.arg(column+below, to))
	}
	return "(" + strings.Join(all, " AND ") + ")", nil
}
