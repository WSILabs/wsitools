//go:build integration

package integration

import (
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
)

// TestRegionMaxSize: region --max-size writes a preview no larger than N on
// its long side, with the slide's aspect ratio, for every format, including
// a single-level slide and one with no embedded thumbnail.
func TestRegionMaxSize(t *testing.T) {
	bin := buildOnce(t)
	td := testdir(t)
	for _, f := range []string{
		"svs/CMU-1-Small-Region.svs",
		"svs/590_crop_none_imagescope.tif", // a single level
		"svs/239551.svs",
		"ndpi/CMU-1.ndpi",
		"cog-wsi/CMU-1-Small-Region_cog-wsi.tiff",
		"ome-tiff/CMU-1-Small-Region.ome.tiff",
		"dicom/3DHISTECH-JP2K",
		"dicom/3DHISTECH-ZSTACK-crop",
	} {
		f := f
		t.Run(f, func(t *testing.T) {
			src := filepath.Join(td, f)
			if _, err := os.Stat(src); err != nil {
				t.Skip("fixture missing")
			}
			s, err := wsireader.OpenFile(src)
			if err != nil {
				t.Fatal(err)
			}
			pyr, _ := s.Pyramid(0)
			l0 := pyr.Size()
			s.Close()
			out := filepath.Join(t.TempDir(), "p.png")
			if o, err := exec.Command(bin, "region", "--max-size", "512", "-o", out, src).CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, o)
			}
			w, h := pngSize(t, out)
			long, wantLong := max(w, h), min(512, max(l0.W, l0.H))
			if long != wantLong {
				t.Errorf("%dx%d preview of %dx%d: long side %d, want %d", w, h, l0.W, l0.H, long, wantLong)
			}
			// Same aspect ratio, to within a pixel of rounding.
			if d := float64(w)*float64(l0.H) - float64(h)*float64(l0.W); d*d > float64(max(l0.W, l0.H))*float64(max(l0.W, l0.H)) {
				t.Errorf("%dx%d preview of %dx%d: aspect ratio differs", w, h, l0.W, l0.H)
			}
		})
	}
}

// TestRegionMaxSizeOptions: a rectangle, rgba, no upscaling, and --level
// excluded.
func TestRegionMaxSizeOptions(t *testing.T) {
	bin := buildOnce(t)
	src := filepath.Join(testdir(t), "svs", "CMU-1-Small-Region.svs")
	dir := t.TempDir()
	run := func(args ...string) error {
		return exec.Command(bin, append(append([]string{"region"}, args...), src)...).Run()
	}
	out := filepath.Join(dir, "r.png")
	if err := run("--max-size", "300", "--rect", "100,100,800,400", "--format", "rgba", "-o", out); err != nil {
		t.Fatal(err)
	}
	if w, h := pngSize(t, out); w != 300 || h != 150 {
		t.Errorf("rect preview %dx%d, want 300x150", w, h)
	}
	small := filepath.Join(dir, "s.png")
	if err := run("--max-size", "5000", "--rect", "0,0,640,480", "-o", small); err != nil {
		t.Fatal(err)
	}
	if w, h := pngSize(t, small); w != 640 || h != 480 {
		t.Errorf("max-size above the region: %dx%d, want 640x480 (no upscaling)", w, h)
	}
	if run("--max-size", "300", "--level", "0", "-o", filepath.Join(dir, "x.png")) == nil {
		t.Error("--max-size with --level accepted")
	}
	if run("-o", filepath.Join(dir, "y.png")) == nil {
		t.Error("neither --level nor --max-size accepted")
	}
}

func pngSize(t *testing.T, path string) (int, int) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cfg, err := png.DecodeConfig(f)
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Width, cfg.Height
}
