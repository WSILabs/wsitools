//go:build integration

package integration

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
)

// iccSource is a CI fixture with an ICC profile (141,992 bytes).
func iccSource(t *testing.T) string {
	t.Helper()
	in := filepath.Join(testdir(t), "svs/239551.svs")
	if _, err := os.Stat(in); err != nil {
		t.Skip("239551.svs missing")
	}
	return in
}

// slideICC is the size of the slide's ICC profile.
func slideICC(t *testing.T, path string) int {
	t.Helper()
	s, err := wsireader.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	return len(s.ICCProfile())
}

// pngPixels decodes a PNG as RGB rows, and says whether it has an iCCP
// chunk.
func pngPixels(t *testing.T, path string) (pix []byte, w, h int, iccp bool) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := 8; i+8 <= len(b); {
		n := int(binary.BigEndian.Uint32(b[i:]))
		if string(b[i+4:i+8]) == "iCCP" {
			iccp = true
		}
		i += 12 + n
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	r := img.Bounds()
	w, h = r.Dx(), r.Dy()
	pix = make([]byte, 0, w*h*3)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			cr, cg, cb, _ := img.At(x, y).RGBA()
			pix = append(pix, byte(cr>>8), byte(cg>>8), byte(cb>>8))
		}
	}
	return pix, w, h, iccp
}

// meanDiff is the mean channel difference of two PNGs of the same size.
func meanDiff(t *testing.T, a, b string) float64 {
	t.Helper()
	pa, wa, ha, _ := pngPixels(t, a)
	pb, wb, hb, _ := pngPixels(t, b)
	if wa != wb || ha != hb {
		t.Fatalf("%s is %dx%d, %s %dx%d", a, wa, ha, b, wb, hb)
	}
	var sum int
	for i := range pa {
		d := int(pa[i]) - int(pb[i])
		if d < 0 {
			d = -d
		}
		sum += d
	}
	return float64(sum) / float64(len(pa))
}

// region writes the level-0 rectangle of path to a PNG with --icc choice.
func region(t *testing.T, bin, path, out, choice string) string {
	t.Helper()
	if o, err := runCLI(bin, "region", "--level", "0", "--rect", "2048,2048,512,512", "--icc", choice, "-f", "-o", out, path); err != nil {
		t.Fatalf("region %s: %v\n%s", path, err, o)
	}
	return out
}

