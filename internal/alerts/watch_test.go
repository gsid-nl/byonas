package alerts

import (
	"context"
	"strings"
	"testing"
	"time"
)

// TestWatch: mailed once when it opens (a disk only after days), once when
// it closes, kept through a check that could not run, and a pool that
// stays near the line keeps its alert without a new mail.
func TestWatch(t *testing.T) {
	m, f, _ := setup(t)
	ctx := context.Background()
	t0 := time.Unix(1_800_000_000, 0)
	pool := Finding{Key: "pool-full:tank", Subject: "Pool tank is 91% full", Text: "Pool tank is 91% full. Make room."}
	disk := Finding{Key: "disk:X1", Subject: "Disk sda shows warnings", After: 72 * time.Hour}

	// No mail set up yet: nothing goes out, but both are kept.
	if err := m.Watch(ctx, t0, Check{Findings: []Finding{pool, disk}}); err != nil {
		t.Fatal(err)
	}
	if st, _ := m.Status(ctx); len(f.mails) != 0 || len(st.Open) != 2 || st.Open[0].Mailed {
		t.Fatalf("without mail: mails %d, open %+v", len(f.mails), st.Open)
	}
	if err := m.SetMail(MailArgs{Host: "smtp.example.com", Security: "tls", From: "a@example.com", To: "b@example.com"}); err != nil {
		t.Fatal(err)
	}
	mails := func(want ...string) {
		t.Helper()
		if len(f.mails) != len(want) {
			t.Fatalf("mails %q, want %q", f.mails, want)
		}
		for i, w := range want {
			if !strings.Contains(f.mails[i], w) {
				t.Errorf("mail %d %q has no %q", i, f.mails[i], w)
			}
		}
		f.mails = nil
	}
	m.Watch(ctx, t0.Add(time.Hour), Check{Findings: []Finding{pool, disk}, Link: "https://nas.example/alerts"})
	mails("Subject: byonas on ")
	if !strings.Contains(string(f.stdin), "Pool tank is 91% full. Make room.") || !strings.Contains(string(f.stdin), "https://nas.example/alerts") {
		t.Errorf("mail:\n%s", f.stdin)
	}
	m.Watch(ctx, t0.Add(2*time.Hour), Check{Findings: []Finding{pool, disk}})
	mails()

	// The disk check fails: its alert stays. Then the pool is at 87%:
	// held, not solved. The disk after three days is mailed.
	m.Watch(ctx, t0.Add(3*time.Hour), Check{Findings: []Finding{pool}, Unknown: []string{"disk:"}})
	hold := pool
	hold.Hold = true
	m.Watch(ctx, t0.Add(73*time.Hour), Check{Findings: []Finding{hold, disk}})
	mails("Disk sda shows warnings")

	// Both solved: two mails, nothing open.
	m.Watch(ctx, t0.Add(74*time.Hour), Check{})
	mails("solved: Pool tank is 91% full", "solved: Disk sda shows warnings")
	if st, _ := m.Status(ctx); len(st.Open) != 0 {
		t.Errorf("open after solved: %+v", st.Open)
	}

	// A disk warning that passes within days is never mailed, and a pool
	// at 87% that was not open does not open.
	m.Watch(ctx, t0.Add(80*time.Hour), Check{Findings: []Finding{disk, hold}})
	m.Watch(ctx, t0.Add(90*time.Hour), Check{})
	mails()

	// A solved mail that fails is sent the next time.
	m.Watch(ctx, t0.Add(100*time.Hour), Check{Findings: []Finding{pool}})
	mails("Pool tank")
	f.fail = "connection refused"
	if err := m.Watch(ctx, t0.Add(101*time.Hour), Check{}); err == nil {
		t.Error("a failed mail is no error")
	}
	f.fail, f.mails = "", nil
	m.Watch(ctx, t0.Add(102*time.Hour), Check{})
	mails("solved: Pool tank")
}
