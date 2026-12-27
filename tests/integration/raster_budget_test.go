//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestLosslessCropMemoryGuard (wsitools#212): a lossless crop, or sparsify
// --rect, whose smaller levels would be built from a region held in memory
// larger than the run may use is refused, in the dry run too, and writes
// nothing; a small one still runs.
func TestLosslessCropMemoryGuard(t *testing.T) {
	bin := buildOnce(t)
	in := filepath.Join(testdir(t), "svs/239551.svs") // 23999 x 8015: about 865 MB to hold
	if _, err := os.Stat(in); err != nil {
		t.Skip("239551.svs missing")
	}
	dir := t.TempDir()
	for _, c := range []struct {
		name string
		args []string
	}{
		{"crop", []string{"crop", "--lossless", "--rect", "0,0,23999,8015"}},
		{"crop dry run", []string{"crop", "--lossless", "--rect", "0,0,23999,8015", "--dry-run", "--json"}},
		{"convert --rect", []string{"convert", "--to", "tiff", "--lossless", "--rect", "0,0,23999,8015"}},
		{"sparsify --rect", []string{"sparsify", "--rect", "0,0,23999,7000"}},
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
	out := filepath.Join(dir, "small.svs")
	if o, err := runCLI(bin, "--max-memory", "300MB", "crop", "--lossless", "--rect", "0,0,2400,2400", "-o", out, in); err != nil {
		t.Errorf("a small lossless crop: %v\n%s", err, o)
	}
}
