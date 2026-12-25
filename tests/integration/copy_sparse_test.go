//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCopyKeepsSparseTiles: a plain convert of a sparsified slide keeps what
// sparsify saved. A sparsified SVS's shared blank tile stays one stored copy
// (the output is no larger than the source), and a sparsified DICOM's
// missing tiles survive into every target: as TILED_SPARSE gaps in DICOM, as
// a shared white blank (what a missing tile reads as) in the TIFF family.
// COG-WSI writes those tiles into every slot instead, keeping its tiles in
// BLOCK_ORDER (wsitools#178). Each copy decodes to its source's pixels.
func TestCopyKeepsSparseTiles(t *testing.T) {
	bin := buildOnce(t)
	in := filepath.Join(testdir(t), "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(in); err != nil {
		t.Skipf("fixture missing: %v", err)
	}
	dir := t.TempDir()
	for _, from := range []string{"svs", "dicom"} {
		sparse := filepath.Join(dir, "sparse."+from)
		if out, err := runCLI(bin, "sparsify", "--to", from, "-o", sparse, in); err != nil {
			t.Fatalf("sparsify --to %s: %v\n%s", from, err, out)
		}
		want := pixelHash(t, bin, sparse)
		srcSize := treeSize(t, sparse)
		for _, to := range []string{"svs", "tiff", "ome-tiff", "cog-wsi", "dicom"} {
			t.Run(from+" to "+to, func(t *testing.T) {
				out := filepath.Join(t.TempDir(), "copy."+to)
				if o, err := runCLI(bin, "convert", "--to", to, "-o", out, sparse); err != nil {
					t.Fatalf("convert: %v\n%s", err, o)
				}
				if got := pixelHash(t, bin, out); got != want {
					t.Errorf("pixel hash %s, source %s", got, want)
				}
				// Same container family: the copy stores each tile once, as
				// the source does (a few KB of metadata either way).
				if from == "svs" && to != "dicom" && to != "cog-wsi" {
					if got := treeSize(t, out); got > srcSize+16<<10 {
						t.Errorf("copy is %d bytes, source %d: shared tiles were duplicated", got, srcSize)
					}
				}
				o, err := runCLI(bin, "validate", out)
				if err != nil && !strings.Contains(o, "OK") {
					t.Errorf("validate: %v\n%s", err, o)
				}
				if strings.Contains(o, "block-order-mismatch") {
					t.Errorf("tiles out of BLOCK_ORDER:\n%s", o)
				}
			})
		}
	}
}

// treeSize is the bytes in a file, or in every file under a directory (a
// DICOM output).
func treeSize(t *testing.T, p string) int64 {
	t.Helper()
	var n int64
	err := filepath.Walk(p, func(_ string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			n += fi.Size()
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}