// TestICC (wsitools#134): --icc embed keeps the pixels and the profile,
// ignore keeps the pixels and drops the profile, and apply converts the
// pixels to sRGB, re-encoding, and drops the profile.
func TestICC(t *testing.T) {
	bin := buildOnce(t)
	in := iccSource(t)
	dir := t.TempDir()
	if n := slideICC(t, in); n == 0 {
		t.Fatal("the source has no ICC profile")
	}
	srcRaw := region(t, bin, in, filepath.Join(dir, "src-raw.png"), "ignore")
	srcSRGB := region(t, bin, in, filepath.Join(dir, "src-srgb.png"), "apply")
	if d := meanDiff(t, srcRaw, srcSRGB); d < 0.3 {
		t.Fatalf("the source's sRGB pixels differ from its stored ones by %.3f; the profile should change them", d)
	}

	t.Run("region", func(t *testing.T) {
		embed := region(t, bin, in, filepath.Join(dir, "src-embed.png"), "embed")
		for _, c := range []struct {
			path string
			iccp bool
		}{{embed, true}, {srcRaw, false}, {srcSRGB, false}} {
			if _, _, _, iccp := pngPixels(t, c.path); iccp != c.iccp {
				t.Errorf("%s: iCCP %v, want %v", filepath.Base(c.path), iccp, c.iccp)
			}
		}
		if d := meanDiff(t, embed, srcRaw); d != 0 {
			t.Errorf("embed's pixels differ from ignore's by %.3f", d)
		}
	})

	for _, c := range []struct {
		choice string
		icc    bool
		copied bool
	}{
		{"embed", true, true},
		{"ignore", false, true},
		{"apply", false, false},
	} {
		t.Run("convert-tiff-"+c.choice, func(t *testing.T) {
			out := filepath.Join(dir, c.choice+".tiff")
			if o, err := runCLI(bin, "convert", "--to", "tiff", "--icc", c.choice, "-f", "-o", out, in); err != nil {
				t.Fatalf("convert: %v\n%s", err, o)
			}
			if n := slideICC(t, out); (n > 0) != c.icc {
				t.Errorf("profile %d bytes; want one: %v", n, c.icc)
			}
			p := iccPlan(t, bin, in, c.choice)
			if copied := p.Levels[0].Tiles == "copy"; copied != c.copied || p.ICC != c.choice {
				t.Errorf("plan icc %q, level 0 %s; want %s, copied %v", p.ICC, p.Levels[0].Tiles, c.choice, c.copied)
			}
			got := region(t, bin, out, filepath.Join(dir, c.choice+"-out.png"), "ignore")
			want := srcRaw
			if c.choice == "apply" {
				want = srcSRGB
			}
			// A copy is exact; a re-encode is close.
			limit := 0.0
			if !c.copied {
				limit = 1.0
			}
			if d := meanDiff(t, got, want); d > limit {
				t.Errorf("pixels differ from the source's (%s) by %.3f, over %.1f", filepath.Base(want), d, limit)
			}
			if c.choice == "apply" {
				if dRaw, dSRGB := meanDiff(t, got, srcRaw), meanDiff(t, got, srcSRGB); dSRGB >= dRaw {
					t.Errorf("pixels are %.3f from the source's sRGB and %.3f from its stored ones; want closer to sRGB", dSRGB, dRaw)
				}
			}
		})
	}

	t.Run("crop-dicom-apply", func(t *testing.T) {
		// DICOM needs a profile for color: the converted pixels get sRGB's,
		// not the source's.
		out := filepath.Join(dir, "crop-dicom")
		if o, err := runCLI(bin, "convert", "--to", "dicom", "--icc", "apply", "--rect", "1000,1000,3000,2000", "-f", "-o", out, in); err != nil {
			t.Fatalf("crop: %v\n%s", err, o)
		}
		if n, src := slideICC(t, out), slideICC(t, in); n == 0 || n == src {
			t.Errorf("profile %d bytes; want sRGB's, not none or the source's %d", n, src)
		}
	})

	t.Run("refusals", func(t *testing.T) {
		for _, args := range [][]string{
			{"crop", "--icc", "apply", "--lossless", "--rect", "1000,1000,3000,2000", "-o", filepath.Join(dir, "r1.svs"), in},
			{"convert", "--to", "bif", "--icc", "apply", "-o", filepath.Join(dir, "r2.bif"), in},
			{"convert", "--to", "svs", "--codec", "jpegxl", "--reversible", "--allow-nonconformant", "--icc", "apply", "-o", filepath.Join(dir, "r3.svs"), in},
		} {
			o, err := runCLI(bin, args...)
			if err == nil || !strings.Contains(o, "--icc apply converts the pixels") {
				t.Errorf("%v: want the --icc apply refusal, got %v\n%s", args, err, o)
			}
		}
	})

}

// iccPlanDoc is the part of convert's dry-run JSON the ICC tests read.
type iccPlanDoc struct {
	ICC    string   `json:"icc"`
	Notes  []string `json:"notes"`
	Levels []struct {
		Tiles string `json:"tiles"`
	} `json:"levels"`
}

