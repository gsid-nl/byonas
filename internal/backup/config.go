package backup

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

// marker starts the first line of a default file byonas wrote.
const marker = "# Written by byonas"

// serverConfig is what byonas reads of /etc/default/restic-rest-server.
type serverConfig struct {
	Dir    string // BACKUP_DIR; "" means rest-server does not start
	Listen string // LISTEN
	Byonas bool   // byonas wrote the file
}

// Port is the TCP port in Listen, 0 when it is not one (a unix socket).
func (c serverConfig) Port() int {
	i := strings.LastIndex(c.Listen, ":")
	if i < 0 {
		return 0
	}
	p, err := strconv.Atoi(c.Listen[i+1:])
	if err != nil {
		return 0
	}
	return p
}

// readConfig reads the systemd environment file of restic-rest-server: KEY =
// value lines, values maybe quoted, a backslash at the end of a line
// continuing it. A missing file is a server that is not set up.
func readConfig(file string) (serverConfig, error) {
	b, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return serverConfig{}, nil
	}
	if err != nil {
		return serverConfig{}, err
	}
	c := serverConfig{Byonas: bytes.HasPrefix(b, []byte(marker))}
	var line string
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		l := sc.Text()
		if strings.HasSuffix(l, `\`) {
			line += strings.TrimSuffix(l, `\`) + " "
			continue
		}
		line += l
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		line = ""
		if !ok || strings.HasPrefix(strings.TrimSpace(k), "#") {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		switch strings.TrimSpace(k) {
		case "BACKUP_DIR":
			c.Dir = strings.TrimSpace(v)
		case "LISTEN":
			c.Listen = strings.TrimSpace(v)
		}
	}
	return c, sc.Err()
}

// configText is the default file byonas writes: append-only, so a machine
// can add backups but never remove or change them; private repositories,
// so a machine only reaches its own; TLS with the copy of byonas's
// certificate in tlsDir.
func configText(dir, htpasswd, tlsDir string, port int) string {
	args := []string{
		"--htpasswd-file " + htpasswd,
		"--append-only",
		"--private-repos",
		"--tls",
		"--tls-cert " + filepath.Join(tlsDir, "cert.pem"),
		"--tls-key " + filepath.Join(tlsDir, "key.pem"),
	}
	return marker + " (Backups). byonas sets these when backups are set up, and\n" +
		"# writes the whole file again then: a change made here by hand does not last.\n" +
		"LISTEN=:" + strconv.Itoa(port) + "\n" +
		"BACKUP_DIR=" + dir + "\n" +
		`ARGS="` + strings.Join(args, " ") + `"` + "\n"
}

// machineName is the name of a machine that backs up to the NAS: its account
// in users.htpasswd and the folder of its repository.
var machineName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// CheckName refuses a machine name byonas would not make.
func CheckName(name string) error {
	if !machineName.MatchString(name) {
		return fmt.Errorf("a machine name is 1 to 32 lowercase letters, digits and dashes, starting with a letter or digit")
	}
	return nil
}

// readUsers returns the account names in a htpasswd file, in order.
func readUsers(file string) ([]string, error) {
	b, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var users []string
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		if u, _, ok := strings.Cut(l, ":"); ok {
			users = append(users, u)
		}
	}
	return users, nil
}

// setUser adds user with password to the htpasswd file in data, or takes it
// out when password is "". Every other line stays as it was.
func setUser(data []byte, user, password string) ([]byte, error) {
	var out []string
	for _, l := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		if u, _, ok := strings.Cut(strings.TrimSpace(l), ":"); ok && u == user {
			continue
		}
		if l != "" || len(out) > 0 {
			out = append(out, l)
		}
	}
	if password != "" {
		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			return nil, err
		}
		// $2y$ as htpasswd -B writes it; the hash is the same.
		out = append(out, user+":$2y$"+strings.TrimPrefix(string(hash), "$2a$"))
	}
	if len(out) == 0 {
		return nil, nil
	}
	return []byte(strings.Join(out, "\n") + "\n"), nil
}
