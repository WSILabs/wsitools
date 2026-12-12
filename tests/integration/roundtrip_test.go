//go:build integration

package integration

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"
)

// Round-trip matrix (wsitools#2): every small fixture is converted to every
// writable target with default flags, the output is read back through
// wsireader, and its pixels are compared with the source's own decode. Most
// bugs in this codebase have lived in the write/read seam (wsitools#1: dropped
// associated Predictor/JPEGTables; the DICOM OB/OW collapse); this loop catches
// that class on every push.
//
// Two kinds of pinned expectation:
//   - rtSourcePixels: the SHA-256 of each source's L0 decode. A change means the
//     READER now decodes the fixture differently (a wsireader bump, a codec
//     library change): investigate before re-pinning.
//   - rtExpected: per (source, target), what the conversion does: copy (L0
//     pixel-identical), lossy (re-encoded, PSNR >= rtMinPSNR), or reject
//     (convert refuses); and, per associated image, same/lossy/missing.
//
// A source or pair missing from these tables fails the test, which logs a
// ready-to-paste table line for each: adding a fixture or target means recording
// what it is expected to do. Fixtures that aren't present skip.

var rtSources = []string{
	"svs/CMU-1-Small-Region.svs",
	"svs/590_crop_jpeg70_imagescope.svs",
	"svs/590_crop_jp2k_imagescope.svs",
	"svs/590_crop_lzw_imagescope.tif",
	"svs/590_crop_none_imagescope.tif",
	"ome-tiff/CMU-1-Small-Region.ome.tiff",
	"cog-wsi/CMU-1-Small-Region_cog-wsi.tiff",
	"dicom/3DHISTECH-JP2K",
	"dicom/3DHISTECH-HTJ2K",
	"dicom/Leica-4", // GT450 TILED_SPARSE; native (uncompressed) label
}

var rtTargets = []string{"svs", "tiff", "ome-tiff", "cog-wsi", "dicom"}

const rtMinPSNR = 30.0 // dB; a default-quality re-encode sits well above this

type rtMode string

const (
	rtCopy   rtMode = "copy"
	rtLossy  rtMode = "lossy"
	rtReject rtMode = "reject"
)

type rtExpect struct {
	L0 rtMode
	// Assoc is the associated-image outcome, "type:mode" sorted and joined by
	// ",": mode is same (pixel-identical), lossy, resized or missing. Empty for
	// a rejected conversion.
	Assoc string
	// Bug names the open issue (e.g. "#59") when this outcome is a known bug:
	// its symptoms (undecodable or garbage images) are logged instead of
	// failing, but the pinned outcome must still match exactly, so a fix
	// fails the test until the entry is updated to the correct outcome.
	Bug string
}

type rtKey struct{ src, target string }

// rtSourcePixels pins each source's L0 decode (SHA-256 of tight RGB rows).
var rtSourcePixels = map[string]string{
	"cog-wsi/CMU-1-Small-Region_cog-wsi.tiff": "0f88f63efc00700c336792997f8c49b0029795cf461d311343296682fac152bf",
	"dicom/3DHISTECH-HTJ2K":                   "771efbafb475f062afb8c0488a4a7ae8abd058536f433d707cf3c9273e648813",
	"dicom/3DHISTECH-JP2K":                    "3e09fbbc3c58a107d10727a0d088a4853f8553938a6f3133a5b06422f163668b",
	"dicom/Leica-4":                           "a22248d53a1892f7b69312a7d255da3b20b1f4d7fb31a3a37ef813ea8ee06772",
	"ome-tiff/CMU-1-Small-Region.ome.tiff":    "0f88f63efc00700c336792997f8c49b0029795cf461d311343296682fac152bf",
	"svs/590_crop_jp2k_imagescope.svs":        "0ec92a1b9659a6f4f8433349b8e30a8336ff9dc120c9ed0c481a4c2d9269c48c",
	"svs/590_crop_jpeg70_imagescope.svs":      "8d82702db6ae52246a2a1c6223fda2865a2713f6c9b2f9296bc43fb9ff864666",
	"svs/590_crop_lzw_imagescope.tif":         "2fac2a34a6a311a1087cf56ff6dfab81ea2a599841e01a9afd744df18a1a4d6e",
	"svs/590_crop_none_imagescope.tif":        "7574bc373245b9d7117d6ed96d4db87410e30838b4ea619760660eb2e2b91602",
	"svs/CMU-1-Small-Region.svs":              "0f88f63efc00700c336792997f8c49b0029795cf461d311343296682fac152bf",
}

