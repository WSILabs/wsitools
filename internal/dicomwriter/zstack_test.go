package dicomwriter

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WSILabs/dicom"
	"github.com/WSILabs/dicom/pkg/tag"
	"github.com/wsilabs/wsireader/tileorder"

	"github.com/wsilabs/wsitools/internal/source"
)

// openZStackPlanes opens the 3DHISTECH Z-stack crop and a view of each focal
// plane of its Z-stack (pyramid 1), skipping when the fixture is absent.
func openZStackPlanes(t *testing.T) (source.Source, []source.Source, float64) {
	t.Helper()
	dir := os.Getenv("WSI_TOOLS_TESTDIR")
	if dir == "" {
		dir = "../../sample_files"
	}
	p := filepath.Join(dir, "dicom", "3DHISTECH-ZSTACK-crop")
	if _, err := os.Stat(p); err != nil {
		t.Skip("dicom/3DHISTECH-ZSTACK-crop: fixture missing")
	}
	src, err := source.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { src.Close() })
	planes, spacing, err := source.FocalPlaneViews(src, 1)
	if err != nil {
		t.Fatal(err)
	}
	return planes[2], planes, spacing
}

// TestWriteZStackInstance: a Z-stack VOLUME instance holds every plane's
// frames, plane after plane, and says so: Total Pixel Matrix Focal Planes,
// Spacing Between Slices (mm) in Pixel Measures, Imaged Volume Depth
// (µm, N × spacing, as 3DHISTECH writes it), with the tags in order.
func TestWriteZStackInstance(t *testing.T) {
	src, planes, spacing := openZStackPlanes(t)
	if len(planes) != 5 || spacing != 1 {
		t.Fatalf("%d planes %g µm apart, want 5, 1", len(planes), spacing)
	}
	level := len(src.Levels()) - 1 // smallest: one tile per plane
	var buf bytes.Buffer
	if err := WriteVolumeInstance(&buf, src, level, Options{FocalPlanes: planes, FocalPlaneSpacingMicrons: spacing}); err != nil {
		t.Fatal(err)
	}
	ds, err := dicom.Parse(bytes.NewReader(buf.Bytes()), int64(buf.Len()), nil)
	if err != nil {
		t.Fatal(err)
	}
	checkTagOrder(t, "dataset", ds.Elements)

	str := func(tg tag.Tag) string {
		t.Helper()
		e, err := ds.FindElementByTag(tg)
		if err != nil {
			t.Fatalf("missing %v", tg)
		}
		return strings.Trim(e.Value.String(), "[]")
	}
	grid := src.Levels()[level].Grid()
	if got, want := str(tag.NumberOfFrames), "5"; grid.X*grid.Y != 1 || got != want {
		t.Errorf("NumberOfFrames %s (grid %v), want %s", got, grid, want)
	}
	if got := str(tag.TotalPixelMatrixFocalPlanes); got != "5" {
		t.Errorf("TotalPixelMatrixFocalPlanes %s, want 5", got)
	}
	if got := str(tag.ImagedVolumeDepth); got != "5" {
		t.Errorf("ImagedVolumeDepth %s µm, want 5", got)
	}
	if got := str(tag.ExtendedDepthOfField); got != "NO" {
		t.Errorf("ExtendedDepthOfField %s, want NO", got)
	}
	sfg, err := ds.FindElementByTag(tag.SharedFunctionalGroupsSequence)
	if err != nil {
		t.Fatal("missing SharedFunctionalGroupsSequence")
	}
	var spacingMM string
	for _, e := range sfg.Value.GetValue().([]*dicom.SequenceItemValue)[0].GetValue().([]*dicom.Element) {
		if e.Tag != tag.PixelMeasuresSequence {
			continue
		}
		for _, pm := range e.Value.GetValue().([]*dicom.SequenceItemValue)[0].GetValue().([]*dicom.Element) {
			if pm.Tag == tag.SpacingBetweenSlices {
				spacingMM = strings.Trim(pm.Value.String(), "[]")
			}
		}
	}
	if spacingMM != "0.001" {
		t.Errorf("SpacingBetweenSlices %q mm, want 0.001", spacingMM)
	}

	// Frame z is plane z's tile, verbatim (even-padded).
	pd, err := ds.FindElementByTag(tag.PixelData)
	if err != nil {
		t.Fatal("missing PixelData")
	}
	frames := pd.Value.GetValue().(dicom.PixelDataInfo).Frames
	for z, pl := range planes {
		l := pl.Levels()[level]
		tile := make([]byte, l.TileMaxSize())
		n, err := l.TileInto(0, 0, tile)
		if err != nil {
			t.Fatal(err)
		}
		want := tile[:n]
		if n%2 != 0 {
			want = append(want, 0)
		}
		if !bytes.Equal(frames[z].EncapsulatedData.Data, want) {
			t.Errorf("frame %d isn't focal plane %d's tile", z, z)
		}
	}
}

// TestWriteOnePlaneUnchanged: one plane writes no Z-stack attributes, as
// before: 1 focal plane, depth 1, no Spacing Between Slices.
func TestWriteOnePlaneUnchanged(t *testing.T) {
	src, _, _ := openZStackPlanes(t)
	level := len(src.Levels()) - 1
	var buf bytes.Buffer
	if err := WriteVolumeInstance(&buf, src, level, Options{}); err != nil {
		t.Fatal(err)
	}
	ds, err := dicom.Parse(bytes.NewReader(buf.Bytes()), int64(buf.Len()), nil)
	if err != nil {
		t.Fatal(err)
	}
	for tg, want := range map[tag.Tag]string{tag.NumberOfFrames: "1", tag.TotalPixelMatrixFocalPlanes: "1", tag.ImagedVolumeDepth: "1"} {
		if e, err := ds.FindElementByTag(tg); err != nil || strings.Trim(e.Value.String(), "[]") != want {
			t.Errorf("%v = %v, want %s", tg, e, want)
		}
	}
	if bytes.Contains(buf.Bytes(), []byte{0x18, 0x00, 0x88, 0x00}) {
		t.Error("a single-plane instance carries Spacing Between Slices")
	}
}

// TestWriteZStackRefused: a Z-stack the writer can't express fails.
func TestWriteZStackRefused(t *testing.T) {
	src, planes, spacing := openZStackPlanes(t)
	level := len(src.Levels()) - 1
	for _, c := range []struct {
		name string
		opts Options
		want string
	}{
		{"sparse", Options{FocalPlanes: planes, FocalPlaneSpacingMicrons: spacing, TileOrder: tileorder.HilbertCurve}, "TILED_FULL"},
		{"no spacing", Options{FocalPlanes: planes}, "spacing"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var buf bytes.Buffer
			err := WriteVolumeInstance(&buf, src, level, c.opts)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err %v, want one mentioning %q", err, c.want)
			}
		})
	}
}
