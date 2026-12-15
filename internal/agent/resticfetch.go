package agent

import (
	"archive/zip"
	"bytes"
	"compress/bzip2"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Where the system has no restic package to install (Windows, macOS), the
// agent fetches a fixed version from restic's releases on GitHub and checks
// it against the sha256 below, from that release's SHA256SUMS. A new agent
// with a new resticVersion fetches the new one when it starts.

const resticVersion = "0.20.0"

var resticBuilds = map[string]struct{ file, sha256 string }{
	"windows/amd64": {"restic_0.20.0_windows_amd64.zip", "bba9061c3dce081701ab353ec8cb73a78be73b71a538aad560f2d1067602b7fe"},
	"darwin/amd64":  {"restic_0.20.0_darwin_amd64.bz2", "21f0070ef2bc6f3da2e33c070628e3e026e5237ba5fcddb1f9e0e8cabdd809d5"},
	"darwin/arm64":  {"restic_0.20.0_darwin_arm64.bz2", "0962c515acd9fb6937a658e9d8505200f72a6a0c6a2d334c0290b8002377dfb7"},
}

// resticURL is where the builds come from; a test points it elsewhere.
var resticURL = "https://github.com/restic/restic/releases/download/v" + resticVersion + "/"

// maxRestic: no restic build is anywhere near this.
const maxRestic = 256 << 20

func resticName() string {
	if runtime.GOOS == "windows" {
		return "restic.exe"
	}
	return "restic"
}

// Restic is the restic the agent runs: on Linux the system's (apt), else
// the fixed version in dir, fetched when it is missing or another version.
func Restic(ctx context.Context, dir string) (string, error) {
	b, ok := resticBuilds[runtime.GOOS+"/"+runtime.GOARCH]
	if !ok {
		return FindRestic()
	}
	p := filepath.Join(dir, resticName())
	if resticIs(ctx, p, resticVersion) {
		return p, nil
	}
	if err := fetchRestic(ctx, b.file, b.sha256, p); err != nil {
		return "", fmt.Errorf("fetching restic %s: %w", resticVersion, err)
	}
	return p, nil
}

// resticIs says whether the restic at p runs and is version v.
func resticIs(ctx context.Context, p, v string) bool {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, p, "version").Output()
	return err == nil && strings.HasPrefix(string(out), "restic "+v+" ")
}

// fetchRestic fetches a restic release file, checks it, and puts the
// program in it at target.
func fetchRestic(ctx context.Context, file, sum, target string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, resticURL+file, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", file, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxRestic+1))
	if err != nil {
		return err
	}
	if len(data) > maxRestic {
		return fmt.Errorf("%s is too large", file)
	}
	if got := sha256.Sum256(data); hex.EncodeToString(got[:]) != sum {
		return fmt.Errorf("%s has sha256 %x, the release says %s", file, got, sum)
	}
	prog, err := unpackRestic(file, data)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	tmp := target + ".new"
	if err := os.WriteFile(tmp, prog, 0o755); err != nil {
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// unpackRestic takes the program out of a release file: a zip with one
// .exe for Windows, a bzip2 of the program for macOS.
func unpackRestic(file string, data []byte) ([]byte, error) {
	switch {
	case strings.HasSuffix(file, ".zip"):
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return nil, err
		}
		for _, f := range zr.File {
			if !strings.HasSuffix(f.Name, ".exe") || strings.Contains(f.Name, "/") {
				continue
			}
			r, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer r.Close()
			return readAllMax(r)
		}
		return nil, fmt.Errorf("%s holds no restic program", file)
	case strings.HasSuffix(file, ".bz2"):
		return readAllMax(bzip2.NewReader(bytes.NewReader(data)))
	}
	return nil, fmt.Errorf("%s: unknown kind of file", file)
}

func readAllMax(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxRestic+1))
	if err == nil && len(b) > maxRestic {
		err = errors.New("restic is too large")
	}
	return b, err
}
