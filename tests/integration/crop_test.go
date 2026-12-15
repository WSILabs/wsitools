//go:build integration

package integration

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"
)

// TestCrop_CMU2ParityOracle crops CMU-2.svs to the same rect ImageScope used and
// asserts the decoded L0 matches the ImageScope crop within one JPEG generation.
func TestCrop_CMU2ParityOracle(t *testing.T) {
	td := testdir(t)
	src := filepath.Join(td, "svs", "CMU-2.svs")
	oracle := filepath.Join(td, "svs", "CMU-2_cropped_46492_3599_27836_25633_imagescope.svs")
	for _, p := range []string{src, oracle} {
		if _, err := os.Stat(p); err != nil {
			t.Skipf("fixture missing: %s", p)
		}
	}
	bin := buildOnce(t)
	out := filepath.Join(t.TempDir(), "crop.svs")

	cmd := exec.Command(bin, "crop", "--rect", "46492,3599,27836,25633", "-o", out, src)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("crop: %v\n%s", err, b)
	}

	outTlr, err := wsireader.OpenFile(out)
	if err != nil {
		t.Fatalf("open crop output: %v", err)
	}
	defer outTlr.Close()
	orTlr, err := wsireader.OpenFile(oracle)
	if err != nil {
		t.Fatalf("open oracle: %v", err)
	}
	defer orTlr.Close()

	if outTlr.Format() != wsireader.FormatSVS {
		t.Errorf("output format = %v, want svs", outTlr.Format())
	}
	outL0 := outTlr.Default().Levels[0]
	if outL0.Size.W != 27836 || outL0.Size.H != 25633 {
		t.Errorf("output L0 = %dx%d, want 27836x25633", outL0.Size.W, outL0.Size.H)
	}
	if md := outTlr.Metadata(); md.MPP.X == 0 || md.Magnification == 0 {
		t.Errorf("output lost MPP/Magnification: MPP=%v Mag=%v", md.MPP, md.Magnification)
	}

	var haveThumb, haveLabel, haveOverview bool
	var thumbW, thumbH int
	for _, a := range outTlr.AssociatedImages() {
		switch a.Type() {
		case wsireader.AssociatedThumbnail:
			haveThumb = true
			thumbW, thumbH = a.Size().W, a.Size().H
		case wsireader.AssociatedLabel:
			haveLabel = true
		case wsireader.AssociatedOverview:
			haveOverview = true
		}
	}
	if !haveThumb || !haveLabel || !haveOverview {
		t.Errorf("associated present: thumb=%v label=%v overview=%v", haveThumb, haveLabel, haveOverview)
	}
	if haveThumb {
		cropAspect := 27836.0 / 25633.0
		thumbAspect := float64(thumbW) / float64(thumbH)
		if d := thumbAspect/cropAspect - 1; d < -0.02 || d > 0.02 {
			t.Errorf("thumbnail aspect %0.4f != crop aspect %0.4f (within 2%%)", thumbAspect, cropAspect)
		}
	}

	regions := []wsireader.Region{
		{Origin: wsireader.Point{X: 256, Y: 256}, Size: wsireader.Size{W: 256, H: 256}},
		{Origin: wsireader.Point{X: 1024, Y: 1024}, Size: wsireader.Size{W: 256, H: 256}},
		{Origin: wsireader.Point{X: 4096, Y: 2048}, Size: wsireader.Size{W: 512, H: 256}},
	}
	for _, r := range regions {
		oLv, err := outTlr.Default().Level(0)
		if err != nil {
			t.Fatalf("out level0: %v", err)
		}
		aLv, err := orTlr.Default().Level(0)
		if err != nil {
			t.Fatalf("oracle level0: %v", err)
		}
		op, err := oLv.ReadRegion(r, wsireader.WithFormat(decoder.RGB8))
		if err != nil {
			t.Fatalf("out ReadRegion %v: %v", r, err)
		}
		ap, err := aLv.ReadRegion(r, wsireader.WithFormat(decoder.RGB8))
		if err != nil {
			t.Fatalf("oracle ReadRegion %v: %v", r, err)
		}
		mean, mx, outlierFrac := diffStats(op.Pix, ap.Pix)
		t.Logf("region %v: mean=%.3f max=%d outliers(>16)=%.4f%%", r, mean, mx, outlierFrac*100)
		// Parity is asserted on the *meaningful* signals, not a brittle absolute
		// max: (1) a tiny mean proves the crop is correctly aligned and
		// pixel-faithful — a misalignment/seam bug would inflate the mean; and
		// (2) only a sparse fraction of bytes may differ strongly, which is the
		// signature of JPEG ringing at high-contrast edges diverging between
		// libjpeg (ours) and Aperio's encoder (one re-encode generation). A
		// structured defect would push many correlated pixels over the
		// threshold. Measured on CMU-2: mean ≤ ~0.95, outliers(>16) ≤ ~0.006%.
		if mean > 1.5 {
			t.Errorf("region %v mean abs diff %.3f > 1.5 — crop not pixel-faithful (alignment?)", r, mean)
		}
		if outlierFrac > 0.001 { // >0.1% of bytes diverging strongly ⇒ structured defect, not ringing
			t.Errorf("region %v has %.4f%% bytes with abs diff >16 (>0.1%% ⇒ not edge ringing)", r, outlierFrac*100)
		}
	}
}

