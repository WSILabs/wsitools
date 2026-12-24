//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/sparsify"
	"github.com/wsilabs/wsitools/internal/tileverify"
)

// TestSparsifyWrites sparsifies a slide into each container and checks the
// output: every slot holds its source tile, or for a dropped tile the level's
// blank tile (the TIFF family) or nothing (DICOM, IFE), as the plan says; the
// report matches the dry run's; the output validates and records its
// provenance, which info shows.
func TestSparsifyWrites(t *testing.T) {
	bin := buildOnce(t)
	td := testdir(t)
	for _, c := range []struct {
		name, fixture, to, ext string
		// ife converts the fixture to IFE first (there is no IFE fixture
		// in CI): IFE copies only 256-pixel JPEG or AVIF tiles.
		ife bool
		// rect is --rect, or "".
		rect string
	}{
		{"svs", "svs/CMU-1-Small-Region.svs", "", ".svs", false, ""},
		{"svs to tiff", "svs/CMU-1-Small-Region.svs", "tiff", ".tiff", false, ""},
		{"svs to ome-tiff", "svs/CMU-1-Small-Region.svs", "ome-tiff", ".ome.tiff", false, ""},
		{"svs to cog-wsi", "svs/CMU-1-Small-Region.svs", "cog-wsi", ".tiff", false, ""},
		{"lzw svs", "svs/590_crop_lzw_imagescope.tif", "", ".svs", false, ""},
		{"lzw to tiff", "svs/590_crop_lzw_imagescope.tif", "tiff", ".tiff", false, ""},
		{"uncompressed to cog-wsi", "svs/590_crop_none_imagescope.tif", "cog-wsi", ".tiff", false, ""},
		{"cog-wsi", "cog-wsi/CMU-1-Small-Region_cog-wsi.tiff", "", ".tiff", false, ""},
		{"ome-tiff", "ome-tiff/CMU-1-Small-Region.ome.tiff", "", ".ome.tiff", false, ""},
		{"svs to dicom", "svs/CMU-1-Small-Region.svs", "dicom", "", false, ""},
		{"jpeg 2000 svs to dicom", "svs/590_crop_jp2k_imagescope.svs", "dicom", "", false, ""},
		{"dicom", "dicom/scan_621_grundium_dicom", "", "", false, ""},
		{"ife", "svs/CMU-1-Small-Region.svs", "", ".iris", true, ""},
		{"rect", "svs/CMU-1-Small-Region.svs", "", ".svs", false, "500,700,1000,1000"},
		{"rect to ome-tiff", "svs/CMU-1-Small-Region.svs", "ome-tiff", ".ome.tiff", false, "500,700,1000,1000"},
		{"rect to dicom", "svs/CMU-1-Small-Region.svs", "dicom", "", false, "500,700,1000,1000"},
		{"rect dicom pyramid", "dicom/scan_621_grundium_dicom", "", "", false, "12000,12000,8000,8000"},
		{"rect dicom pyramid to svs", "dicom/scan_621_grundium_dicom", "svs", ".svs", false, "12000,12000,8000,8000"},
		{"rect ife", "svs/CMU-1-Small-Region.svs", "", ".iris", true, "500,700,1000,1000"},
		{"rect ife whole", "svs/CMU-1-Small-Region.svs", "", ".iris", true, "0,0,2220,2967"},
		// The smaller levels are rebuilt in LZW for a TIFF, in JPEG for an SVS.
		{"rect lzw to tiff", "svs/590_crop_lzw_imagescope.tif", "tiff", ".tiff", false, "100,100,600,600"},
		{"rect lzw", "svs/590_crop_lzw_imagescope.tif", "", ".svs", false, "100,100,600,600"},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := filepath.Join(td, c.fixture)
			if _, err := os.Stat(src); err != nil {
				t.Skipf("%s: fixture missing", c.fixture)
			}
			if c.ife {
				conv := filepath.Join(t.TempDir(), "source.iris")
				if b, err := exec.Command(bin, "convert", "--to", "ife", "-o", conv, src).CombinedOutput(); err != nil {
					t.Fatalf("convert --to ife: %v\n%s", err, b)
				}
				src = conv
			}
			out := filepath.Join(t.TempDir(), "sparse"+c.ext)
			args := []string{"sparsify", "--json", "-o", out}
			if c.to != "" {
				args = append(args, "--to", c.to)
			}
			if c.rect != "" {
				args = append(args, "--rect", c.rect)
			}
			dry, err := exec.Command(bin, append(append(append([]string{}, args...), "--dry-run"), src)...).Output()
			if err != nil {
				t.Fatalf("dry run: %v", err)
			}
			cmd := exec.Command(bin, append(args, src)...)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			real, err := cmd.Output()
			if err != nil {
				t.Fatalf("sparsify: %v\n%s", err, stderr.String())
			}

			var d, r map[string]any
			if err := json.Unmarshal(dry, &d); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(real, &r); err != nil {
				t.Fatal(err)
			}
			prov, _ := r["provenance"].(string)
			if r["dry_run"] != false || prov == "" || r["output_bytes"] == nil {
				t.Errorf("real run's report: dry_run %v, provenance %q, output_bytes %v", r["dry_run"], prov, r["output_bytes"])
			}
			for _, k := range []string{"dry_run", "provenance", "output_bytes"} {
				delete(d, k)
				delete(r, k)
			}
			dj, _ := json.Marshal(d)
			rj, _ := json.Marshal(r)
			if !bytes.Equal(dj, rj) {
				t.Errorf("the dry run's report differs from the real run's:\n%s\n%s", dj, rj)
			}
			var rep sparsifyReport
			if err := json.Unmarshal(real, &rep); err != nil {
				t.Fatal(err)
			}

			ss, err := wsireader.OpenFile(src)
			if err != nil {
				t.Fatal(err)
			}
			defer ss.Close()
			os_, err := wsireader.OpenFile(out)
			if err != nil {
				t.Fatalf("open output: %v", err)
			}
			defer os_.Close()
			window := checkCrop(t, ss, os_, c.rect, rep, prov)
			v, err := tileverify.Verify(context.Background(), ss, os_, tileverify.Options{Window: window})
			if err != nil {
				t.Fatal(err)
			}
			if !v.OK() {
				t.Fatalf("output slots differ from the source: %+v", v.Levels)
			}
			dropped := 0
			for i, l := range v.Levels {
				rl := rep.Levels[i]
				n := l.Counts[tileverify.Copied] + l.Counts[tileverify.Reframed] + l.Counts[tileverify.Blank] + l.Counts[tileverify.Empty]
				switch blank, empty := l.Counts[tileverify.Blank], l.Counts[tileverify.Empty]; {
				case n != rl.Kept+rl.Dropped:
					t.Errorf("level %d: %v; planned %d kept, %d dropped", i, l.Counts, rl.Kept, rl.Dropped)
				case rep.Storage == "shared" && (empty > 0 || blank > rl.Dropped || n-blank < rl.Kept):
					// A dropped tile whose source was already flat reads as a copy.
					t.Errorf("level %d: %v; planned %d kept, %d dropped as blank tiles", i, l.Counts, rl.Kept, rl.Dropped)
				case rep.Storage == "empty" && (blank > 0 || empty < rl.Dropped):
					// A kept tile the source already leaves out is empty too.
					t.Errorf("level %d: %v; planned %d kept, %d left out", i, l.Counts, rl.Kept, rl.Dropped)
				}
				for _, col := range l.Colors {
					for k := range 3 {
						if d := int(col[k]) - int(v.Background[k]); d < -2 || d > 2 {
							t.Errorf("level %d: blank color %v, background %v", i, col, v.Background)
						}
					}
				}
				dropped += rl.Dropped
			}
			if dropped == 0 {
				t.Error("nothing dropped: the test doesn't exercise blank tiles")
			}
			if window != nil {
				checkRebuilt(t, os_, rep)
			}

			if err := exec.Command(bin, "validate", out).Run(); err != nil {
				t.Errorf("validate: %v", err)
			}
			ij, err := exec.Command(bin, "info", "--json", out).Output()
			if err != nil {
				t.Fatal(err)
			}
			var info struct {
				Metadata struct {
					Sparsified string `json:"sparsified"`
				} `json:"metadata"`
			}
			if err := json.Unmarshal(ij, &info); err != nil {
				t.Fatal(err)
			}
			if info.Metadata.Sparsified != prov {
				t.Errorf("info reports %q, sparsify recorded %q", info.Metadata.Sparsified, prov)
			}
		})
	}
}