// iccPlan is the dry run of a convert of in to TIFF with --icc choice.
func iccPlan(t *testing.T, bin, in, choice string) iccPlanDoc {
	t.Helper()
	o, err := runCLI(bin, "convert", "--to", "tiff", "--icc", choice, "--dry-run", "--json", "-o", filepath.Join(t.TempDir(), "p.tiff"), in)
	if err != nil {
		t.Fatalf("dry run: %v\n%s", err, o)
	}
	var p iccPlanDoc
	if err := json.Unmarshal([]byte(o[strings.Index(o, "{"):]), &p); err != nil {
		t.Fatalf("%v\n%s", err, o)
	}
	if len(p.Levels) == 0 {
		t.Fatalf("no levels:\n%s", o)
	}
	return p
}

// TestICCApplyNoProfile: --icc apply on a source with no profile keeps its
// pixels as they are (taken as sRGB), so the tiles are still copied, with
// a note.
func TestICCApplyNoProfile(t *testing.T) {
	bin := buildOnce(t)
	in := filepath.Join(testdir(t), "svs/CMU-1-Small-Region.svs")
	if _, err := os.Stat(in); err != nil {
		t.Skip("CMU-1-Small-Region.svs missing")
	}
	if slideICC(t, in) != 0 {
		t.Skip("CMU-1-Small-Region.svs has a profile")
	}
	out := filepath.Join(t.TempDir(), "out.tiff")
	o, err := runCLI(bin, "convert", "--to", "tiff", "--icc", "apply", "-f", "-o", out, in)
	if err != nil {
		t.Fatalf("convert: %v\n%s", err, o)
	}
	if !strings.Contains(o, "note: --icc apply: the source has no ICC profile") {
		t.Errorf("no note:\n%s", o)
	}
	if h, want := pixelHash(t, bin, out), pixelHash(t, bin, in); h != want {
		t.Errorf("pixels %s, the source's %s", h, want)
	}
	p := iccPlan(t, bin, in, "apply")
	if p.ICC != "embed" || p.Levels[0].Tiles != "copy" || len(p.Notes) != 1 {
		t.Errorf("plan icc %q, level 0 %s, notes %q; want embed, copied, the note", p.ICC, p.Levels[0].Tiles, p.Notes)
	}
}

// TestICCCopyCommands: transcode takes --icc as convert does; pyramidize
// and sparsify, which copy level 0's tiles as stored, take embed and
// ignore and refuse apply.
func TestICCCopyCommands(t *testing.T) {
	bin := buildOnce(t)
	dir := t.TempDir()
	in := filepath.Join(dir, "c.svs")
	if o, err := runCLI(bin, "crop", "--rect", "2000,2000,4000,3000", "-f", "-o", in, iccSource(t)); err != nil {
		t.Fatalf("crop: %v\n%s", err, o)
	}
	flat := filepath.Join(dir, "flat.svs")
	if o, err := runCLI(bin, "depyramidize", "-f", "-o", flat, in); err != nil {
		t.Fatalf("depyramidize: %v\n%s", err, o)
	}
	src := slideICC(t, in)
	for _, c := range []struct {
		name string
		args []string
		in   string
	}{
		{"transcode", []string{"transcode", "--codec", "jpeg2000"}, in},
		{"pyramidize", []string{"pyramidize"}, flat},
		{"sparsify", []string{"sparsify"}, in},
	} {
		for _, choice := range []string{"embed", "ignore", "apply"} {
			out := filepath.Join(dir, c.name+"-"+choice+".svs")
			o, err := runCLI(bin, append(c.args, "--icc", choice, "-f", "-o", out, c.in)...)
			if choice == "apply" && c.name != "transcode" {
				if err == nil || !strings.Contains(o, "--icc apply converts the pixels") {
					t.Errorf("%s --icc apply: want the refusal, got %v\n%s", c.name, err, o)
				}
				continue
			}
			if err != nil {
				t.Fatalf("%s --icc %s: %v\n%s", c.name, choice, err, o)
			}
			want := 0
			if choice == "embed" {
				want = src
			}
			if n := slideICC(t, out); n != want {
				t.Errorf("%s --icc %s: profile %d bytes, want %d", c.name, choice, n, want)
			}
		}
	}
}
