//go:build integration

package integration

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// sparseLevels is info --json's per-level storage and the sparsify record.
type sparseLevels struct {
	Metadata struct {
		Sparsified string `json:"sparsified"`
	} `json:"metadata"`
	Levels []struct {
		Width       int    `json:"width"`
		Tiles       int    `json:"tiles"`
		StoredTiles *int   `json:"stored_tiles"`
		EmptyTiles  int    `json:"empty_tiles"`
		StoredBytes *int64 `json:"stored_bytes"`
	} `json:"levels"`
}

func sparseLevelsOf(t *testing.T, bin, path string) sparseLevels {
	t.Helper()
	o, err := runCLI(bin, "info", "--json", path)
	if err != nil {
		t.Fatalf("info: %v\n%s", err, o)
	}
	var s sparseLevels
	if err := json.Unmarshal([]byte(o), &s); err != nil {
		t.Fatalf("info --json: %v", err)
	}
	return s
}

// TestPyramidizeKeepsSparsity (wsitools#252): sparsify, depyramidize, then
// pyramidize gives back the sparse slide's layout: each rebuilt level
// drops the tiles over only dropped level-0 tiles, as sparsify did, stored
// as the format stores sparsify's (a shared blank tile in SVS and TIFF,
// empty in COG-WSI, DICOM and IFE), and sparsify's record, with its
// background, survives both steps. A sparse DICOM level 0 no longer fails.
// An IFE's layers are 2x apart, unlike the source's, so only its level 0 and
// that its layers drop tiles are checked.
func TestPyramidizeKeepsSparsity(t *testing.T) {
	bin := buildOnce(t)
	dir := t.TempDir()
	for _, c := range []struct{ name, in, to, ext string }{
		{"svs", "svs/CMU-1.svs", "", ".svs"},
		{"tiff", "svs/CMU-1.svs", "tiff", ".tiff"},
		{"cog-wsi", "svs/CMU-1.svs", "cog-wsi", ".tif"},
		{"dicom", "dicom/Leica-4", "", ""},
		{"ife", "svs/CMU-1.svs", "ife", ".iris"},
	} {
		t.Run(c.name, func(t *testing.T) {
			in := filepath.Join(testdir(t), c.in)
			if _, err := os.Stat(in); err != nil {
				t.Skip(c.in + " missing")
			}
			sparse := filepath.Join(dir, "sparse-"+c.name+c.ext)
			flat := filepath.Join(dir, "flat-"+c.name+c.ext)
			out := filepath.Join(dir, "pyr-"+c.name+c.ext)
			sp := []string{"sparsify", "-o", sparse, in}
			if c.to != "" {
				sp = []string{"sparsify", "--to", c.to, "-o", sparse, in}
			}
			for _, args := range [][]string{sp, {"depyramidize", "-o", flat, sparse}} {
				if o, err := runCLI(bin, args...); err != nil {
					t.Fatalf("%v: %v\n%s", args, err, o)
				}
			}
			ob, err := exec.Command(bin, "pyramidize", "--json", "-o", out, flat).Output() // stdout only: the report
			o := string(ob)
			if err != nil {
				t.Fatalf("pyramidize: %v\n%s", err, o)
			}
			var rep struct {
				Sparse *struct {
					DroppedTiles   int      `json:"dropped_tiles"`
					Background     [3]uint8 `json:"background"`
					BackgroundFrom string   `json:"background_from"`
				} `json:"sparse"`
				Levels []struct {
					Tiles        int `json:"tiles"`
					DroppedTiles int `json:"dropped_tiles"`
				} `json:"levels"`
			}
			if err := json.Unmarshal([]byte(o), &rep); err != nil {
				t.Fatalf("pyramidize --json: %v\n%s", err, o)
			}
			src, got := sparseLevelsOf(t, bin, sparse), sparseLevelsOf(t, bin, out)
			if rep.Sparse == nil || rep.Sparse.BackgroundFrom != "sparsify" || !strings.Contains(src.Metadata.Sparsified, " background=") {
				t.Fatalf("report's sparse %+v, want the background from sparsify's record (%q)", rep.Sparse, src.Metadata.Sparsified)
			}
			if got.Metadata.Sparsified != src.Metadata.Sparsified {
				t.Errorf("sparsify's record %q, the sparse slide's %q", got.Metadata.Sparsified, src.Metadata.Sparsified)
			}
			if len(rep.Levels) != len(got.Levels) {
				t.Fatalf("report has %d levels, the output %d", len(rep.Levels), len(got.Levels))
			}
			for i, l := range got.Levels {
				// What the report says each level drops is what it stores:
				// in the TIFF family, one shared blank for the dropped cells.
				dropped := rep.Levels[i].DroppedTiles
				stored := l.Tiles - dropped
				if l.EmptyTiles == 0 && dropped > 0 {
					stored++
				}
				if l.Tiles != rep.Levels[i].Tiles || l.StoredTiles == nil || *l.StoredTiles != stored {
					t.Errorf("L%d: %d tiles, %v stored; the report %d tiles, %d dropped", i, l.Tiles, l.StoredTiles, rep.Levels[i].Tiles, rep.Levels[i].DroppedTiles)
				}
				if i > 0 && i < len(got.Levels)-1 && rep.Levels[i].DroppedTiles == 0 && rep.Levels[i+1].DroppedTiles > 0 {
					t.Errorf("L%d drops nothing, but L%d does", i, i+1)
				}
			}
			if rep.Levels[1].DroppedTiles == 0 {
				t.Error("level 1 drops no tiles")
			}
			if s, g := src.Levels[0].StoredBytes, got.Levels[0].StoredBytes; s == nil || g == nil || *s != *g {
				t.Error("level 0's stored bytes differ from the sparse slide's")
			}
			if c.name != "ife" {
				if len(got.Levels) != len(src.Levels) {
					t.Fatalf("%d levels, the sparse slide %d", len(got.Levels), len(src.Levels))
				}
				for i := range src.Levels {
					s, g := src.Levels[i], got.Levels[i]
					if g.Width != s.Width || g.EmptyTiles != s.EmptyTiles || g.StoredTiles == nil || s.StoredTiles == nil || *g.StoredTiles != *s.StoredTiles {
						t.Errorf("L%d: %d wide, %v stored, %d empty; the sparse slide %d wide, %v stored, %d empty",
							i, g.Width, g.StoredTiles, g.EmptyTiles, s.Width, s.StoredTiles, s.EmptyTiles)
					}
				}
			}
			if o, err := runCLI(bin, "validate", out); err != nil {
				t.Errorf("validate: %v\n%s", err, o)
			}
		})
	}
}