// checkCrop checks a --rect run's report and output against sparsify.Snap
// and returns the window the output was cut to, or nil when it wasn't cut.
func checkCrop(t *testing.T, src, out *wsireader.Slide, rect string, rep sparsifyReport, prov string) *sparsify.Window {
	t.Helper()
	if rect == "" {
		if rep.Crop != nil || strings.Contains(prov, "rect=") {
			t.Errorf("no --rect, but crop %+v, provenance %q", rep.Crop, prov)
		}
		return nil
	}
	var x, y, w, h int
	if _, err := fmt.Sscanf(rect, "%d,%d,%d,%d", &x, &y, &w, &h); err != nil {
		t.Fatal(err)
	}
	win, err := sparsify.Snap(src.Default(), wsireader.Region{Origin: wsireader.Point{X: x, Y: y}, Size: wsireader.Size{W: w, H: h}})
	if err != nil {
		t.Fatal(err)
	}
	c := rep.Crop
	r := win.Rect
	want := planRect{r.Origin.X, r.Origin.Y, r.Size.W, r.Size.H}
	if c == nil || c.Requested != (planRect{x, y, w, h}) || c.Rect != want || c.Whole != win.Whole(src.Default()) {
		t.Fatalf("crop %+v; want requested %v, rect %v, whole %v", c, rect, want, win.Whole(src.Default()))
	}
	if c.Whole {
		if strings.Contains(prov, "rect=") {
			t.Errorf("uncropped, but the provenance has a rect: %q", prov)
		}
		return nil
	}
	if !strings.Contains(prov, fmt.Sprintf("rect=%d,%d,%d,%d", r.Origin.X, r.Origin.Y, r.Size.W, r.Size.H)) {
		t.Errorf("provenance %q doesn't record the crop", prov)
	}
	ol := out.Default().Levels
	if len(ol) != len(win.Levels) {
		t.Fatalf("the output has %d levels, the crop %d", len(ol), len(win.Levels))
	}
	for i, wl := range win.Levels {
		if ol[i].Size != wl.Size || ol[i].TileSize != wl.TileSize {
			t.Errorf("output level %d is %v in %v tiles, the crop's %v in %v", i, ol[i].Size, ol[i].TileSize, wl.Size, wl.TileSize)
		}
	}
	if (c.RebuiltCodec != "") != (len(win.Levels) > 1) {
		t.Errorf("rebuilt codec %q with %d levels", c.RebuiltCodec, len(win.Levels))
	}
	return win
}

