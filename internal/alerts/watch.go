package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Finding is something wrong that byonas mails about itself, because no
// other program does: a pool nearly full, snapshots that stopped, a disk
// that keeps showing warnings.
type Finding struct {
	// Key names what is wrong, the same from one check to the next:
	// "pool-full:tank". Subject and Text are the mail.
	Key     string
	Subject string
	Text    string
	// After is how long it has to stay open before it is mailed, so a
	// passing problem mails nobody.
	After time.Duration
	// Hold: not bad enough to open, but it keeps an open one open, so
	// a pool around the line does not mail every hour.
	Hold bool
}

// Check is one round of the watch: what is wrong now, and what could not
// be checked: their open alerts stay open. An Unknown entry is a key, or
// all keys that start with it when it ends in a colon ("disk:").
type Check struct {
	Findings []Finding
	Unknown  []string
	// Link is the byonas page, for the mail; empty when not known.
	Link string
}

// Open is an alert byonas watches.
type Open struct {
	Key     string `json:"key"`
	Subject string `json:"subject"`
	Since   int64  `json:"since"`
	// After: seconds it has to be open before it is mailed.
	After  int64 `json:"after"`
	Mailed bool  `json:"mailed"`
	// Solved: it closed, but the mail that says so did not go out yet.
	Solved bool `json:"solved,omitempty"`
}

type watchState struct {
	Open []Open `json:"open"`
}

func (m *Manager) readWatch() (watchState, error) {
	var st watchState
	b, err := os.ReadFile(m.WatchFile)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return st, fmt.Errorf("%s: %w", m.WatchFile, err)
	}
	return st, nil
}

func (m *Manager) writeWatch(st watchState) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.WatchFile), 0o755); err != nil {
		return err
	}
	return writeLines(m.WatchFile, []string{string(b)}, 0o644, false)
}

// Watch compares what is wrong now with what was open before: an alert
// that opened is mailed once it has been open long enough, one that closed
// is mailed as solved when its opening was mailed. Nothing is mailed twice:
// the open alerts are kept in WatchFile. Without mail set up the alerts
// are still kept, and mailed once there is mail.
func (m *Manager) Watch(ctx context.Context, now time.Time, c Check) error {
	m.watchMu.Lock()
	defer m.watchMu.Unlock()
	st, err := m.readWatch()
	if err != nil {
		return err
	}
	m.mu.Lock()
	ml, _, err := m.readMail()
	m.mu.Unlock()
	if err != nil {
		return err
	}

	found := map[string]Finding{}
	for _, f := range c.Findings {
		found[f.Key] = f
	}
	unknown := func(key string) bool {
		return slices.ContainsFunc(c.Unknown, func(p string) bool {
			return key == p || strings.HasSuffix(p, ":") && strings.HasPrefix(key, p)
		})
	}
	before, _ := json.Marshal(st)
	var keep []Open
	var errs []error
	for _, o := range st.Open {
		f, ok := found[o.Key]
		delete(found, o.Key)
		switch {
		case ok:
			// Still wrong (or wrong again before its solved mail went out).
			o.Solved, o.After = false, int64(f.After/time.Second)
		case unknown(o.Key):
		case !o.Mailed:
			continue // closed before anyone was told: nothing to say
		default:
			o.Solved = true
		}
		if o.Solved {
			if !ml.Configured() {
				keep = append(keep, o)
				continue
			}
			since := time.Unix(o.Since, 0).Format("Monday 2 January 2006 15:04")
			body := "Solved: " + o.Subject + ".\n\nIt was open since " + since + "."
			if err := m.send(ctx, ml, now, "solved: "+o.Subject, body, c.Link); err != nil {
				errs = append(errs, err)
				keep = append(keep, o)
			}
			continue
		}
		keep = append(keep, o)
	}
	for _, f := range c.Findings {
		if _, ok := found[f.Key]; ok && !f.Hold {
			keep = append(keep, Open{Key: f.Key, Subject: f.Subject, Since: now.Unix(), After: int64(f.After / time.Second)})
		}
	}
	for i := range keep {
		o := &keep[i]
		if o.Mailed || o.Solved || !ml.Configured() || now.Unix()-o.Since < o.After {
			continue
		}
		text := o.Subject + "."
		if f, ok := findingOf(c.Findings, o.Key); ok && f.Text != "" {
			text = f.Text
		}
		if err := m.send(ctx, ml, now, o.Subject, text+"\n\nbyonas mails once more when this is solved.", c.Link); err != nil {
			errs = append(errs, err)
			continue
		}
		o.Mailed = true
	}
	st.Open = keep
	if after, _ := json.Marshal(st); string(after) != string(before) {
		if err := m.writeWatch(st); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func findingOf(list []Finding, key string) (Finding, bool) {
	i := slices.IndexFunc(list, func(f Finding) bool { return f.Key == key })
	if i < 0 {
		return Finding{}, false
	}
	return list[i], true
}

// send mails root through msmtp, like zed and smartd do.
func (m *Manager) send(ctx context.Context, ml Mail, now time.Time, subject, body, link string) error {
	host, _ := os.Hostname()
	if link != "" {
		body += "\nThe alerts on " + host + ": " + link
	}
	msg := fmt.Sprintf("To: %s\r\nSubject: byonas on %s: %s\r\nDate: %s\r\nMessage-ID: <byonas-%d@%s>\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n%s\r\n",
		ml.To, host, subject, now.Format(time.RFC1123Z), time.Now().UnixNano(), host, strings.ReplaceAll(body, "\n", "\r\n"))
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if out, err := m.run(ctx, []byte(msg), "msmtp", "--", "root"); err != nil {
		return fmt.Errorf("mailing %q: %v: %s", subject, err, strings.TrimSpace(string(out)))
	}
	m.Log.Info("alert mailed", "subject", subject, "to", ml.To)
	return nil
}