const allSame = "label:same,overview:same,thumbnail:same"

// rtExpected is the enforced outcome table.
//
// Notes on the rejects: HTJ2K isn't readable as SVS or OME-TIFF (refused by
// design); an LZW or uncompressed source re-encodes losslessly in its own
// codec for tiff/ome-tiff (#18) and tile-copies to cog-wsi, but needs --codec
// (or --allow-nonconformant) for svs, which Aperio writes only as JPEG/JPEG 2000
// (LZW/uncompressed are "Aperio TIFF"), and for DICOM (no LZW transfer syntax).
var rtExpected = map[rtKey]rtExpect{
	{"svs/CMU-1-Small-Region.svs", "svs"}:      {L0: rtCopy, Assoc: allSame},
	{"svs/CMU-1-Small-Region.svs", "tiff"}:     {L0: rtCopy, Assoc: allSame},
	{"svs/CMU-1-Small-Region.svs", "ome-tiff"}: {L0: rtCopy, Assoc: allSame},
	{"svs/CMU-1-Small-Region.svs", "cog-wsi"}:  {L0: rtCopy, Assoc: allSame},
	{"svs/CMU-1-Small-Region.svs", "dicom"}:    {L0: rtCopy, Assoc: allSame},

	{"svs/590_crop_jpeg70_imagescope.svs", "svs"}:      {L0: rtCopy, Assoc: allSame},
	{"svs/590_crop_jpeg70_imagescope.svs", "tiff"}:     {L0: rtCopy, Assoc: allSame},
	{"svs/590_crop_jpeg70_imagescope.svs", "ome-tiff"}: {L0: rtCopy, Assoc: allSame},
	{"svs/590_crop_jpeg70_imagescope.svs", "cog-wsi"}:  {L0: rtCopy, Assoc: allSame},
	{"svs/590_crop_jpeg70_imagescope.svs", "dicom"}:    {L0: rtCopy, Assoc: allSame},

	{"svs/590_crop_jp2k_imagescope.svs", "svs"}:      {L0: rtCopy, Assoc: allSame},
	{"svs/590_crop_jp2k_imagescope.svs", "tiff"}:     {L0: rtCopy, Assoc: allSame},
	{"svs/590_crop_jp2k_imagescope.svs", "ome-tiff"}: {L0: rtCopy, Assoc: allSame},
	{"svs/590_crop_jp2k_imagescope.svs", "cog-wsi"}:  {L0: rtCopy, Assoc: allSame},
	{"svs/590_crop_jp2k_imagescope.svs", "dicom"}:    {L0: rtCopy, Assoc: allSame},

	{"svs/590_crop_lzw_imagescope.tif", "svs"}:      {L0: rtReject},
	{"svs/590_crop_lzw_imagescope.tif", "tiff"}:     {L0: rtCopy, Assoc: allSame},
	{"svs/590_crop_lzw_imagescope.tif", "ome-tiff"}: {L0: rtCopy, Assoc: allSame},
	{"svs/590_crop_lzw_imagescope.tif", "cog-wsi"}:  {L0: rtCopy, Assoc: allSame},
	{"svs/590_crop_lzw_imagescope.tif", "dicom"}:    {L0: rtReject},

	{"svs/590_crop_none_imagescope.tif", "svs"}:      {L0: rtReject},
	{"svs/590_crop_none_imagescope.tif", "tiff"}:     {L0: rtCopy, Assoc: allSame},
	{"svs/590_crop_none_imagescope.tif", "ome-tiff"}: {L0: rtCopy, Assoc: allSame},
	{"svs/590_crop_none_imagescope.tif", "cog-wsi"}:  {L0: rtCopy, Assoc: allSame},
	{"svs/590_crop_none_imagescope.tif", "dicom"}:    {L0: rtReject},

	{"ome-tiff/CMU-1-Small-Region.ome.tiff", "svs"}:      {L0: rtCopy, Assoc: allSame},
	{"ome-tiff/CMU-1-Small-Region.ome.tiff", "tiff"}:     {L0: rtCopy, Assoc: allSame},
	{"ome-tiff/CMU-1-Small-Region.ome.tiff", "ome-tiff"}: {L0: rtCopy, Assoc: allSame},
	{"ome-tiff/CMU-1-Small-Region.ome.tiff", "cog-wsi"}:  {L0: rtCopy, Assoc: allSame},
	{"ome-tiff/CMU-1-Small-Region.ome.tiff", "dicom"}:    {L0: rtCopy, Assoc: allSame},

	{"cog-wsi/CMU-1-Small-Region_cog-wsi.tiff", "svs"}:      {L0: rtCopy, Assoc: allSame},
	{"cog-wsi/CMU-1-Small-Region_cog-wsi.tiff", "tiff"}:     {L0: rtCopy, Assoc: allSame},
	{"cog-wsi/CMU-1-Small-Region_cog-wsi.tiff", "ome-tiff"}: {L0: rtCopy, Assoc: allSame},
	{"cog-wsi/CMU-1-Small-Region_cog-wsi.tiff", "cog-wsi"}:  {L0: rtCopy, Assoc: allSame},
	{"cog-wsi/CMU-1-Small-Region_cog-wsi.tiff", "dicom"}:    {L0: rtCopy, Assoc: allSame},

	{"dicom/3DHISTECH-JP2K", "svs"}:      {L0: rtCopy},
	{"dicom/3DHISTECH-JP2K", "tiff"}:     {L0: rtCopy},
	{"dicom/3DHISTECH-JP2K", "ome-tiff"}: {L0: rtCopy},
	{"dicom/3DHISTECH-JP2K", "cog-wsi"}:  {L0: rtCopy},
	{"dicom/3DHISTECH-JP2K", "dicom"}:    {L0: rtCopy},

	{"dicom/3DHISTECH-HTJ2K", "svs"}:      {L0: rtReject},
	{"dicom/3DHISTECH-HTJ2K", "tiff"}:     {L0: rtCopy},
	{"dicom/3DHISTECH-HTJ2K", "ome-tiff"}: {L0: rtReject},
	{"dicom/3DHISTECH-HTJ2K", "cog-wsi"}:  {L0: rtCopy},
	{"dicom/3DHISTECH-HTJ2K", "dicom"}:    {L0: rtCopy},

	{"dicom/Leica-4", "svs"}:      {L0: rtCopy, Assoc: allSame},
	{"dicom/Leica-4", "tiff"}:     {L0: rtCopy, Assoc: allSame},
	{"dicom/Leica-4", "ome-tiff"}: {L0: rtCopy, Assoc: allSame},
	{"dicom/Leica-4", "cog-wsi"}:  {L0: rtCopy, Assoc: allSame},
	{"dicom/Leica-4", "dicom"}:    {L0: rtCopy, Assoc: allSame},
}

