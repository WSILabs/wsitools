//go:build integration

package integration

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestHash_FileMode(t *testing.T) {
	td := testdir(t)
	src := filepath.Join(td, "svs", "CMU-1-Small-Region.svs")
	bin := buildOnce(t)

	out, err := exec.Command(bin, "hash", src).CombinedOutput()
	if err != nil {
		t.Fatalf("hash: %v\n%s", err, out)
	}
	got := strings.TrimSpace(string(out))
	// Compute expected file hash directly.
	want := computeFileHash(t, src)
	if !strings.HasPrefix(got, "sha256:") {
		t.Errorf("expected sha256: prefix, got: %q", got)
	}
	if !strings.Contains(got, want) {
		t.Errorf("expected hash %s in output, got: %q", want, got)
	}
}

func TestHash_PixelMode_Deterministic(t *testing.T) {
	td := testdir(t)
	src := filepath.Join(td, "svs", "CMU-1-Small-Region.svs")
	bin := buildOnce(t)

	out1, err := exec.Command(bin, "hash", "--mode", "pixel", src).CombinedOutput()
	if err != nil {
		t.Fatalf("hash --mode pixel: %v\n%s", err, out1)
	}
	out2, err := exec.Command(bin, "hash", "--mode", "pixel", src).CombinedOutput()
	if err != nil {
		t.Fatalf("hash --mode pixel (run 2): %v\n%s", err, out2)
	}
	if string(out1) != string(out2) {
		t.Errorf("pixel hash not deterministic across runs:\nrun 1: %s\nrun 2: %s",
			out1, out2)
	}
	if !strings.HasPrefix(strings.TrimSpace(string(out1)), "sha256-pixel-v2:") {
		t.Errorf("expected sha256-pixel-v2: prefix, got: %q", out1)
	}
}

func TestHash_JSON(t *testing.T) {
	td := testdir(t)
	src := filepath.Join(td, "svs", "CMU-1-Small-Region.svs")
	bin := buildOnce(t)

	out, err := exec.Command(bin, "hash", "--json", src).CombinedOutput()
	if err != nil {
		t.Fatalf("hash --json: %v\n%s", err, out)
	}
	var got struct {
		Algorithm string `json:"algorithm"`
		Mode      string `json:"mode"`
		Hex       string `json:"hex"`
		Path      string `json:"path"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}
	if got.Algorithm != "sha256" || got.Mode != "file" {
		t.Errorf("got %+v, want algorithm=sha256 mode=file", got)
	}
	if len(got.Hex) != 64 {
		t.Errorf("hex length = %d, want 64", len(got.Hex))
	}
}

func computeFileHash(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		t.Fatalf("hash file: %v", err)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// TestHash_PixelEqualsVisibleImage (wsitools#68): hash --mode pixel is the
// SHA-256 of the visible L0 image as tight rows, top to bottom, so it must equal
// the round-trip matrix's whole-L0 region-decode pin for every fixture,
// whatever the format, tile size or edge-tile padding.
func TestHash_PixelEqualsVisibleImage(t *testing.T) {
	root := testdir(t)
	bin := buildOnce(t)
	for rel, want := range rtSourcePixels {
		rel, want := rel, want
		t.Run(rel, func(t *testing.T) {
			p := filepath.Join(root, filepath.FromSlash(rel))
			if _, err := os.Stat(p); err != nil {
				t.Skipf("fixture absent: %v", err)
			}
			out, err := exec.Command(bin, "hash", "--mode", "pixel", p).Output()
			if err != nil {
				t.Fatalf("hash --mode pixel: %v", err)
			}
			got := strings.TrimPrefix(strings.Fields(string(out))[0], "sha256-pixel-v2:")
			if got != want {
				t.Errorf("hash --mode pixel = %s, want the visible-L0 hash %s", got, want)
			}
		})
	}
}
