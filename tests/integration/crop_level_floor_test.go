//go:build integration

package integration

import (
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
)

// TestCropLevelFloor (wsitools#277): a crop of a deep 2× pyramid stops at
// the first level that fits in one tile rather than copying the source's
// level count down to a few pixels, where ceil rounding drifts the levels'
// axis ratios apart and wsireader no longer reads the TIFF (or the BIF
// writer's intermediate) as one pyramid.
func TestCropLevelFloor(t *testing.T) {
	bin := buildOnce(t)
	src := dicomFixture(t, "3DHISTECH-JP2K") // 5 levels, 2× apart, down to 112 × 118
	dir := t.TempDir()
	for _, c := range []struct {
		to, tile string
		tilePx   int
		format   wsireader.Format
	}{
		{"tiff", "256", 256, wsireader.FormatGenericTIFF},
		{"tiff", "", 1024, wsireader.FormatGenericTIFF},
		{"bif", "", 1024, wsireader.FormatBIF},
	} {
		out := filepath.Join(dir, "crop-"+c.tile+"."+c.to)
		args := []string{"convert", "--to", c.to, "--rect", "100,100,1500,1200", "--codec", "jpeg", "-o", out}
		if c.tile != "" {
			args = append(args, "--tile-size", c.tile)
		}
		if o, err := runCLI(bin, append(args, src)...); err != nil {
			t.Errorf("%s %s: %v\n%s", c.to, c.tile, err, o)
			continue
		}
		s, err := wsireader.OpenFile(out)
		if err != nil {
			t.Errorf("%s %s: written file doesn't read back: %v", c.to, c.tile, err)
			continue
		}
		if s.Format() != c.format {
			t.Errorf("%s %s: format %s, want %s", c.to, c.tile, s.Format(), c.format)
		}
		ls := s.Default().Levels
		small := func(l wsireader.Level) bool { return min(l.Size.W, l.Size.H) <= c.tilePx }
		for i, l := range ls {
			if small(l) && i != len(ls)-1 {
				t.Errorf("%s %s: level %d (%v) fits in one %d px tile but %d more follow", c.to, c.tile, i, l.Size, c.tilePx, len(ls)-1-i)
			}
		}
		if last := ls[len(ls)-1]; !small(last) {
			t.Errorf("%s %s: the smallest level %v doesn't fit in one %d px tile", c.to, c.tile, last.Size, c.tilePx)
		}
		s.Close()
	}
}
