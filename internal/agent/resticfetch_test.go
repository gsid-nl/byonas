package agent

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestUnpackRestic(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("restic_0.20.0_windows_amd64.exe")
	w.Write([]byte("MZ program"))
	zw.Close()
	got, err := unpackRestic("restic_0.20.0_windows_amd64.zip", buf.Bytes())
	if err != nil || string(got) != "MZ program" {
		t.Errorf("zip: %q %v", got, err)
	}
	if _, err := unpackRestic("x.tar", nil); err == nil {
		t.Error("an unknown file is unpacked")
	}
}

// TestFetchRestic: a release file with the right sha256 lands at target; a
// wrong one changes nothing.
func TestFetchRestic(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("restic.exe")
	w.Write([]byte("MZ restic"))
	zw.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(buf.Bytes()) }))
	defer srv.Close()
	old := resticURL
	resticURL = srv.URL + "/"
	defer func() { resticURL = old }()
	target := filepath.Join(t.TempDir(), "bin", "restic.exe")
	if err := fetchRestic(context.Background(), "r.zip", "00", target); err == nil {
		t.Fatal("a wrong sha256 is taken")
	}
	if _, err := os.Stat(target); err == nil {
		t.Fatal("written despite the wrong sha256")
	}
	sum := sha256.Sum256(buf.Bytes())
	if err := fetchRestic(context.Background(), "r.zip", hex.EncodeToString(sum[:]), target); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(target); string(b) != "MZ restic" {
		t.Errorf("got %q", b)
	}
}