// checkRebuilt checks a crop's rebuilt levels, which tileverify can't pair
// with the source: each holds at least its planned dropped tiles as one
// shared tile (the TIFF family) or no tile (DICOM, IFE), and every other
// tile decodes.
func checkRebuilt(t *testing.T, out *wsireader.Slide, rep sparsifyReport) {
	t.Helper()
	ls := out.Default().Levels
	for i := 1; i < len(ls); i++ {
		l, rl := &ls[i], rep.Levels[i]
		empty, same := 0, map[string]int{}
		for y := range l.Grid.H {
			for x := range l.Grid.W {
				b, err := l.Tile(x, y)
				if errors.Is(err, wsireader.ErrSparseTile) {
					empty++
					continue
				}
				if err != nil {
					t.Fatalf("level %d tile %d,%d: %v", i, x, y, err)
				}
				if _, err := l.DecodedTile(x, y); err != nil {
					t.Fatalf("level %d tile %d,%d: decode: %v", i, x, y, err)
				}
				same[string(b)]++
			}
		}
		most := 0
		for _, n := range same {
			most = max(most, n)
		}
		if rep.Storage == "empty" && empty < rl.Dropped || rep.Storage == "shared" && rl.Dropped > 0 && most < rl.Dropped {
			t.Errorf("level %d: %d empty, %d alike; planned %d dropped (%s)", i, empty, most, rl.Dropped, rep.Storage)
		}
	}
}
