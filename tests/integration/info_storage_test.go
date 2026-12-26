//go:build integration

package integration

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsitools/internal/tiff"
)

type storageLevel struct {
	Index       int    `json:"index"`
	Tiles       int    `json:"tiles"`
	StoredTiles *int   `json:"stored_tiles"`
	StoredBytes *int64 `json:"stored_bytes"`
	EmptyTiles  int    `json:"empty_tiles"`
}

func infoLevels(t *testing.T, bin, path string) []storageLevel {
	t.Helper()
	out, err := exec.Command(bin, "info", "--json", path).Output()
	if err != nil {
		t.Fatalf("info --json %s: %v", path, err)
	}
	var r struct {
		Levels []storageLevel `json:"levels"`
	}
	if err := json.Unmarshal(out, &r); err != nil {
		t.Fatal(err)
	}
	return r.Levels
}

// tableStorage is what a TIFF tile table stores: distinct (offset, count)
// pairs with a byte count, their bytes, and the zero-length cells.
func tableStorage(tb tiff.TileTable) (stored int, bytes int64, empty int) {
	seen := map[[2]uint64]bool{}
	for i, n := range tb.Counts {
		if n == 0 {
			empty++
			continue
		}
		k := [2]uint64{tb.Offsets[i], n}
		if !seen[k] {
			seen[k] = true
			bytes += int64(n)
		}
	}
	return len(seen), bytes, empty
}

// TestInfoLevelStorage: info --json's per-level tile counts and stored
// bytes match the TIFF tile tables read independently (internal/tiff),
// shared tiles counting once; a sparse DICOM's left-out frames are empty
// tiles; a format whose reader builds its tiles (NDPI) reports no stored
// tiles.
func TestInfoLevelStorage(t *testing.T) {
	bin := buildOnce(t)
	td := testdir(t)
	small := filepath.Join(td, "svs/CMU-1-Small-Region.svs")
	if _, err := os.Stat(small); err != nil {
		t.Skip("CMU-1-Small-Region.svs missing")
	}
	dir := t.TempDir()
	sparse := filepath.Join(dir, "sparse.svs")
	if out, err := runCLI(bin, "sparsify", "-o", sparse, small); err != nil {
		t.Fatalf("sparsify: %v\n%s", err, out)
	}

	for _, path := range []string{small, filepath.Join(td, "svs/590_crop_jpeg70_imagescope.svs"), sparse} {
		t.Run(filepath.Base(path), func(t *testing.T) {
			if _, err := os.Stat(path); err != nil {
				t.Skip("fixture missing")
			}
			levels := infoLevels(t, bin, path)
			tables, err := tiff.ReadTileTables(path)
			if err != nil {
				t.Fatal(err)
			}
			// An SVS's pyramid levels are its tiled IFDs, in order; the
			// thumbnail, label and macro are stripped.
			if len(tables) < len(levels) {
				t.Fatalf("%d tiled IFDs, %d levels", len(tables), len(levels))
			}
			for i, l := range levels {
				stored, bytes, empty := tableStorage(tables[i])
				if l.Tiles != len(tables[i].Counts) || l.StoredTiles == nil || l.StoredBytes == nil ||
					*l.StoredTiles != stored || *l.StoredBytes != bytes || l.EmptyTiles != empty {
					t.Errorf("L%d: info %+v (stored %v, bytes %v); table: %d cells, %d stored, %d bytes, %d empty",
						i, l, deref(l.StoredTiles), deref(l.StoredBytes), len(tables[i].Counts), stored, bytes, empty)
				}
			}
			if path == sparse && *levels[0].StoredTiles >= levels[0].Tiles {
				t.Errorf("sparsified L0 stores %d tiles for %d cells: no sharing seen", *levels[0].StoredTiles, levels[0].Tiles)
			}
		})
	}

	t.Run("sparse dicom", func(t *testing.T) {
		out := filepath.Join(dir, "sparse-dicom")
		if o, err := runCLI(bin, "sparsify", "--to", "dicom", "-o", out, small); err != nil {
			t.Fatalf("sparsify --to dicom: %v\n%s", err, o)
		}
		l0 := infoLevels(t, bin, out)[0]
		if l0.StoredTiles == nil || l0.EmptyTiles == 0 || *l0.StoredTiles+l0.EmptyTiles != l0.Tiles {
			t.Errorf("L0 %+v: want stored + empty = cells, some empty", l0)
		}
	})

	t.Run("ndpi", func(t *testing.T) {
		p := filepath.Join(td, "ndpi/CMU-1.ndpi")
		if _, err := os.Stat(p); err != nil {
			t.Skip("CMU-1.ndpi missing")
		}
		for _, l := range infoLevels(t, bin, p) {
			if l.StoredTiles != nil || l.StoredBytes != nil || l.Tiles == 0 {
				t.Errorf("L%d %+v: NDPI tiles are built by the reader; want no stored figures", l.Index, l)
			}
		}
	})
}

func deref[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}