func TestRoundTripMatrix(t *testing.T) {
	root := testdir(t)
	bin := buildOnce(t)

	var mu sync.Mutex
	var observed []string // table lines for pairs not yet in rtExpected
	var observedHashes []string
	note := func(dst *[]string, s string) {
		mu.Lock()
		*dst = append(*dst, s)
		mu.Unlock()
	}

	t.Run("matrix", func(t *testing.T) {
		for _, rel := range rtSources {
			rel := rel
			srcPath := filepath.Join(root, filepath.FromSlash(rel))
			if _, err := os.Stat(srcPath); err != nil {
				t.Logf("skip %s: not in the fixture pool", rel)
				continue
			}
			t.Run(rel, func(t *testing.T) {
				t.Parallel()
				src := rtDecodeSlide(t, srcPath, t.Errorf)

				if want, ok := rtSourcePixels[rel]; !ok {
					note(&observedHashes, fmt.Sprintf("\t%q: %q,", rel, src.l0Hash))
					t.Errorf("not in rtSourcePixels: L0 decode sha256 %s", src.l0Hash)
				} else if src.l0Hash != want {
					t.Errorf("source L0 decode changed: sha256 %s, pinned %s. The reader now decodes this fixture differently (wsireader or codec library change?); investigate before re-pinning rtSourcePixels",
						src.l0Hash, want)
				}

				for _, target := range rtTargets {
					target := target
					t.Run(target, func(t *testing.T) {
						want, known := rtExpected[rtKey{rel, target}]
						// A known bug's symptoms are logged, not failed (the
						// pinned outcome is still enforced below).
						report := t.Errorf
						if want.Bug != "" {
							report = func(f string, a ...any) { t.Logf("known bug "+want.Bug+": "+f, a...) }
						}
						got := rtConvertAndCompare(t, bin, srcPath, target, src, report)
						if !known {
							note(&observed, fmt.Sprintf("\t{%q, %q}: {L0: %q, Assoc: %q},", rel, target, got.L0, got.Assoc))
							t.Errorf("not in rtExpected: observed L0=%s assoc=%q %s", got.L0, got.Assoc, got.detail)
							return
						}
						fixed := ""
						if want.Bug != "" {
							fixed = " (pinned as known bug " + want.Bug + "; if that's fixed, update this rtExpected entry to the correct outcome)"
						}
						if got.L0 != want.L0 {
							t.Errorf("L0: got %s, want %s (%s)%s", got.L0, want.L0, got.detail, fixed)
						}
						if got.Assoc != want.Assoc {
							t.Errorf("associated images: got %q, want %q%s", got.Assoc, want.Assoc, fixed)
						}
					})
				}
			})
		}
	})

	if len(observedHashes) > 0 {
		sort.Strings(observedHashes)
		t.Logf("rtSourcePixels entries to pin:\n%s", strings.Join(observedHashes, "\n"))
	}
	if len(observed) > 0 {
		sort.Strings(observed)
		t.Logf("rtExpected entries to add (%d):\n%s", len(observed), strings.Join(observed, "\n"))
	}
}

