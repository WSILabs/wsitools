//go:build integration

package integration

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WSILabs/dicom/pkg/tag"
	"github.com/wsilabs/wsireader"
)

// TestDICOMJPEGXL (wsitools#214): --codec jpegxl into DICOM writes lossy
// JPEG XL coded in RGB, not XYB (the WSM image lists no XYB Photometric
// Interpretation), as JPEG XL (.112), labeled RGB and lossy
// (ISO_18181_1); --quality 100 writes JPEG XL Lossless (.110), RGB. Both
// stay lossy "01" and list the JPEG source's step first (wsitools#227).
func TestDICOMJPEGXL(t *testing.T) {
	bin := buildOnce(t)
	in := filepath.Join(testdir(t), "svs/CMU-1-Small-Region.svs")
	if _, err := os.Stat(in); err != nil {
		t.Skip("CMU-1-Small-Region.svs missing")
	}
	dir := t.TempDir()
	for _, c := range []struct {
		name, quality, ts, lossy, method string
	}{
		// The JPEG source's step comes first (wsitools#227).
		{"lossy", "85", "1.2.840.10008.1.2.4.112", "01", `ISO_10918_1\ISO_18181_1`},
		// Lossless output of a lossy source stays "01", listing the
		// source's step.
		{"lossless", "100", "1.2.840.10008.1.2.4.110", "01", "ISO_10918_1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := filepath.Join(dir, c.name)
			if o, err := runCLI(bin, "convert", "--to", "dicom", "--codec", "jpegxl", "--quality", c.quality, "-o", out, in); err != nil {
				t.Fatalf("%v\n%s", err, o)
			}
			ts := dcmStrings(t, out, tag.TransferSyntaxUID, false)
			photo := dcmStrings(t, out, tag.PhotometricInterpretation, false)
			lossy := dcmStrings(t, out, tag.LossyImageCompression, false)
			method := dcmValues(t, out, tag.LossyImageCompressionMethod)
			pyramid := 0
			for name, v := range ts {
				if !strings.HasPrefix(v, "1.2.840.10008.1.2.4.11") {
					continue // an associated image (JPEG)
				}
				pyramid++
				if v != c.ts || photo[name] != "RGB" || lossy[name] != c.lossy || method[name] != c.method {
					t.Errorf("%s: transfer syntax %s, %s, lossy %q %q; want %s, RGB, %q %q",
						name, v, photo[name], lossy[name], method[name], c.ts, c.lossy, c.method)
				}
			}
			if pyramid == 0 {
				t.Fatalf("no JPEG XL instance among %v", ts)
			}
			if o, err := runCLI(bin, "validate", out); err != nil {
				t.Errorf("validate: %v\n%s", err, o)
			}
		})
	}
}

