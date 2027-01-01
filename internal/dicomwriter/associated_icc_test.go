package dicomwriter

import (
	"bytes"
	"testing"

	"github.com/WSILabs/dicom"
	"github.com/WSILabs/dicom/pkg/tag"

	"github.com/wsilabs/wsitools/internal/source"
)

// writtenICC writes a as an associated instance and returns the ICC Profile
// in its Optical Path Sequence.
func writtenICC(t *testing.T, src source.Source, a source.AssociatedImage) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := writeAssociated(&buf, src, a, newSharedUIDs(), 1, Identity{}); err != nil {
		t.Fatalf("writeAssociated(%s): %v", a.Type(), err)
	}
	ds, err := dicom.Parse(bytes.NewReader(buf.Bytes()), int64(buf.Len()), nil)
	if err != nil {
		t.Fatalf("parse %s: %v", a.Type(), err)
	}
	el, err := ds.FindElementByTagNested(tag.ICCProfile)
	if err != nil {
		t.Fatalf("%s: no ICC Profile: %v", a.Type(), err)
	}
	b, _ := el.Value.GetValue().([]byte)
	return b
}

// A label or overview carries the profile the source stores on it, else
// sRGB's, never the slide's; a thumbnail carries the slide's (wsitools#254).
func TestAssociatedICC(t *testing.T) {
	cases := []struct {
		fixture string
		// ownOnLabels: the source stores a profile on its label and overview.
		ownOnLabels bool
	}{
		{"Leica-4", false},              // GT450: none on the label or overview
		{"3DHISTECH-ZSTACK-crop", true}, // its own profile on each
	}
	for _, c := range cases {
		t.Run(c.fixture, func(t *testing.T) {
			src := openDICOMFixture(t, c.fixture)
			defer src.Close()
			slide := src.Metadata().ICCProfile
			if len(slide) == 0 {
				t.Fatal("fixture has no slide profile")
			}
			seen := 0
			for _, a := range src.Associated() {
				got := writtenICC(t, src, a)
				switch a.Type() {
				case "thumbnail":
					if !bytes.Equal(got, slide) {
						t.Errorf("thumbnail: %d-byte profile, want the slide's %d", len(got), len(slide))
					}
				case "label", "overview", "macro":
					seen++
					own := a.(source.OwnICCProfiler).OwnICC()
					if c.ownOnLabels != (len(own) > 0) {
						t.Fatalf("%s: own profile %d bytes, want present=%v", a.Type(), len(own), c.ownOnLabels)
					}
					want := srgbICCProfile
					if c.ownOnLabels {
						want = own
					}
					if !bytes.Equal(got, want) {
						t.Errorf("%s: %d-byte profile, want %d", a.Type(), len(got), len(want))
					}
				}
			}
			if seen == 0 {
				t.Fatal("fixture has no label or overview")
			}
		})
	}
}

// Under --icc ignore, every associated instance gets sRGB's profile, a
// label's own included.
func TestAssociatedICCIgnore(t *testing.T) {
	source.SelectColor(source.ColorIgnore)
	defer source.SelectColor(source.ColorEmbed)
	src := openDICOMFixture(t, "3DHISTECH-ZSTACK-crop")
	defer src.Close()
	for _, a := range src.Associated() {
		if got := writtenICC(t, src, a); !bytes.Equal(got, srgbICCProfile) {
			t.Errorf("%s: %d-byte profile under ignore, want sRGB's %d", a.Type(), len(got), len(srgbICCProfile))
		}
	}
}

// An image wsitools builds (a replacement label) has no own profile: sRGB's.
func TestAssociatedICCBuilt(t *testing.T) {
	src := openDICOMFixture(t, "3DHISTECH-ZSTACK-crop")
	defer src.Close()
	md := src.Metadata()
	if got := associatedICC(md, builtLabel{}); !bytes.Equal(got, srgbICCProfile) {
		t.Errorf("built label: %d-byte profile, want sRGB's", len(got))
	}
}

// builtLabel is a label with no OwnICC, like a replacement image.
type builtLabel struct{ source.AssociatedImage }

func (builtLabel) Type() string { return "label" }
