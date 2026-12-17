//go:build integration

package integration

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// levelTileOrders returns each level's tile order as `info --json` measures it.
func levelTileOrders(t *testing.T, bin, path string) []string {
	t.Helper()
	out, err := exec.Command(bin, "info", "--json", path).Output()
	if err != nil {
		t.Fatalf("info --json %s: %v", path, err)
	}
	var res struct {
		Levels []struct {
			TileOrder string `json:"tile_order"`
		} `json:"levels"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatalf("unmarshal info json: %v\n%s", err, out)
	}
	var orders []string
	for _, l := range res.Levels {
		orders = append(orders, l.TileOrder)
	}
	return orders
}

// TestDICOMTileOrder (wsitools#93): --tile-order other than row-major writes
// TILED_SPARSE instances whose frames are stored in that order. wsireader
// measures the requested order on every level, validate passes, and the
// pixels match the row-major (TILED_FULL) conversion. crop into DICOM takes
// the same flag.
func TestDICOMTileOrder(t *testing.T) {
	bin := buildOnce(t)
	src := filepath.Join(testdir(t), "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(src); err != nil {
		t.Skipf("fixture missing: %v", err)
	}
	dir := t.TempDir()
	var want string
	for _, order := range []string{"row-major", "column-major", "hilbert", "morton"} {
		out := filepath.Join(dir, order)
		runWSI(t, bin, "convert", "--to", "dicom", "--tile-order", order, "-q", "-o", out, src)
		orders := levelTileOrders(t, bin, out)
		if len(orders) == 0 {
			t.Fatalf("%s: no levels", order)
		}
		for i, got := range orders {
			if got != order {
				t.Errorf("%s: level %d stored in %q order", order, i, got)
			}
		}
		if codes, code := validateCodes(t, bin, out, "--strict"); len(codes) != 0 || code != 0 {
			t.Errorf("%s: validate findings %v, exit %d; want none, 0", order, codes, code)
		}
		h := pixelHash(t, bin, out)
		if want == "" {
			want = h
		} else if h != want {
			t.Errorf("%s: pixel hash %s, row-major %s", order, h, want)
		}
	}

	crop := filepath.Join(dir, "crop-morton")
	runWSI(t, bin, "crop", "--rect", "100,100,1200,1000", "--tile-order", "morton", "-q", "-o", crop, filepath.Join(dir, "row-major"))
	// Level 0 only: the smaller levels' grids (2×2 and below) are ones where
	// Morton and row-major are the same sequence, which reads as row-major.
	if got := levelTileOrders(t, bin, crop)[0]; got != "morton" {
		t.Errorf("crop: level 0 stored in %q order", got)
	}
}
