//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestLosslessCropMemoryGuard (wsitools#212): a lossless crop builds its
// smaller levels by streaming the region through the engine, so a whole
// slide fits a small memory limit; sparsify --rect, which still holds its
// window in memory, is refused when that won't fit, in the dry run too, and
// writes nothing.
func TestLosslessCropMemoryGuard(t *testing.T) {
	bin := buildOnce(t)
	in := filepath.Join(testdir(t), "svs/239551.svs") // 23999 x 8015: about 865 MB to hold
	if _, err := os.Stat(in); err != nil {
		t.Skip("239551.svs missing")
	}
	dir := t.TempDir()
	for _, c := range []struct {
		name, out string
		args      []string
	}{
		{"crop", "c.svs", []string{"crop", "--lossless", "--rect", "0,0,23999,8015"}},
		{"convert --rect", "c.tiff", []string{"convert", "--to", "tiff", "--lossless", "--rect", "0,0,23999,8015"}},
		{"cog-wsi", "c.cog.tiff", []string{"convert", "--to", "cog-wsi", "--lossless", "--rect", "0,0,23999,8015"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := filepath.Join(dir, c.out)
			args := append(append([]string{"--max-memory", "300MB"}, c.args...), "-o", out, in)
			if o, err := runCLI(bin, args...); err != nil {
				t.Fatalf("%v\n%s", err, o)
			}
			if o, err := runCLI(bin, "validate", out); err != nil {
				t.Errorf("validate: %v\n%s", err, o)
			}
		})
	}
	for _, c := range []struct {
		name string
		args []string
	}{
		{"sparsify --rect", []string{"sparsify", "--rect", "0,0,23999,7000"}},
		{"sparsify --rect dry run", []string{"sparsify", "--rect", "0,0,23999,7000", "--dry-run"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := filepath.Join(dir, "big.svs")
			args := append(append([]string{"--max-memory", "300MB"}, c.args...), "-o", out, in)
			o, err := runCLI(bin, args...)
			if err == nil || !strings.Contains(o, "builds its smaller levels from the whole region in memory") || !strings.Contains(o, "wsitools#212") {
				t.Errorf("%v\n%s", err, o)
			}
			if _, err := os.Stat(out); err == nil {
				t.Errorf("wrote %s", out)
			}
		})
	}
}