// TestDICOMReversible (wsitools#214): --codec jpegxl --reversible archives
// a DICOM slide's JPEG frames as JPEG XL JPEG Recompression (.111),
// labeled as the JPEGs (Photometric the source's, YBR_FULL_422 for its
// YBR_FULL; lossy ISO_10918_1) with its provenance in Derivation
// Description, and --codec jpeg --reversible restores every frame byte for
// byte as JPEG Baseline.
func TestDICOMReversible(t *testing.T) {
	bin := buildOnce(t)
	for _, name := range []string{"Leica-4", "scan_621_grundium_dicom"} {
		t.Run(name, func(t *testing.T) {
			in := filepath.Join(testdir(t), "dicom", name)
			if _, err := os.Stat(in); err != nil {
				t.Skipf("%s missing", name)
			}
			dir := t.TempDir()
			archive, restored := filepath.Join(dir, "archive"), filepath.Join(dir, "restored")
			if o, err := runCLI(bin, "convert", "--to", "dicom", "--codec", "jpegxl", "--reversible", "-o", archive, in); err != nil {
				t.Fatalf("archive: %v\n%s", err, o)
			}
			ts := dcmStrings(t, archive, tag.TransferSyntaxUID, false)
			photo := dcmStrings(t, archive, tag.PhotometricInterpretation, false)
			lossy := dcmStrings(t, archive, tag.LossyImageCompression, false)
			method := dcmStrings(t, archive, tag.LossyImageCompressionMethod, false)
			deriv := dcmStrings(t, archive, tag.DerivationDescription, false)
			levels := 0
			for f, v := range ts {
				if v != "1.2.840.10008.1.2.4.111" {
					continue // an associated image, as stored
				}
				levels++
				if photo[f] != "YBR_FULL_422" && photo[f] != "RGB" {
					t.Errorf("%s: Photometric %s", f, photo[f])
				}
				if lossy[f] != "01" || method[f] != "ISO_10918_1" {
					t.Errorf("%s: lossy %q %q, want 01 ISO_10918_1", f, lossy[f], method[f])
				}
				if !strings.Contains(deriv[f], "transcode reversible-jpegxl") {
					t.Errorf("%s: Derivation Description %q", f, deriv[f])
				}
			}
			if levels == 0 {
				t.Fatalf("no JPEG XL JPEG Recompression instance among %v", ts)
			}
			if m := marksOf(t, bin, archive); m.provenance == "" || m.levels != levels || m.validated == "" || !m.ok {
				t.Errorf("archive marks %+v, want %d levels", m, levels)
			}
			if name == "Leica-4" {
				checkDICOMArchiveCopies(t, bin, in, archive, dir, levels)
			}
			if o, err := runCLI(bin, "convert", "--to", "dicom", "--codec", "jpeg", "--reversible", "-o", restored, archive); err != nil {
				t.Fatalf("restore: %v\n%s", err, o)
			}
			for f, v := range dcmStrings(t, restored, tag.TransferSyntaxUID, false) {
				if strings.HasPrefix(v, "1.2.840.10008.1.2.4.11") {
					t.Errorf("%s: restored transfer syntax %s", f, v)
				}
			}
			s, err := wsireader.OpenFile(in)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			r, err := wsireader.OpenFile(restored)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			sl, rl := s.Default().Levels, r.Default().Levels
			if len(rl) != len(sl) {
				t.Fatalf("%d restored levels, the source %d", len(rl), len(sl))
			}
			for i := range sl {
				if rl[i].Compression != wsireader.CompressionJPEG {
					t.Fatalf("L%d: restored %s", i, rl[i].Compression)
				}
				g := sl[i].Grid
				for y := range g.H {
					for x := range g.W {
						if !bytes.Equal(body(t, &rl[i], x, y), body(t, &sl[i], x, y)) {
							t.Fatalf("L%d (%d,%d): the restored frame isn't the source's", i, x, y)
						}
					}
				}
			}
		})
	}
}

// checkDICOMArchiveCopies (wsitools#214): a DICOM archive copied into DICOM
// stays JPEG XL JPEG Recompression, marked as an archive; a copy into TIFF,
// --reversible into another format, archiving JPEG 2000 frames and
// restoring a slide that isn't an archive are refused; the dry run reports
// the archive, with no output estimate.
func checkDICOMArchiveCopies(t *testing.T, bin, in, archive, dir string, levels int) {
	t.Helper()
	cp := filepath.Join(dir, "copy")
	if o, err := runCLI(bin, "convert", "--to", "dicom", "-o", cp, archive); err != nil {
		t.Fatalf("copy: %v\n%s", err, o)
	}
	n := 0
	for _, v := range dcmStrings(t, cp, tag.TransferSyntaxUID, false) {
		if v == "1.2.840.10008.1.2.4.111" {
			n++
		}
	}
	if n != levels {
		t.Errorf("the copy has %d JPEG XL JPEG Recompression instances, want %d", n, levels)
	}
	if m := marksOf(t, bin, cp); m.levels != levels {
		t.Errorf("the copy's marks %+v, want %d levels", m, levels)
	}

	jp2k := filepath.Join(testdir(t), "dicom", "3DHISTECH-JP2K")
	for _, c := range []struct {
		what string
		args []string
		want string
	}{
		{"a copy into TIFF", []string{"convert", "--to", "tiff", "-o", filepath.Join(dir, "c.tiff"), archive}, "can't keep it restorable"},
		{"--reversible into TIFF", []string{"convert", "--to", "tiff", "--codec", "jpegxl", "--reversible", "-o", filepath.Join(dir, "r.tiff"), in}, "as dicom only"},
		{"archiving JPEG 2000", []string{"convert", "--to", "dicom", "--codec", "jpegxl", "--reversible", "-o", filepath.Join(dir, "j"), jp2k}, "archives JPEG frames"},
		{"restoring a non-archive", []string{"convert", "--to", "dicom", "--codec", "jpeg", "--reversible", "-o", filepath.Join(dir, "n"), in}, "isn't one"},
	} {
		if c.what == "archiving JPEG 2000" {
			if _, err := os.Stat(jp2k); err != nil {
				continue
			}
		}
		o, err := runCLI(bin, c.args...)
		if err == nil || !strings.Contains(o, c.want) {
			t.Errorf("%s: %v\n%s", c.what, err, o)
		}
	}

	o, err := runCLI(bin, "convert", "--to", "dicom", "--codec", "jpegxl", "--reversible", "--dry-run", "--json", "-o", filepath.Join(dir, "dry"), in)
	if err != nil {
		t.Fatalf("dry run: %v\n%s", err, o)
	}
	var rep struct {
		Kind                 string            `json:"kind"`
		Levels               []json.RawMessage `json:"levels"`
		EstimatedBytes       int64             `json:"estimated_bytes"`
		EstimatedOutputBytes *int64            `json:"estimated_output_bytes"`
	}
	i := strings.Index(o, "{")
	if i < 0 {
		t.Fatalf("no dry run JSON:\n%s", o)
	}
	if err := json.NewDecoder(strings.NewReader(o[i:])).Decode(&rep); err != nil {
		t.Fatalf("dry run JSON: %v\n%s", err, o)
	}
	if rep.Kind != "reversible" || len(rep.Levels) != levels || rep.EstimatedBytes <= 0 || rep.EstimatedOutputBytes != nil {
		t.Errorf("dry run %+v", rep)
	}
	if _, err := os.Stat(filepath.Join(dir, "dry")); err == nil {
		t.Error("the dry run wrote its output")
	}
}

