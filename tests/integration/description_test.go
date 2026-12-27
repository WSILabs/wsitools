//go:build integration

package integration

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDescription (wsitools#135): --description is written where each
// target keeps one, by every command that writes slides, and refused for
// targets with no place for it.
func TestDescription(t *testing.T) {
	bin := buildOnce(t)
	in := filepath.Join(testdir(t), "svs/CMU-1-Small-Region.svs")
	if _, err := os.Stat(in); err != nil {
		t.Skip("CMU-1-Small-Region.svs missing")
	}
	dir := t.TempDir()
	const text = "H&E; recut"

	// descriptions are out's ImageDescriptions, as dump-ifds --raw prints them.
	descriptions := func(t *testing.T, out string) string {
		t.Helper()
		o, err := runCLI(bin, "dump-ifds", "--raw", "--raw-full", out)
		if err != nil {
			t.Fatalf("dump-ifds: %v\n%s", err, o)
		}
		var b strings.Builder
		for _, l := range strings.Split(o, "\n") {
			if strings.Contains(l, "(ImageDescription)") {
				b.WriteString(l + "\n")
			}
		}
		return b.String()
	}

	for _, c := range []struct {
		name string
		args []string
		out  string
		want []string // in the ImageDescriptions
	}{
		{"convert svs", []string{"convert", "--to", "svs"}, "c.svs", []string{"Q=30;" + text + ";Aperio Image Library v10.0.51", "-> 574x768 - ;" + text}},
		{"convert tiff", []string{"convert", "--to", "tiff"}, "c.tiff", []string{`description=\"` + text + `\"`}},
		{"convert cog-wsi", []string{"convert", "--to", "cog-wsi"}, "c.cog.tiff", []string{`description=\"` + text + `\"`}},
		{"convert ome-tiff", []string{"convert", "--to", "ome-tiff"}, "c.ome.tiff", []string{"<Description>H&amp;E; recut</Description>"}},
		{"crop", []string{"crop", "--rect", "0,0,1000,1000"}, "crop.svs", []string{"Q=85;" + text + ";Aperio Image Library v11.2.1", "1000x1000 -> "}},
		{"crop lossless", []string{"crop", "--lossless", "--rect", "0,0,1000,1000"}, "cropl.svs", []string{";" + text + ";Aperio Image Library v11.2.1"}},
		{"downsample", []string{"downsample"}, "d.svs", []string{";" + text + ";", "1110x1483 -> 574x768 - ;" + text}},
		{"convert factor", []string{"convert", "--to", "tiff", "--factor", "2"}, "f.tiff", []string{`description=\"` + text + `\"`}},
		{"sparsify", []string{"sparsify"}, "s.svs", []string{";" + text + ";"}},
		{"depyramidize", []string{"depyramidize"}, "p.svs", []string{";" + text + ";"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := filepath.Join(dir, c.out)
			args := append(append([]string{}, c.args...), "--description", text, "-o", out, in)
			if o, err := runCLI(bin, args...); err != nil {
				t.Fatalf("%v\n%s", err, o)
			}
			got := descriptions(t, out)
			for _, w := range c.want {
				if !strings.Contains(got, w) {
					t.Errorf("no %q in\n%s", w, got)
				}
			}
			if o, err := runCLI(bin, "validate", out); err != nil {
				t.Errorf("validate: %v\n%s", err, o)
			}
		})
	}

	t.Run("dicom", func(t *testing.T) {
		out := filepath.Join(dir, "dicom")
		if o, err := runCLI(bin, "convert", "--to", "dicom", "--description", text, "-o", out, in); err != nil {
			t.Fatalf("%v\n%s", err, o)
		}
		files, _ := filepath.Glob(filepath.Join(out, "*"))
		if len(files) == 0 {
			t.Fatal("no instances written")
		}
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			// Image Comments (0020,4000), LT: the tag, then the value.
			if i := bytes.Index(b, []byte{0x20, 0x00, 0x00, 0x40}); i < 0 || !bytes.Contains(b[i:], []byte(text)) {
				t.Errorf("%s: no Image Comments %q", filepath.Base(f), text)
			}
		}
	})

	t.Run("without", func(t *testing.T) {
		out := filepath.Join(dir, "plain.svs")
		if o, err := runCLI(bin, "convert", "--to", "svs", "-o", out, in); err != nil {
			t.Fatalf("%v\n%s", err, o)
		}
		if got := descriptions(t, out); strings.Contains(got, " -> ") {
			t.Errorf("the thumbnail got a description without --description:\n%s", got)
		}
	})

	t.Run("refusals", func(t *testing.T) {
		for _, c := range []struct {
			args []string
			want string
		}{
			{[]string{"convert", "--to", "dzi", "--description", text}, "no place for a description"},
			{[]string{"convert", "--to", "bif", "--description", text}, "no place for a description"},
			{[]string{"convert", "--to", "ife", "--description", text}, "no place for a description"},
			{[]string{"convert", "--to", "dicom", "--anonymous", "--description", text}, "--anonymous"},
			{[]string{"convert", "--to", "svs", "--description", "a|b"}, "can't contain"},
		} {
			out := filepath.Join(dir, "refused")
			o, err := runCLI(bin, append(c.args, "-o", out, in)...)
			if err == nil || !strings.Contains(o, c.want) {
				t.Errorf("%v: err %v, output %q; want a refusal saying %q", c.args, err, o, c.want)
			}
		}
	})
}
