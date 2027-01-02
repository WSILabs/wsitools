//go:build integration

package integration

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
)

// associatedKinds lists path's associated images, as info names them.
func associatedKinds(t *testing.T, path string) []string {
	t.Helper()
	s, err := wsireader.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var out []string
	for _, a := range s.AssociatedImages() {
		out = append(out, string(a.Type()))
	}
	slices.Sort(out)
	return out
}

// thumbnailSize is path's thumbnail size, or zero.
func thumbnailSize(t *testing.T, path string) wsireader.Size {
	t.Helper()
	s, err := wsireader.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, a := range s.AssociatedImages() {
		if a.Type() == wsireader.AssociatedThumbnail {
			return a.Size()
		}
	}
	return wsireader.Size{}
}

// TestDropAssociated (wsitools#132): --drop-associated leaves out the named
// associated images and keeps the rest, in every target and command that
// writes them; an SVS always gets a thumbnail, one rendered from the
// pyramid when the source's is left out (wsitools#197); a BIF written
// with --no-associated, or with its label and overview dropped, builds its
// overview from the pyramid, with a blank label band.
func TestDropAssociated(t *testing.T) {
	bin := buildOnce(t)
	in := filepath.Join(testdir(t), "svs/CMU-1-Small-Region.svs")
	if _, err := os.Stat(in); err != nil {
		t.Skip("CMU-1-Small-Region.svs missing")
	}
	if got := associatedKinds(t, in); !slices.Equal(got, []string{"label", "overview", "thumbnail"}) {
		t.Fatalf("source has %v", got)
	}
	dir := t.TempDir()
	kept := []string{"overview", "thumbnail"}

	for _, c := range []struct {
		name string
		args []string
		out  string
	}{
		{"convert svs", []string{"convert", "--to", "svs"}, "c.svs"},
		{"convert tiff", []string{"convert", "--to", "tiff"}, "c.tiff"},
		{"convert ome-tiff", []string{"convert", "--to", "ome-tiff"}, "c.ome.tiff"},
		{"convert cog-wsi", []string{"convert", "--to", "cog-wsi"}, "c.cog.tiff"},
		{"convert dicom", []string{"convert", "--to", "dicom"}, "c-dicom"},
		{"convert ife", []string{"convert", "--to", "ife"}, "c.iris"},
		{"convert reencode", []string{"convert", "--to", "tiff", "--codec", "jpeg"}, "r.tiff"},
		{"convert factor dicom", []string{"convert", "--to", "dicom", "--factor", "2"}, "f-dicom"},
		{"crop", []string{"crop", "--rect", "0,0,1000,1000"}, "crop.svs"},
		{"crop lossless", []string{"crop", "--lossless", "--rect", "0,0,1000,1000"}, "cropl.svs"},
		{"downsample", []string{"downsample"}, "d.svs"},
		{"sparsify", []string{"sparsify"}, "s.svs"},
		{"depyramidize", []string{"depyramidize"}, "p.svs"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := filepath.Join(dir, c.out)
			args := append(append([]string{}, c.args...), "--drop-associated", "label", "-o", out, in)
			if o, err := runCLI(bin, args...); err != nil {
				t.Fatalf("%v\n%s", err, o)
			}
			if got := associatedKinds(t, out); !slices.Equal(got, kept) {
				t.Errorf("associated images %v, want %v", got, kept)
			}
			if o, err := runCLI(bin, "validate", out); err != nil {
				t.Errorf("validate: %v\n%s", err, o)
			}
		})
	}

	t.Run("thumbnail into tiff", func(t *testing.T) {
		out := filepath.Join(dir, "nothumb.tiff")
		if o, err := runCLI(bin, "convert", "--to", "tiff", "--drop-associated", "thumbnail", "-o", out, in); err != nil {
			t.Fatalf("%v\n%s", err, o)
		}
		if got := associatedKinds(t, out); !slices.Equal(got, []string{"label", "overview"}) {
			t.Errorf("associated images %v", got)
		}
	})

	t.Run("svs keeps a thumbnail", func(t *testing.T) {
		src := thumbnailSize(t, in)
		for _, c := range []struct {
			name  string
			args  []string
			kinds []string
		}{
			{"convert drop", []string{"convert", "--to", "svs", "--drop-associated", "thumbnail"}, []string{"label", "overview", "thumbnail"}},
			{"convert none", []string{"convert", "--to", "svs", "--no-associated"}, []string{"thumbnail"}},
			{"factor drop", []string{"convert", "--to", "svs", "--factor", "2", "--drop-associated", "thumbnail,label"}, []string{"overview", "thumbnail"}},
			{"crop drop", []string{"crop", "--rect", "0,0,1000,1000", "--drop-associated", "thumbnail"}, []string{"label", "overview", "thumbnail"}},
			{"crop lossless none", []string{"crop", "--lossless", "--rect", "0,0,1000,1000", "--no-associated"}, []string{"thumbnail"}},
			{"downsample drop", []string{"downsample", "--drop-associated", "thumbnail"}, []string{"label", "overview", "thumbnail"}},
			{"depyramidize none", []string{"depyramidize", "--no-associated"}, []string{"thumbnail"}},
			{"sparsify crop drop", []string{"sparsify", "--rect", "0,0,1000,500", "--drop-associated", "thumbnail"}, []string{"label", "overview", "thumbnail"}},
			{"sparsify crop none", []string{"sparsify", "--rect", "0,0,1000,500", "--no-associated"}, []string{"thumbnail"}},
		} {
			out := filepath.Join(dir, "thumb-"+strings.ReplaceAll(c.name, " ", "-")+".svs")
			o, err := runCLI(bin, append(c.args, "-o", out, in)...)
			if err != nil {
				t.Errorf("%s: %v\n%s", c.name, err, o)
				continue
			}
			// Asked to leave the thumbnail out, and it's kept: say so
			// (wsitools#264).
			if !strings.Contains(o, "note: an SVS always has a thumbnail") {
				t.Errorf("%s: no note that the thumbnail is kept:\n%s", c.name, o)
			}
			if got := associatedKinds(t, out); !slices.Equal(got, c.kinds) {
				t.Errorf("%s: associated images %v, want %v", c.name, got, c.kinds)
			}
			if c.name == "convert drop" && thumbnailSize(t, out) == src {
				t.Errorf("%s: the thumbnail is the source's size %v, want one rendered from the pyramid", c.name, src)
			}
			// A crop's thumbnail shows the crop (wider than tall here), not
			// the whole, taller slide.
			if strings.HasPrefix(c.name, "sparsify crop") {
				if sz := thumbnailSize(t, out); sz.W <= sz.H {
					t.Errorf("%s: thumbnail %v, want the crop's landscape shape", c.name, sz)
				}
			}
		}
	})

	t.Run("svs no note unasked", func(t *testing.T) {
		out := filepath.Join(dir, "thumb-label.svs")
		o, err := runCLI(bin, "convert", "--to", "svs", "--drop-associated", "label", "-o", out, in)
		if err != nil {
			t.Fatalf("%v\n%s", err, o)
		}
		if strings.Contains(o, "always has a thumbnail") {
			t.Errorf("a note about the thumbnail nobody asked to leave out:\n%s", o)
		}
	})

	t.Run("refusals", func(t *testing.T) {
		for _, c := range []struct {
			args []string
			want string
		}{
			{[]string{"convert", "--to", "tiff", "--drop-associated", "barcode"}, "unknown associated image"},
			{[]string{"convert", "--to", "tiff", "--drop-associated", "label", "--no-associated"}, "can't be used together"},
		} {
			out := filepath.Join(dir, "refused"+filepath.Ext(c.args[2]))
			o, err := runCLI(bin, append(c.args, "-o", out, in)...)
			if err == nil || !strings.Contains(o, c.want) {
				t.Errorf("%v: err %v, output %q; want a refusal saying %q", c.args, err, o, c.want)
			}
		}
	})

	t.Run("bif", func(t *testing.T) {
		label := func(name string, flags ...string) []byte {
			out := filepath.Join(dir, name+".bif")
			if o, err := runCLI(bin, append(append([]string{"convert", "--to", "bif"}, flags...), "-o", out, in)...); err != nil {
				t.Fatalf("%v\n%s", err, o)
			}
			png := filepath.Join(dir, name+"-label.png")
			if o, err := runCLI(bin, "extract", "--type", "label", "-o", png, out); err != nil {
				t.Fatalf("extract: %v\n%s", err, o)
			}
			b, err := os.ReadFile(png)
			if err != nil {
				t.Fatal(err)
			}
			return b
		}
		full := label("full")
		none := label("none", "--no-associated")
		dropped := label("dropped", "--drop-associated", "label,overview")
		if !bytes.Equal(none, dropped) {
			t.Error("--no-associated and --drop-associated label,overview give different label bands")
		}
		if bytes.Equal(full, none) || len(none) > len(full)/10 {
			t.Errorf("--no-associated label band is %d bytes, the source's label in it %d: want it blank", len(none), len(full))
		}
	})
}
