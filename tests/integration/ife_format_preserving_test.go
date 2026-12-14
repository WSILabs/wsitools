//go:build integration

package integration

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ifeFrom makes an IFE from the CMU fixture with the given tile codec.
func ifeFrom(t *testing.T, bin, codecName string) string {
	t.Helper()
	src := filepath.Join(testdir(t), "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(src); err != nil {
		t.Skipf("fixture missing: %v", err)
	}
	out := filepath.Join(t.TempDir(), codecName+".iris")
	runWSI(t, bin, "convert", "--to", "ife", "--codec", codecName, "-q", "-f", "-o", out, src)
	return out
}

// TestIFEFormatPreserving: downsample and crop of an IFE write an IFE, in the
// source's codec (IFE holds one per file), with the same pixels as the
// equivalent convert --to ife (they share writeIFE).
func TestIFEFormatPreserving(t *testing.T) {
	bin := buildOnce(t)
	for _, codecName := range []string{"jpeg", "avif"} {
		t.Run(codecName, func(t *testing.T) {
			src := ifeFrom(t, bin, codecName)
			dir := t.TempDir()
			for _, c := range []struct {
				name          string
				cmd, convArgs []string
				mag, l0Size   string
			}{
				{"downsample", []string{"downsample", "--factor", "2"}, []string{"--factor", "2"}, "10x", "1110 × 1483"},
				{"crop", []string{"crop", "--rect", "300,200,1500,1100"}, []string{"--rect", "300,200,1500,1100"}, "20x", "1500 × 1100"},
			} {
				out := filepath.Join(dir, c.name+".iris")
				ref := filepath.Join(dir, c.name+"-ref.iris")
				runWSI(t, bin, append(append(c.cmd, "-q", "-f", "-o", out), src)...)
				runWSI(t, bin, append(append([]string{"convert", "--to", "ife", "-q", "-f", "-o", ref}, c.convArgs...), src)...)
				info := runWSI(t, bin, "info", out)
				for _, want := range []string{"Format:  ife", "Magnification: " + c.mag, "L0  " + c.l0Size, "  " + codecName + "  "} {
					if !strings.Contains(info, want) {
						t.Errorf("%s: info missing %q:\n%s", c.name, want, info)
					}
				}
				if got, want := pixelHash(t, bin, out), pixelHash(t, bin, ref); got != want {
					t.Errorf("%s: pixel hash %s, want convert --to ife's %s", c.name, got, want)
				}
			}
		})
	}
}

// TestIFELosslessCrop: crop --lossless of an IFE snaps to the 256px tile grid
// and copies the source's level-0 tiles verbatim, so the output's level 0 is
// pixel-identical to the source region; smaller levels are re-encoded in the
// source codec.
func TestIFELosslessCrop(t *testing.T) {
	bin := buildOnce(t)
	for _, codecName := range []string{"jpeg", "avif"} {
		t.Run(codecName, func(t *testing.T) {
			src := ifeFrom(t, bin, codecName)
			out := filepath.Join(t.TempDir(), "ll.iris")
			// Snaps to 256,0 1792x1536.
			runWSI(t, bin, "crop", "--lossless", "--rect", "300,200,1500,1100", "-q", "-f", "-o", out, src)
			info := runWSI(t, bin, "info", out)
			for _, want := range []string{"Format:  ife", "L0  1792 × 1536", "  " + codecName + "  "} {
				if !strings.Contains(info, want) {
					t.Errorf("info missing %q:\n%s", want, info)
				}
			}
			if !bytes.Equal(regionPNG(t, bin, out, 0, 0, 1792, 1536), regionPNG(t, bin, src, 256, 0, 1792, 1536)) {
				t.Error("lossless crop's level 0 differs from the source region")
			}
		})
	}
}

// TestIFEDeterministic: the re-encode paths give byte-identical IFE files run to
// run (the encoder pool finishes tiles out of order; the writer's layout must
// not depend on that).
func TestIFEDeterministic(t *testing.T) {
	bin := buildOnce(t)
	src := ifeFrom(t, bin, "avif")
	dir := t.TempDir()
	for _, c := range []struct {
		name string
		args []string
	}{
		{"convert-jpeg", []string{"convert", "--to", "ife", "--codec", "jpeg"}},
		{"downsample", []string{"downsample", "--factor", "2"}},
		{"crop-lossless", []string{"crop", "--lossless", "--rect", "300,200,1500,1100"}},
	} {
		var first []byte
		for run := 0; run < 3; run++ {
			out := filepath.Join(dir, fmt.Sprintf("%s-%d.iris", c.name, run))
			runWSI(t, bin, append(append(c.args, "-q", "-f", "-o", out), src)...)
			b, err := os.ReadFile(out)
			if err != nil {
				t.Fatal(err)
			}
			if run == 0 {
				first = b
			} else if !bytes.Equal(b, first) {
				t.Errorf("%s: run %d differs from run 0", c.name, run)
			}
		}
	}
}