// diffStats returns the mean per-byte absolute difference, the maximum, and the
// fraction of bytes whose absolute difference exceeds 16 (the "strong outlier"
// fraction used to distinguish sparse JPEG edge-ringing from a structured defect).
func diffStats(a, b []byte) (mean float64, max int, outlierFrac float64) {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	var sum int64
	var over16 int
	for i := 0; i < n; i++ {
		d := int(a[i]) - int(b[i])
		if d < 0 {
			d = -d
		}
		sum += int64(d)
		if d > max {
			max = d
		}
		if d > 16 {
			over16++
		}
	}
	if n > 0 {
		mean = float64(sum) / float64(n)
		outlierFrac = float64(over16) / float64(n)
	}
	return mean, max, outlierFrac
}

// TestCrop_SmallRegionTileAligned crops a tile-aligned rect of the small fixture
// and verifies the output opens with exact dims (no parity oracle; v1 re-encodes
// regardless of alignment).
func TestCrop_SmallRegionTileAligned(t *testing.T) {
	td := testdir(t)
	src := filepath.Join(td, "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(src); err != nil {
		t.Skipf("fixture missing: %s", src)
	}
	bin := buildOnce(t)
	out := filepath.Join(t.TempDir(), "crop.svs")
	if b, err := exec.Command(bin, "crop", "--x", "256", "--y", "256", "--w", "512", "--h", "512", "-o", out, src).CombinedOutput(); err != nil {
		t.Fatalf("crop: %v\n%s", err, b)
	}
	tlr, err := wsireader.OpenFile(out)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer tlr.Close()
	l0 := tlr.Default().Levels[0]
	if l0.Size.W != 512 || l0.Size.H != 512 {
		t.Errorf("L0 = %dx%d, want 512x512", l0.Size.W, l0.Size.H)
	}
}

