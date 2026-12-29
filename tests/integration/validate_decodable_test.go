//go:build integration

package integration

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
)

// TestValidateProbesDecodability guards wsitools#43: a structurally well-formed
// file whose tiles don't decode used to report "valid", false assurance since
// region and hash fail on it. validate probe-decodes an L0 tile and fails with
// an "undecodable-tile" finding. A good slide still validates cleanly.
//
// The undecodable file was HTJ2K tiles forced into an SVS until wsireader
// v0.100.0 decoded them; it is now an SVS whose first L0 tile is zeroed, and
// the HTJ2K SVS must validate.
func TestValidateProbesDecodability(t *testing.T) {
	src := filepath.Join(testdir(t), "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(src); err != nil {
		t.Skipf("fixture missing: %s", src)
	}
	bin := buildOnce(t)
	dir := t.TempDir()

	// A tile that doesn't decode: L0 tile (0,0)'s bytes zeroed.
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	s, err := wsireader.OpenFile(src)
	if err != nil {
		t.Fatal(err)
	}
	loc, err := s.Default().Levels[0].TileLocation(0, 0)
	s.Close()
	if err != nil {
		t.Fatal(err)
	}
	clear(b[loc.Offset : loc.Offset+loc.Length])
	bad := filepath.Join(dir, "bad.svs")
	if err := os.WriteFile(bad, b, 0o644); err != nil {
		t.Fatal(err)
	}

	// validate must FAIL (exit 2) with the undecodable-tile finding.
	o, err := exec.Command(bin, "validate", bad).CombinedOutput()
	if err == nil {
		t.Fatalf("validate of an undecodable SVS unexpectedly passed:\n%s", o)
	}
	if !strings.Contains(string(o), "undecodable-tile") || !strings.Contains(string(o), "L0 tile (0,0)") {
		t.Errorf("validate output missing the undecodable-tile finding for tile (0,0):\n%s", o)
	}

	// HTJ2K tiles in an SVS (--allow-nonconformant) decode, so validate
	// passes, with wsireader's nonstandard-compression warning (v0.101.0).
	htj2k := filepath.Join(dir, "src.htj2k.cog.tiff")
	if o, err := exec.Command(bin, "convert", "--to", "cog-wsi", "--codec", "htj2k", "-f", "-o", htj2k, src).CombinedOutput(); err != nil {
		t.Fatalf("build htj2k source: %v\n%s", err, o)
	}
	nonconformant := filepath.Join(dir, "htj2k.svs")
	if o, err := exec.Command(bin, "convert", "--to", "svs", "--allow-nonconformant", "-f", "-o", nonconformant, htj2k).CombinedOutput(); err != nil {
		t.Fatalf("build htj2k-in-svs: %v\n%s", err, o)
	}
	if o, err := exec.Command(bin, "validate", nonconformant).CombinedOutput(); err != nil || strings.Contains(string(o), "undecodable-tile") ||
		!strings.Contains(string(o), "nonstandard-compression") {
		t.Errorf("validate of an HTJ2K SVS should pass with nonstandard-compression and without undecodable-tile: %v\n%s", err, o)
	}

	// A good slide still validates cleanly (no false positive).
	if o, err := exec.Command(bin, "validate", src).CombinedOutput(); err != nil {
		t.Fatalf("validate of a good slide should pass: %v\n%s", err, o)
	}
}