// TestDICOMJPEGXLXYB (wsitools#230): XYB in DICOM is opt-in until DICOM CP
// 2693 is final. --codec jpegxl --quality xyb=true codes lossy frames in
// XYB, labeled .112 / XYB, which validate warns of (provisional-value); a
// copy of XYB-coded JPEG XL tiles is refused unless xyb=true, which labels
// them XYB; lossless can't be XYB.
func TestDICOMJPEGXLXYB(t *testing.T) {
	bin := buildOnce(t)
	in := filepath.Join(testdir(t), "svs/CMU-1-Small-Region.svs")
	if _, err := os.Stat(in); err != nil {
		t.Skip("CMU-1-Small-Region.svs missing")
	}
	dir := t.TempDir()
	checkXYB := func(t *testing.T, out string) {
		t.Helper()
		photo := dcmStrings(t, out, tag.PhotometricInterpretation, false)
		n := 0
		for f, ts := range dcmStrings(t, out, tag.TransferSyntaxUID, false) {
			if ts != "1.2.840.10008.1.2.4.112" {
				continue // an associated image
			}
			n++
			if photo[f] != "XYB" {
				t.Errorf("%s: Photometric %s, want XYB", f, photo[f])
			}
		}
		if n == 0 {
			t.Fatal("no JPEG XL instance")
		}
	}

	xyb := filepath.Join(dir, "xyb")
	o, err := runCLI(bin, "convert", "--to", "dicom", "--codec", "jpegxl", "--quality", "xyb=true", "-o", xyb, in)
	if err != nil {
		t.Fatalf("%v\n%s", err, o)
	}
	if !strings.Contains(o, "CP 2693") {
		t.Errorf("no XYB warning:\n%s", o)
	}
	checkXYB(t, xyb)
	if o, err := runCLI(bin, "validate", xyb); err != nil || !strings.Contains(o, "provisional-value") {
		t.Errorf("validate: %v, want a provisional-value warning\n%s", err, o)
	}

	tiff := filepath.Join(dir, "xyb.tiff") // lossy JPEG XL in TIFF is XYB by default
	if o, err := runCLI(bin, "convert", "--to", "tiff", "--codec", "jpegxl", "--quality", "85", "-o", tiff, in); err != nil {
		t.Fatalf("%v\n%s", err, o)
	}
	for _, src := range []string{xyb, tiff} {
		name := filepath.Base(src)
		if o, err := runCLI(bin, "convert", "--to", "dicom", "-o", filepath.Join(dir, name+"-copy"), src); err == nil || !strings.Contains(o, "--quality xyb=true") {
			t.Errorf("a copy of %s's XYB tiles wasn't refused with the hint: %v\n%s", name, err, o)
		}
		out := filepath.Join(dir, name+"-xyb")
		if o, err := runCLI(bin, "convert", "--to", "dicom", "--quality", "xyb=true", "-o", out, src); err != nil {
			t.Fatalf("copy of %s with xyb=true: %v\n%s", name, err, o)
		}
		checkXYB(t, out)
	}

	if o, err := runCLI(bin, "convert", "--to", "dicom", "--codec", "jpegxl", "--quality", "q=100,xyb=true", "-o", filepath.Join(dir, "l"), in); err == nil || !strings.Contains(o, "lossless") {
		t.Errorf("lossless XYB: %v\n%s", err, o)
	}
}
