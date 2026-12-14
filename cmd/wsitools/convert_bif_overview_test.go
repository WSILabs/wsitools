package main

import (
	"image"
	"image/color"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader/decoder"

	"github.com/wsilabs/wsitools/internal/source"
)

// withoutAssoc hides a source's associated images of the given types.
type withoutAssoc struct {
	source.Source
	hide map[string]bool
}

func (s withoutAssoc) Associated() []source.AssociatedImage {
	var out []source.AssociatedImage
	for _, a := range s.Source.Associated() {
		if !s.hide[a.Type()] {
			out = append(out, a)
		}
	}
	return out
}

func openFixture(t *testing.T, rel string) source.Source {
	t.Helper()
	src, err := source.Open(filepath.Join(testDir(t), rel))
	if err != nil {
		t.Skipf("fixture %s: %v", rel, err)
	}
	t.Cleanup(func() { src.Close() })
	return src
}

// TestBIFOverviewLabelInBand (wsitools#13): the source's label image fills the
// overview's label band (top third), where a BIF reader crops its label; an
// Aperio macro leaves that end dark. A carried camera photo gets no tissue
// map: where its scanned tissue sits isn't known.
func TestBIFOverviewLabelInBand(t *testing.T) {
	src := openFixture(t, "svs/CMU-1-Small-Region.svs")
	ov, err := buildBIFOverview(src)
	if err != nil {
		t.Fatal(err)
	}
	if ov.Probability != nil {
		t.Error("carried Aperio macro got a tissue map")
	}
	var label source.AssociatedImage
	for _, a := range src.Associated() {
		if a.Type() == "label" {
			label = a
		}
	}
	di, err := label.Decode(decoder.DecodeOptions{Format: decoder.PixelFormatRGB})
	if err != nil {
		t.Fatal(err)
	}
	bandH := bifOverviewH / 3
	want := fitTo(decoderToRGBA(di), bifOverviewW, bandH, color.RGBA{255, 255, 255, 255})
	for y := 0; y < bandH; y++ {
		for x := 0; x < bifOverviewW; x++ {
			o, p := (y*bifOverviewW+x)*3, want.PixOffset(x, y)
			if ov.RGB[o] != want.Pix[p] || ov.RGB[o+1] != want.Pix[p+1] || ov.RGB[o+2] != want.Pix[p+2] {
				t.Fatalf("label band px (%d,%d) isn't the source label", x, y)
			}
		}
	}
}

// TestBIFOverviewSynthesizedTissueMap (wsitools#13): with no whole-slide photo
// the overview is synthesized, and its tissue map comes from the pyramid
// thumbnail placed where the thumbnail is drawn: nothing in the label band,
// tissue only where the overview shows the slide's content, and stained
// tissue (darker than the glass) mostly covered.
func TestBIFOverviewSynthesizedTissueMap(t *testing.T) {
	src := withoutAssoc{openFixture(t, "svs/CMU-1-Small-Region.svs"), map[string]bool{"overview": true, "macro": true}}
	ov, err := buildBIFOverview(src)
	if err != nil {
		t.Fatal(err)
	}
	if len(ov.Probability) != bifOverviewW*bifOverviewH {
		t.Fatalf("tissue map len %d, want %d", len(ov.Probability), bifOverviewW*bifOverviewH)
	}
	bandH := bifOverviewH / 3
	var tissue, onWhite, dark, darkCovered int
	for y := 0; y < bifOverviewH; y++ {
		for x := 0; x < bifOverviewW; x++ {
			i := y*bifOverviewW + x
			p := ov.Probability[i]
			r, g, b := ov.RGB[3*i], ov.RGB[3*i+1], ov.RGB[3*i+2]
			if y < bandH {
				if p != 0 {
					t.Fatalf("tissue map marks label band px (%d,%d)", x, y)
				}
				continue
			}
			if p >= 128 {
				tissue++
				if r == 255 && g == 255 && b == 255 {
					onWhite++
				}
			}
			if int(r)+int(g)+int(b) < 3*180 { // clearly stained
				dark++
				if p >= 128 {
					darkCovered++
				}
			}
		}
	}
	if tissue == 0 || dark == 0 {
		t.Fatalf("tissue px %d, stained px %d: expected both", tissue, dark)
	}
	if float64(onWhite) > 0.02*float64(tissue) {
		t.Errorf("%d of %d tissue-map px lie on the white letterbox", onWhite, tissue)
	}
	if float64(darkCovered) < 0.95*float64(dark) {
		t.Errorf("tissue map covers %d of %d stained px", darkCovered, dark)
	}
}

// TestBIFOverviewCarriesBIFTissueMap: a DP 200 BIF source's own tissue map is
// carried, aligned with its (identically fitted) overview, pixel for pixel.
func TestBIFOverviewCarriesBIFTissueMap(t *testing.T) {
	src := openFixture(t, "bif/Ventana-1.bif")
	ov, err := buildBIFOverview(src)
	if err != nil {
		t.Fatal(err)
	}
	var p source.AssociatedImage
	for _, a := range src.Associated() {
		if a.Type() == "probability" {
			p = a
		}
	}
	if p == nil {
		t.Skip("fixture has no Probability_Image")
	}
	if p.Size() != (image.Point{X: bifOverviewW, Y: bifOverviewH}) {
		t.Skipf("fixture map is %v, not the DP 200 overview size", p.Size())
	}
	di, err := p.Decode(decoder.DecodeOptions{Format: decoder.PixelFormatRGB})
	if err != nil {
		t.Fatal(err)
	}
	if len(ov.Probability) != bifOverviewW*bifOverviewH {
		t.Fatalf("tissue map len %d", len(ov.Probability))
	}
	for y := 0; y < bifOverviewH; y++ {
		for x := 0; x < bifOverviewW; x++ {
			if got, want := ov.Probability[y*bifOverviewW+x], di.Pix[y*di.Stride+x*3]; got != want {
				t.Fatalf("tissue map px (%d,%d) = %d, source %d", x, y, got, want)
			}
		}
	}
}
