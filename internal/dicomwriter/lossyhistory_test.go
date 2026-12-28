package dicomwriter

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/WSILabs/dicom/pkg/tag"

	"github.com/wsilabs/wsitools/internal/source"
)

// TestWithLossyHistory (wsitools#227): Lossy Image Compression stays "01"
// once any step was lossy, and Method and Ratio list every lossy step,
// earliest first; a recorded history copied with its frames is written as
// it is.
func TestWithLossyHistory(t *testing.T) {
	jpeg := ImageDescriptor{Lossy: true, LossyMethod: "ISO_10918_1", LossyRatio: 12}
	j2kLossless := ImageDescriptor{Lossy: false, LossyRatio: 2}
	for _, c := range []struct {
		name    string
		own     ImageDescriptor
		h       LossyHistory
		lossy   bool
		methods []string
		ratios  []float64
	}{
		{"lossless re-encode of a JPEG source", j2kLossless,
			LossyHistory{Lossy: true, Methods: []string{"ISO_10918_1"}, Ratios: []float64{15}},
			true, []string{"ISO_10918_1"}, []float64{15}},
		{"lossy re-encode of a JPEG source", jpeg,
			LossyHistory{Lossy: true, Methods: []string{"ISO_10918_1"}, Ratios: []float64{15}},
			true, []string{"ISO_10918_1", "ISO_10918_1"}, []float64{15, 12}},
		{"re-encode of a WebP source", j2kLossless,
			LossyHistory{Lossy: true, Methods: []string{MethodWebP}, Ratios: []float64{20}},
			true, []string{"WEBP"}, []float64{20}},
		{"re-encode of a lossless source", jpeg, LossyHistory{},
			true, []string{"ISO_10918_1"}, []float64{12}},
		{"lossless re-encode of a lossless source", j2kLossless, LossyHistory{},
			false, nil, nil},
		{"a DICOM copy, recorded history", jpeg,
			LossyHistory{Lossy: true, Methods: []string{"ISO_10918_1"}, Ratios: []float64{10}, Carried: true},
			true, []string{"ISO_10918_1"}, []float64{10}},
		{"a DICOM copy, two recorded steps", jpeg,
			LossyHistory{Lossy: true, Methods: []string{"ISO_15444_1", "ISO_10918_1"}, Ratios: []float64{8, 10}, Carried: true},
			true, []string{"ISO_15444_1", "ISO_10918_1"}, []float64{8, 10}},
		{"a DICOM copy recording 01 with no method", j2kLossless,
			LossyHistory{Lossy: true, Carried: true},
			true, nil, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := withLossyHistory(c.own, c.h)
			if d.Lossy != c.lossy || !slices.Equal(d.LossyMethods, c.methods) || !slices.Equal(d.LossyRatios, c.ratios) {
				t.Errorf("lossy %v, methods %v, ratios %v; want %v, %v, %v", d.Lossy, d.LossyMethods, d.LossyRatios, c.lossy, c.methods, c.ratios)
			}
			if d.LossyMethod != c.own.LossyMethod || d.LossyRatio != c.own.LossyRatio {
				t.Error("the frames' own coding changed")
			}
		})
	}
}

// TestIsLosslessWebP: VP8L is lossless, VP8 lossy, by the RIFF chunks (an
// extended VP8X file's image chunk comes after its header chunks).
func TestIsLosslessWebP(t *testing.T) {
	riff := func(chunks ...string) []byte {
		b := []byte("RIFF\x00\x00\x00\x00WEBP")
		for _, c := range chunks {
			b = append(b, c[:4]...)
			body := []byte(c[4:])
			n := len(body)
			b = append(b, byte(n), byte(n>>8), byte(n>>16), byte(n>>24))
			b = append(b, body...)
			if n%2 == 1 {
				b = append(b, 0)
			}
		}
		return b
	}
	for _, c := range []struct {
		name string
		b    []byte
		want bool
	}{
		{"VP8L", riff("VP8Lxxxx"), true},
		{"VP8", riff("VP8 xxxx"), false},
		{"VP8X then ICCP then VP8L", riff("VP8Xabcdefghij", "ICCPabc", "VP8Lxxxx"), true},
		{"VP8X then VP8", riff("VP8Xabcdefghij", "VP8 xxxx"), false},
		{"not WebP", []byte("not a webp file at all"), false},
	} {
		if got := isLosslessWebP(c.b); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// TestLossyHistoryDataset: a history of two steps is written as two
// corresponding Method and Ratio values, with Lossy Image Compression
// "01", for frames coded losslessly.
func TestLossyHistoryDataset(t *testing.T) {
	dir := os.Getenv("WSI_TOOLS_TESTDIR")
	if dir == "" {
		dir = "../../sample_files"
	}
	p := filepath.Join(dir, "dicom", "scan_621_grundium_dicom")
	if _, err := os.Stat(p); err != nil {
		t.Skip("no dicom fixture")
	}
	src, err := source.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	lvl := src.Levels()[len(src.Levels())-1]
	desc := withLossyHistory(ImageDescriptor{
		TransferSyntax: jp2kLosslessTS, Photometric: "RGB", SamplesPerPixel: 3,
		ICCProfile: src.Metadata().ICCProfile, LossyRatio: 2,
	}, LossyHistory{Lossy: true, Methods: []string{"ISO_10918_1", MethodWebP}, Ratios: []float64{10, 23.456}})
	ds, err := assembleWSMDataset(src, UIDSet{SOP: NewUID(), Study: NewUID(), Series: NewUID(), FrameOfReference: NewUID(), DimensionOrg: NewUID()}, instanceSpec{
		Size: lvl.Size(), TileSize: lvl.TileSize(), NumFrames: lvl.Grid().X * lvl.Grid().Y,
		ImageType:            []string{"DERIVED", "PRIMARY", "VOLUME", "NONE"},
		SpecimenLabelInImage: "NO", InstanceNumber: 1,
		PixelSpacingX: 0.000251, PixelSpacingY: 0.000251, ImagedVolumeW: 16, ImagedVolumeH: 16,
		ImageDescriptor: desc,
	})
	if err != nil {
		t.Fatal(err)
	}
	values := func(tg tag.Tag) []string {
		e, err := ds.FindElementByTag(tg)
		if err != nil {
			t.Fatalf("%v missing", tg)
		}
		v, _ := e.Value.GetValue().([]string)
		return v
	}
	if v := values(tag.LossyImageCompression); !slices.Equal(v, []string{"01"}) {
		t.Errorf("Lossy Image Compression %v, want 01", v)
	}
	if v := values(tag.LossyImageCompressionMethod); !slices.Equal(v, []string{"ISO_10918_1", "WEBP"}) {
		t.Errorf("Method %v", v)
	}
	if v := values(tag.LossyImageCompressionRatio); !slices.Equal(v, []string{"10", "23.46"}) {
		t.Errorf("Ratio %v", v)
	}
}