// rtImage is a decoded RGB image (tight rows).
type rtImage struct {
	w, h int
	pix  []byte
}

// rtSlide is a decoded slide. L0 is not held in memory: a GT450 L0 is ~1.5 GB
// of RGB, so it is hashed here and compared band by band (rtCompareL0).
type rtSlide struct {
	path   string
	l0     wsireader.Size
	l0Hash string             // SHA-256 of L0's tight RGB rows, top to bottom
	assoc  map[string]rtImage // by associated type
}

// rtBandBytes bounds one decoded L0 band; small fixtures decode in one band.
const rtBandBytes = 64 << 20

// rtBands calls fn for each horizontal band of L0 (tight RGB rows, in order).
func rtBands(s *wsireader.Slide, fn func(y int, band []byte) error) error {
	l0 := s.Levels()[0]
	rows := rtBandBytes / (l0.Size.W * 3)
	if th := l0.TileSize.H; th > 0 && rows > th {
		rows -= rows % th // whole tile rows per band
	}
	if rows < 1 {
		rows = 1
	}
	for y := 0; y < l0.Size.H; y += rows {
		h := min(rows, l0.Size.H-y)
		img, err := l0.ReadRegion(wsireader.Region{Origin: wsireader.Point{Y: y}, Size: wsireader.Size{W: l0.Size.W, H: h}},
			wsireader.WithFormat(decoder.PixelFormatRGB))
		if err != nil {
			return fmt.Errorf("decode L0 rows %d..%d: %w", y, y+h, err)
		}
		if err := fn(y, rtTight(img).pix); err != nil {
			return err
		}
	}
	return nil
}

