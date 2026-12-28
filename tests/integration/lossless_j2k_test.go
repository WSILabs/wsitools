//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WSILabs/dicom/pkg/tag"
	"github.com/wsilabs/wsireader"
)

// TestKeepLosslessJPEG2000 (wsitools#218): crop, downsample, convert
// --factor and pyramidize keep a lossless JPEG 2000 slide lossless (JPEG
// 2000 Lossless, .90, in DICOM; reversible JPEG 2000 in TIFF) where they
// made it lossy before; a lossless HTJ2K slide, which wsitools can't
// encode losslessly, is refused with a way to keep it lossless, which
// works.
func TestKeepLosslessJPEG2000(t *testing.T) {
	bin := buildOnce(t)
	jp2k := filepath.Join(testdir(t), "dicom", "3DHISTECH-JP2K") // lossless (5/3)
	htj2k := filepath.Join(testdir(t), "dicom", "3DHISTECH-HTJ2K")
	if _, err := os.Stat(jp2k); err != nil {
		t.Skip("3DHISTECH-JP2K missing")
	}
	dir := t.TempDir()
	lossless := func(t *testing.T, out string) {
		t.Helper()
		n := 0
		for f, v := range dcmStrings(t, out, tag.TransferSyntaxUID, false) {
			if !strings.HasPrefix(f, "level-") {
				continue
			}
			n++
			if v != "1.2.840.10008.1.2.4.90" {
				t.Errorf("%s: transfer syntax %s, want JPEG 2000 Lossless (.90)", f, v)
			}
		}
		if n == 0 {
			t.Fatal("no level instance")
		}
	}
	for _, c := range []struct {
		name string
		args []string
	}{
		{"crop", []string{"crop", "--rect", "100,100,1200,1200"}},
		{"downsample", []string{"downsample"}},
		{"convert --factor", []string{"convert", "--to", "dicom", "--factor", "2"}},
		{"pyramidize", []string{"pyramidize", "--level-ratio", "2"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := filepath.Join(dir, strings.ReplaceAll(c.name, " ", "-"))
			if o, err := runCLI(bin, append(append([]string{}, c.args...), "-o", out, jp2k)...); err != nil {
				t.Fatalf("%v\n%s", err, o)
			}
			lossless(t, out)
		})
	}

	t.Run("into tiff", func(t *testing.T) {
		out := filepath.Join(dir, "f2.tiff")
		if o, err := runCLI(bin, "convert", "--to", "tiff", "--factor", "2", "-o", out, jp2k); err != nil {
			t.Fatalf("%v\n%s", err, o)
		}
		s, err := wsireader.OpenFile(out)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		for i, l := range s.Default().Levels {
			if l.Compression != wsireader.CompressionJP2K {
				t.Errorf("level %d: %s", i, l.Compression)
			}
		}
		o, err := runCLI(bin, "info", out)
		if err != nil || strings.Count(o, "lossless") < len(s.Default().Levels) {
			t.Errorf("not every level lossless: %v\n%s", err, o)
		}
	})

	t.Run("lossless htj2k", func(t *testing.T) {
		if _, err := os.Stat(htj2k); err != nil {
			t.Skip("3DHISTECH-HTJ2K missing")
		}
		o, err := runCLI(bin, "crop", "--rect", "100,100,1200,1200", "-o", filepath.Join(dir, "ht"), htj2k)
		if err == nil || !strings.Contains(o, "lossless HTJ2K") || !strings.Contains(o, "reversible=true") {
			t.Fatalf("not refused with the hint: %v\n%s", err, o)
		}
		out := filepath.Join(dir, "ht-j2k")
		if o, err := runCLI(bin, "convert", "--to", "dicom", "--codec", "jpeg2000", "--quality", "reversible=true", "-o", out, htj2k); err != nil {
			t.Fatalf("the hint's convert: %v\n%s", err, o)
		}
		lossless(t, out)
	})
}