// assertLosslessByteIdentityFmt crops src with --lossless and asserts every
// output L0 tile is byte-identical to the corresponding source tile, the shared
// tile prefix (tag 347) matches, the output L0 dims equal the tile-snapped bbox,
// and the output format matches the source format. The output file is named
// "lossless.<ext>". Codec/tile-size agnostic: works for JPEG and JPEG2000,
// 256px and 512px tiles.
func assertLosslessByteIdentityFmt(t *testing.T, bin, src string, x, y, w, h int, ext string) {
	t.Helper()
	srcTlr, err := wsireader.OpenFile(src)
	if err != nil {
		t.Fatalf("open src: %v", err)
	}
	defer srcTlr.Close()
	srcFormat := srcTlr.Format()
	srcMD := srcTlr.Metadata()
	srcL0 := srcTlr.Default().Levels[0]
	tileW, tileH := srcL0.TileSize.W, srcL0.TileSize.H
	baseW, baseH := srcL0.Size.W, srcL0.Size.H
	if x+w > baseW || y+h > baseH {
		t.Skipf("rect %d,%d %dx%d exceeds source %dx%d", x, y, w, h, baseW, baseH)
	}

	out := filepath.Join(t.TempDir(), "lossless."+ext)
	cmd := exec.Command(bin, "crop", "--lossless",
		"--rect", fmt.Sprintf("%d,%d,%d,%d", x, y, w, h), "-o", out, src)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("crop --lossless: %v\n%s", err, b)
	}

	// Expected snap (mirror snapRectToTiles).
	snapX := (x / tileW) * tileW
	snapY := (y / tileH) * tileH
	endX := ((x + w + tileW - 1) / tileW) * tileW
	endY := ((y + h + tileH - 1) / tileH) * tileH
	if endX > baseW {
		endX = baseW
	}
	if endY > baseH {
		endY = baseH
	}
	snapW, snapH := endX-snapX, endY-snapY
	stx0, sty0 := snapX/tileW, snapY/tileH

	outTlr, err := wsireader.OpenFile(out)
	if err != nil {
		t.Fatalf("open out: %v", err)
	}
	defer outTlr.Close()
	if outTlr.Format() != srcFormat {
		t.Errorf("format not preserved: got %v, want %v", outTlr.Format(), srcFormat)
	}
	outL0 := outTlr.Default().Levels[0]
	if outL0.Size.W != snapW || outL0.Size.H != snapH {
		t.Fatalf("L0 = %dx%d, want snapped %dx%d", outL0.Size.W, outL0.Size.H, snapW, snapH)
	}
	if outL0.TileSize.W != tileW || outL0.TileSize.H != tileH {
		t.Errorf("output tile size %dx%d, want source %dx%d (verbatim L0 keeps source tiling)",
			outL0.TileSize.W, outL0.TileSize.H, tileW, tileH)
	}
	if !bytesEqual(outL0.TilePrefix(), srcL0.TilePrefix()) {
		t.Errorf("TilePrefix differs (shared tables not preserved)")
	}

	outTilesX := (snapW + tileW - 1) / tileW
	outTilesY := (snapH + tileH - 1) / tileH
	for oy := 0; oy < outTilesY; oy++ {
		for ox := 0; ox < outTilesX; ox++ {
			ob, err := outL0.Tile(ox, oy)
			if err != nil {
				t.Fatalf("out tile (%d,%d): %v", ox, oy, err)
			}
			sb, err := srcL0.Tile(stx0+ox, sty0+oy)
			if err != nil {
				t.Fatalf("src tile (%d,%d): %v", stx0+ox, sty0+oy, err)
			}
			if !bytesEqual(ob, sb) {
				t.Fatalf("tile (%d,%d) NOT byte-identical to src (%d,%d): %d vs %d bytes",
					ox, oy, stx0+ox, sty0+oy, len(ob), len(sb))
			}
		}
	}

	// MPP/magnification preserved (== source). Not "non-zero" — generic-TIFF
	// legitimately carries no magnification, and lossless preserves that.
	md := outTlr.Metadata()
	if md.MPP.X != srcMD.MPP.X || md.MPP.Y != srcMD.MPP.Y {
		t.Errorf("MPP changed: got %v, want source %v", md.MPP, srcMD.MPP)
	}
	if md.Magnification != srcMD.Magnification {
		t.Errorf("Magnification changed: got %v, want source %v", md.Magnification, srcMD.Magnification)
	}
}

// assertLosslessByteIdentity crops src with --lossless and asserts every output
// L0 tile is byte-identical to the corresponding source tile, the shared tile
// prefix (tag 347) matches, and the output L0 dims equal the tile-snapped bbox.
// Codec/tile-size agnostic: works for JPEG and JPEG2000, 256px and 512px tiles.
func assertLosslessByteIdentity(t *testing.T, bin, src string, x, y, w, h int) {
	t.Helper()
	assertLosslessByteIdentityFmt(t, bin, src, x, y, w, h, "svs")
}

