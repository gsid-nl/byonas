// Package statedir is where byonasd keeps what it has to remember: a folder only
// root can write. /var/lib/byonas is not that: it belongs to byonas-web, whose
// account could put a link, or a file of its own, in the place of one that
// byonasd writes or trusts.
package statedir

// Dir is there on Linux only; the backup agent shares code that names it.
const Dir = "/var/lib/byonasd"
