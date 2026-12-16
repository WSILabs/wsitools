//go:build integration

package integration

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// validateCodes runs `validate --json` (plus extra args) and returns the
// finding codes and the exit code.
func validateCodes(t *testing.T, bin, path string, extra ...string) ([]string, int) {
	t.Helper()
	args := append([]string{"validate", "--json"}, extra...)
	b, err := exec.Command(bin, append(args, path)...).Output()
	code := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("validate %s: %v", path, err)
	}
	var r struct {
		Findings []struct {
			Code string `json:"code"`
		} `json:"findings"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatalf("validate --json %s: %v\n%s", path, err, b)
	}
	var codes []string
	for _, f := range r.Findings {
		codes = append(codes, f.Code)
	}
	return codes, code
}

// TestValidateBlockOrder (wsitools#86): validate warns when a COG-WSI file's
// ghost area BLOCK_ORDER disagrees with the order its tiles are stored in, as
// in Hilbert/Morton files written by wsitools v0.10.0–v0.32.0, which said
// ROW_MAJOR. Files wsitools writes now declare their real order.
func TestValidateBlockOrder(t *testing.T) {
	bin := buildOnce(t)
	src := filepath.Join(testdir(t), "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(src); err != nil {
		t.Skipf("fixture missing: %v", err)
	}
	dir := t.TempDir()
	for _, order := range []string{"row-major", "column-major", "hilbert", "morton"} {
		out := filepath.Join(dir, order+".tiff")
		runWSI(t, bin, "convert", "--to", "cog-wsi", "--tile-order", order, "-q", "-f", "-o", out, src)
		if codes, code := validateCodes(t, bin, out, "--strict"); len(codes) != 0 || code != 0 {
			t.Errorf("%s: findings %v, exit %d; want none, 0", order, codes, code)
		}
	}

	// Claim ROW_MAJOR in a column-major file. "COLUMN_MAJOR" and
	// "ROW_MAJOR\nX=" are both 12 bytes, so the ghost area's size is kept;
	// readers ignore the unknown key X.
	b, err := os.ReadFile(filepath.Join(dir, "column-major.tiff"))
	if err != nil {
		t.Fatal(err)
	}
	i := bytes.Index(b, []byte("BLOCK_ORDER=COLUMN_MAJOR\n"))
	if i < 0 {
		t.Fatal("column-major output has no BLOCK_ORDER=COLUMN_MAJOR")
	}
	copy(b[i+len("BLOCK_ORDER="):], "ROW_MAJOR\nX=")
	forged := filepath.Join(dir, "forged.tiff")
	if err := os.WriteFile(forged, b, 0o644); err != nil {
		t.Fatal(err)
	}
	codes, code := validateCodes(t, bin, forged)
	if len(codes) != 1 || codes[0] != "block-order-mismatch" || code != 0 {
		t.Errorf("forged: findings %v, exit %d; want [block-order-mismatch], 0", codes, code)
	}
	if _, code := validateCodes(t, bin, forged, "--strict"); code != 2 {
		t.Errorf("forged --strict: exit %d, want 2", code)
	}
}