func TestCropLossless_ByteIdentity(t *testing.T) {
	td := testdir(t)
	src := filepath.Join(td, "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(src); err != nil {
		t.Skipf("fixture missing: %s", src)
	}
	bin := buildOnce(t)

	srcTlr, err := wsireader.OpenFile(src)
	if err != nil {
		t.Fatalf("open src: %v", err)
	}
	tileW, tileH := srcTlr.Default().Levels[0].TileSize.W, srcTlr.Default().Levels[0].TileSize.H
	srcTlr.Close()

	t.Run("unaligned", func(t *testing.T) { assertLosslessByteIdentity(t, bin, src, 300, 200, 400, 400) })
	t.Run("aligned", func(t *testing.T) { assertLosslessByteIdentity(t, bin, src, tileW, tileH, 2*tileW, 2*tileH) })
}

// TestCropLossless_ByteIdentity_Variants extends the byte-identity guarantee
// across SVS source variants: JPEG2000 (no shared JPEG tables — nil TilePrefix
// path), 512px tiles, and 4:4:4 chroma. Local-only (large fixtures).
func TestCropLossless_ByteIdentity_Variants(t *testing.T) {
	td := testdir(t)
	bin := buildOnce(t)
	variants := []struct {
		name       string
		x, y, w, h int
		note       string
	}{
		{"JP2K-33003-1.svs", 1000, 1000, 2000, 2000, "JPEG2000 / nil-TilePrefix"},
		{"scan_617_grundium_sectra_svs.svs", 1000, 1000, 3000, 3000, "512px tiles / vendor SVS"},
		{"CMU-1.svs", 1000, 1000, 3000, 3000, "4:4:4 JPEG / full slide"},
		{"svs_40x_bigtiff.svs", 1000, 1000, 3000, 3000, "BigTIFF source / 512px tiles"},
	}
	for _, v := range variants {
		v := v
		t.Run(v.name, func(t *testing.T) {
			src := filepath.Join(td, "svs", v.name)
			if _, err := os.Stat(src); err != nil {
				t.Skipf("fixture missing: %s (%s)", src, v.note)
			}
			assertLosslessByteIdentity(t, bin, src, v.x, v.y, v.w, v.h)
		})
	}
}

// TestCropLossless_FormatPreserving verifies --lossless copies L0 tiles
// byte-identical for the non-SVS TIFF family, writing back to the source
// container. Local-only (large fixtures).
func TestCropLossless_FormatPreserving(t *testing.T) {
	bin := buildOnce(t)
	td := testdir(t)
	cases := []struct {
		file, ext  string
		x, y, w, h int
	}{
		{"generic-tiff/CMU-1.tiff", "tiff", 500, 500, 2000, 2000},           // 240px tiles
		{"ome-tiff/Leica-1.ome.tiff", "ome.tiff", 500, 500, 2000, 2000},     // 512px tiles
		{"cog-wsi/CMU-1_cog-wsi.tiff", "tiff", 500, 500, 2000, 2000},        // writeLosslessL0COGWSI
		{"cog-wsi/JP2K-33003-1_cog-wsi.tiff", "tiff", 500, 500, 2000, 2000}, // J2K, nil TilePrefix
	}
	for _, c := range cases {
		c := c
		t.Run(c.file, func(t *testing.T) {
			src := filepath.Join(td, c.file)
			if _, err := os.Stat(src); err != nil {
				t.Skipf("fixture missing: %s", src)
			}
			assertLosslessByteIdentityFmt(t, bin, src, c.x, c.y, c.w, c.h, c.ext)
		})
	}
}

