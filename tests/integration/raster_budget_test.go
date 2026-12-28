//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"testing"
)

// TestLosslessCropMemoryGuard (wsitools#212): a lossless crop and sparsify
// --rect build their smaller levels by streaming the region through the
// engine, so a large window fits a small memory limit and writes a valid
// slide.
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
		// Not the whole slide, which sparsify keeps as it is: the window's
		// smaller levels are rebuilt (about 500 MB to hold before #212).
		{"sparsify --rect", "s.svs", []string{"sparsify", "--rect", "0,0,23999,7000"}},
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
}