// rtDecodeSlide opens path, hashes L0 and decodes every associated image to RGB.
func rtDecodeSlide(t *testing.T, path string, report func(string, ...any)) rtSlide {
	t.Helper()
	s, err := wsireader.OpenFile(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer s.Close()
	out := rtSlide{path: path, l0: s.Levels()[0].Size, assoc: map[string]rtImage{}}
	h := sha256.New()
	if err := rtBands(s, func(_ int, band []byte) error { h.Write(band); return nil }); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	out.l0Hash = hex.EncodeToString(h.Sum(nil))
	for _, a := range s.AssociatedImages() {
		ai, err := s.DecodeAssociated(a, wsireader.WithFormat(decoder.PixelFormatRGB))
		if err != nil {
			report("decode %s of %s: %v", a.Type(), path, err)
			continue
		}
		out.assoc[string(a.Type())] = rtTight(ai)
	}
	return out
}

// rtCompareL0 decodes L0 of both slides band by band and returns whether they
// are pixel-identical and, if not, the PSNR over the whole level.
func rtCompareL0(t *testing.T, srcPath, dstPath string) (same bool, psnr float64) {
	t.Helper()
	src, err := wsireader.OpenFile(srcPath)
	if err != nil {
		t.Fatalf("open %s: %v", srcPath, err)
	}
	defer src.Close()
	dst, err := wsireader.OpenFile(dstPath)
	if err != nil {
		t.Fatalf("open %s: %v", dstPath, err)
	}
	defer dst.Close()
	dl0 := dst.Levels()[0]
	var se float64
	var n int64
	err = rtBands(src, func(y int, a []byte) error {
		h := len(a) / (dl0.Size.W * 3)
		img, err := dl0.ReadRegion(wsireader.Region{Origin: wsireader.Point{Y: y}, Size: wsireader.Size{W: dl0.Size.W, H: h}},
			wsireader.WithFormat(decoder.PixelFormatRGB))
		if err != nil {
			return fmt.Errorf("output: decode L0 rows %d..%d: %w", y, y+h, err)
		}
		se += rtSqErr(a, rtTight(img).pix)
		n += int64(len(a))
		return nil
	})
	if err != nil {
		t.Fatalf("%v", err)
	}
	return se == 0, rtPSNRFrom(se, n)
}

func rtTight(img *decoder.Image) rtImage {
	row := img.Width * 3
	pix := make([]byte, 0, row*img.Height)
	for y := 0; y < img.Height; y++ {
		pix = append(pix, img.Pix[y*img.Stride:y*img.Stride+row]...)
	}
	return rtImage{w: img.Width, h: img.Height, pix: pix}
}

type rtOutcome struct {
	L0     rtMode
	Assoc  string
	detail string
}

// rtConvertAndCompare converts src to target with default flags and classifies
// the result against the source decode.
func rtConvertAndCompare(t *testing.T, bin, srcPath, target string, src rtSlide, report func(string, ...any)) rtOutcome {
	t.Helper()
	out := filepath.Join(t.TempDir(), "out."+target)
	if target == "dicom" {
		out = filepath.Join(t.TempDir(), "out.dcmdir")
	}
	if o, err := runCLI(bin, "convert", "--to", target, "-q", "-f", "-o", out, srcPath); err != nil {
		first := strings.SplitN(strings.TrimSpace(o), "\n", 2)[0]
		return rtOutcome{L0: rtReject, detail: "convert failed: " + first}
	}
	dst := rtDecodeSlide(t, out, report)

	res := rtOutcome{}
	if dst.l0 != src.l0 {
		t.Errorf("L0 size %v, source %v", dst.l0, src.l0)
		res.L0, res.detail = rtLossy, "size changed"
	} else if dst.l0Hash == src.l0Hash {
		res.L0 = rtCopy
	} else {
		_, p := rtCompareL0(t, srcPath, out)
		res.L0, res.detail = rtLossy, fmt.Sprintf("L0 PSNR %.1f dB", p)
		if p < rtMinPSNR {
			report("L0 PSNR %.1f dB < %.0f dB: output pixels are not a faithful re-encode", p, rtMinPSNR)
		}
	}

	var parts []string
	for typ, s := range src.assoc {
		d, ok := dst.assoc[typ]
		switch {
		case !ok:
			parts = append(parts, typ+":missing")
		case d.w != s.w || d.h != s.h:
			parts = append(parts, typ+":resized")
		case string(d.pix) == string(s.pix):
			parts = append(parts, typ+":same")
		default:
			p := rtPSNR(s.pix, d.pix)
			parts = append(parts, typ+":lossy")
			if p < rtMinPSNR {
				report("%s PSNR %.1f dB < %.0f dB", typ, p, rtMinPSNR)
			}
		}
	}
	sort.Strings(parts)
	res.Assoc = strings.Join(parts, ",")
	return res
}

// rtSqErr is the summed squared error between two equal-length 8-bit buffers.
func rtSqErr(a, b []byte) float64 {
	var se float64
	for i := range a {
		d := float64(a[i]) - float64(b[i])
		se += d * d
	}
	return se
}

// rtPSNRFrom is the PSNR in dB for summed squared error se over n samples.
func rtPSNRFrom(se float64, n int64) float64 {
	if se == 0 {
		return math.Inf(1)
	}
	return 10 * math.Log10(255*255/(se/float64(n)))
}

// rtPSNR is the PSNR in dB between two equal-length 8-bit buffers.
func rtPSNR(a, b []byte) float64 { return rtPSNRFrom(rtSqErr(a, b), int64(len(a))) }