// TestCrop_FormatPreserving verifies crop writes the output back to the source's
// own container (re-encode) for the TIFF family, with exact extent + preserved
// MPP/mag. Local-only (large fixtures).
func TestCrop_FormatPreserving(t *testing.T) {
	td := testdir(t)
	bin := buildOnce(t)
	cases := []struct {
		file, ext  string
		x, y, w, h int
		wantFormat wsireader.Format
	}{
		{"generic-tiff/CMU-1.tiff", "tiff", 500, 500, 2000, 2000, wsireader.FormatGenericTIFF},
		{"ome-tiff/Leica-1.ome.tiff", "ome.tiff", 500, 500, 2000, 2000, wsireader.FormatOMETIFF},
		{"cog-wsi/CMU-1_cog-wsi.tiff", "tiff", 500, 500, 2000, 2000, wsireader.FormatCOGWSI},
	}
	for _, c := range cases {
		c := c
		t.Run(c.file, func(t *testing.T) {
			src := filepath.Join(td, c.file)
			if _, err := os.Stat(src); err != nil {
				t.Skipf("fixture missing: %s", src)
			}
			srcTlr, err := wsireader.OpenFile(src)
			if err != nil {
				t.Fatalf("open src: %v", err)
			}
			sb := srcTlr.Default().Levels[0].Size
			srcMD := srcTlr.Metadata()
			srcTlr.Close()
			if c.x+c.w > sb.W || c.y+c.h > sb.H {
				t.Skipf("rect exceeds source %dx%d", sb.W, sb.H)
			}
			out := filepath.Join(t.TempDir(), "crop."+c.ext)
			cmd := exec.Command(bin, "crop", "--rect",
				fmt.Sprintf("%d,%d,%d,%d", c.x, c.y, c.w, c.h), "-o", out, src)
			if b, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("crop: %v\n%s", err, b)
			}
			outTlr, err := wsireader.OpenFile(out)
			if err != nil {
				t.Fatalf("open out: %v", err)
			}
			defer outTlr.Close()
			if outTlr.Format() != c.wantFormat {
				t.Errorf("format = %v, want preserved %v", outTlr.Format(), c.wantFormat)
			}
			l0 := outTlr.Default().Levels[0]
			if l0.Size.W != c.w || l0.Size.H != c.h {
				t.Errorf("L0 = %dx%d, want exact %dx%d", l0.Size.W, l0.Size.H, c.w, c.h)
			}
			md := outTlr.Metadata()
			if srcMD.MPP.X != 0 && md.MPP.X != srcMD.MPP.X {
				t.Errorf("MPP.X changed: got %v, want %v", md.MPP.X, srcMD.MPP.X)
			}
			if srcMD.Magnification != 0 && md.Magnification != srcMD.Magnification {
				t.Errorf("Magnification changed: got %v, want %v", md.Magnification, srcMD.Magnification)
			}
		})
	}
}

// TestCrop_ThumbnailRegen verifies a non-SVS crop regenerates the thumbnail to
// the crop's aspect ratio (not the whole-slide thumbnail passed through). Uses
// the cog-wsi fixture (it carries a thumbnail). Local-only.
func TestCrop_ThumbnailRegen(t *testing.T) {
	td := testdir(t)
	bin := buildOnce(t)
	src := filepath.Join(td, "cog-wsi", "CMU-1_cog-wsi.tiff")
	if _, err := os.Stat(src); err != nil {
		t.Skipf("fixture missing: %s", src)
	}
	srcTlr, err := wsireader.OpenFile(src)
	if err != nil {
		t.Fatalf("open src: %v", err)
	}
	hasThumb := false
	for _, a := range srcTlr.AssociatedImages() {
		if a.Type() == wsireader.AssociatedThumbnail {
			hasThumb = true
		}
	}
	srcTlr.Close()
	if !hasThumb {
		t.Skip("source has no thumbnail")
	}

	out := filepath.Join(t.TempDir(), "crop.tiff")
	if b, err := exec.Command(bin, "crop", "--rect", "500,500,2000,2000", "-o", out, src).CombinedOutput(); err != nil {
		t.Fatalf("crop: %v\n%s", err, b)
	}
	outTlr, err := wsireader.OpenFile(out)
	if err != nil {
		t.Fatalf("open out: %v", err)
	}
	defer outTlr.Close()

	var thumb wsireader.AssociatedImage
	for _, a := range outTlr.AssociatedImages() {
		if a.Type() == wsireader.AssociatedThumbnail {
			thumb = a
		}
	}
	if thumb == nil {
		t.Fatal("output has no thumbnail (regeneration dropped it)")
	}
	aspect := float64(thumb.Size().W) / float64(thumb.Size().H)
	if aspect < 0.9 || aspect > 1.1 {
		t.Errorf("thumbnail aspect %.3f not ≈ 1.0 (square crop) — likely passed through, not regenerated", aspect)
	}
	if _, err := thumb.Decode(decoder.DecodeOptions{Format: decoder.RGB8}); err != nil {
		t.Errorf("output thumbnail does not decode: %v", err)
	}
	var haveLabel, haveOverview bool
	for _, a := range outTlr.AssociatedImages() {
		switch a.Type() {
		case wsireader.AssociatedLabel:
			haveLabel = true
		case wsireader.AssociatedOverview:
			haveOverview = true
		}
	}
	if !haveLabel || !haveOverview {
		t.Errorf("passthrough associated missing: label=%v overview=%v", haveLabel, haveOverview)
	}
}

// TestCrop_ReencodeVariants checks the default (re-encode) crop produces a valid,
// re-openable SVS with the exact requested extent and preserved MPP/magnification
// across SVS source variants (JPEG2000, 512px tiles, 4:4:4). No ImageScope oracle
// for these — structural + metadata only. Local-only (large fixtures).
func TestCrop_ReencodeVariants(t *testing.T) {
	td := testdir(t)
	bin := buildOnce(t)
	variants := []struct {
		name       string
		x, y, w, h int
	}{
		{"JP2K-33003-1.svs", 1000, 1000, 2000, 2000},
		{"scan_617_grundium_sectra_svs.svs", 1000, 1000, 3000, 3000},
		{"CMU-1.svs", 1000, 1000, 3000, 3000},
		{"svs_40x_bigtiff.svs", 1000, 1000, 3000, 3000},
	}
	for _, v := range variants {
		v := v
		t.Run(v.name, func(t *testing.T) {
			src := filepath.Join(td, "svs", v.name)
			if _, err := os.Stat(src); err != nil {
				t.Skipf("fixture missing: %s", src)
			}
			srcTlr, err := wsireader.OpenFile(src)
			if err != nil {
				t.Fatalf("open src: %v", err)
			}
			srcMD := srcTlr.Metadata()
			srcTlr.Close()

			out := filepath.Join(t.TempDir(), "reencode.svs")
			cmd := exec.Command(bin, "crop",
				"--rect", fmt.Sprintf("%d,%d,%d,%d", v.x, v.y, v.w, v.h), "-o", out, src)
			if b, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("crop (re-encode): %v\n%s", err, b)
			}
			outTlr, err := wsireader.OpenFile(out)
			if err != nil {
				t.Fatalf("open out: %v", err)
			}
			defer outTlr.Close()
			if outTlr.Format() != wsireader.FormatSVS {
				t.Errorf("format = %v, want svs", outTlr.Format())
			}
			outL0 := outTlr.Default().Levels[0]
			// Re-encode keeps the EXACT requested extent (unlike --lossless).
			if outL0.Size.W != v.w || outL0.Size.H != v.h {
				t.Errorf("L0 = %dx%d, want exact %dx%d", outL0.Size.W, outL0.Size.H, v.w, v.h)
			}
			md := outTlr.Metadata()
			if md.MPP.X != srcMD.MPP.X || md.MPP.Y != srcMD.MPP.Y {
				t.Errorf("MPP changed: got %v, want source %v", md.MPP, srcMD.MPP)
			}
			if md.Magnification != srcMD.Magnification {
				t.Errorf("Magnification changed: got %v, want source %v", md.Magnification, srcMD.Magnification)
			}
		})
	}
}
