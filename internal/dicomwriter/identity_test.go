package dicomwriter

import (
	"bytes"
	"image"
	"io"
	"strings"
	"testing"

	"github.com/WSILabs/dicom"
	"github.com/WSILabs/dicom/pkg/tag"

	"github.com/wsilabs/wsitools/internal/source"
)

func TestResolveIdentity(t *testing.T) {
	long := strings.Repeat("x", 80)
	cases := []struct {
		name      string
		props     map[string]string
		input     string
		override  string
		anonymous bool
		want      Identity
	}{
		{
			name:  "file stem",
			input: "/data/slides/CMU-1.svs",
			want:  Identity{ContainerID: "CMU-1", SeriesDescription: "CMU-1", PatientID: "WSITOOLS"},
		},
		{
			name:  "ome.tiff double extension",
			input: "/slides/S12-3456 A1-2.ome.tiff",
			want:  Identity{ContainerID: "S12-3456 A1-2", SeriesDescription: "S12-3456 A1-2", PatientID: "WSITOOLS"},
		},
		{
			name:  "DICOM source keeps its own identifiers",
			input: "/data/dicom/series_dir/",
			props: map[string]string{
				"dicom.ContainerIdentifier": "S12-3456 A1-2",
				"dicom.SeriesDescription":   "H&E",
				"dicom.AccessionNumber":     "S12-3456",
			},
			want: Identity{ContainerID: "S12-3456 A1-2", SeriesDescription: "H&E", AccessionNumber: "S12-3456", PatientID: "WSITOOLS"},
		},
		{
			name:     "override wins over the source's own",
			input:    "/data/dicom/series_dir",
			props:    map[string]string{"dicom.ContainerIdentifier": "OLD"},
			override: "NEW-1",
			want:     Identity{ContainerID: "NEW-1", SeriesDescription: "series_dir", PatientID: "WSITOOLS"},
		},
		{
			name:  "accession longer than SH is dropped",
			input: "a.svs",
			props: map[string]string{"dicom.AccessionNumber": "12345678901234567"},
			want:  Identity{ContainerID: "a", SeriesDescription: "a", PatientID: "WSITOOLS"},
		},
		{
			name:  "Philips barcode is base64-decoded, never the container ID",
			input: "/x/slide.tiff",
			props: map[string]string{"philips.PIM_DP_UFS_BARCODE": "MTIzNA=="},
			want:  Identity{ContainerID: "slide", SeriesDescription: "slide", Barcode: "1234", PatientID: "WSITOOLS"},
		},
		{
			name:  "Leica barcode",
			input: "/x/slide.scn",
			props: map[string]string{"leica.barcode": " 0042 "},
			want:  Identity{ContainerID: "slide", SeriesDescription: "slide", Barcode: "0042", PatientID: "WSITOOLS"},
		},
		{
			name:  "64-char LO limit",
			input: "/x/" + long + ".svs",
			want:  Identity{ContainerID: long[:64], SeriesDescription: long[:64], PatientID: "WSITOOLS"},
		},
		{
			name:     "override sanitized",
			input:    "/x/a.svs",
			override: `A\B`,
			want:     Identity{ContainerID: "A_B", SeriesDescription: "a", PatientID: "WSITOOLS"},
		},
		{
			name:      "anonymous suppresses everything",
			input:     "/x/CMU-1.svs",
			props:     map[string]string{"dicom.ContainerIdentifier": "S1", "dicom.AccessionNumber": "S1", "leica.barcode": "9"},
			anonymous: true,
			want:      Identity{ContainerID: "ANONYMOUS", PatientID: "ANONYMOUS"},
		},
		{
			name:      "anonymous with an explicit container ID",
			input:     "/x/CMU-1.svs",
			override:  "MY-SLIDE",
			anonymous: true,
			want:      Identity{ContainerID: "MY-SLIDE", PatientID: "ANONYMOUS"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ResolveIdentity(source.Metadata{Properties: c.props}, c.input, c.override, c.anonymous)
			if got != c.want {
				t.Errorf("ResolveIdentity = %+v\nwant %+v", got, c.want)
			}
		})
	}
}

// mdSource is a level-less source with chosen metadata: enough for
// assembleWSMDataset, which reads only Metadata().
type mdSource struct {
	skipSource
	md source.Metadata
}

func (s mdSource) Metadata() source.Metadata { return s.md }

func assembleWithIdentity(t *testing.T, md source.Metadata, id Identity, labelInImage string) dicom.Dataset {
	t.Helper()
	ds, err := assembleWSMDataset(mdSource{md: md}, UIDSet{
		SOP: NewUID(), Study: NewUID(), Series: NewUID(), FrameOfReference: NewUID(), DimensionOrg: NewUID(),
	}, instanceSpec{
		Size: image.Point{X: 100, Y: 100}, TileSize: image.Point{X: 100, Y: 100}, NumFrames: 1,
		ImageType:            []string{"DERIVED", "PRIMARY", "LABEL", "NONE"},
		SpecimenLabelInImage: labelInImage,
		InstanceNumber:       1,
		ImageDescriptor:      ImageDescriptor{TransferSyntax: jpegBaselineTS, Photometric: "YBR_FULL_422", SamplesPerPixel: 3, Lossy: true, LossyMethod: "ISO_10918_1", LossyRatio: 10},
		Identity:             id,
	})
	if err != nil {
		t.Fatal(err)
	}
	return ds
}

func nestedStr(ds dicom.Dataset, tg tag.Tag) string {
	e, err := ds.FindElementByTagNested(tg)
	if err != nil {
		return ""
	}
	v, _ := e.Value.GetValue().([]string)
	if len(v) == 0 {
		return ""
	}
	return v[0]
}

func hasTag(ds dicom.Dataset, tg tag.Tag) bool {
	_, err := ds.FindElementByTag(tg)
	return err == nil
}

func TestAssembleWSMDataset_Identity(t *testing.T) {
	id := Identity{ContainerID: "S12-3456 A1-2", SeriesDescription: "CMU-1", AccessionNumber: "S12-3456", Barcode: "1234", PatientID: "WSITOOLS", ImageComments: "H&E; recut"}
	ds := assembleWithIdentity(t, source.Metadata{}, id, "YES")
	for _, c := range []struct {
		tg   tag.Tag
		want string
	}{
		{tag.ContainerIdentifier, "S12-3456 A1-2"},
		{tag.SeriesDescription, "CMU-1"},
		{tag.AccessionNumber, "S12-3456"},
		{tag.PatientID, "WSITOOLS"},
		{tag.BarcodeValue, "1234"},
		{tag.ImageComments, "H&E; recut"},
	} {
		if got := optStrA(ds, c.tg); got != c.want {
			t.Errorf("%v = %q, want %q", c.tg, got, c.want)
		}
	}
	if got := nestedStr(ds, tag.SpecimenIdentifier); got != id.ContainerID {
		t.Errorf("SpecimenIdentifier = %q, want the container ID %q", got, id.ContainerID)
	}
	if hasTag(ds, tag.SpecificCharacterSet) {
		t.Error("SpecificCharacterSet written for ASCII-only identity")
	}

	// Non-ASCII → ISO_IR 192 (UTF-8).
	ds = assembleWithIdentity(t, source.Metadata{}, Identity{ContainerID: "Präparat-1"}, "NO")
	if got := optStrA(ds, tag.SpecificCharacterSet); got != "ISO_IR 192" {
		t.Errorf("SpecificCharacterSet = %q, want ISO_IR 192 for a non-ASCII identifier", got)
	}
}

func TestAssembleWSMDataset_ZeroIdentityDefaults(t *testing.T) {
	// No caller identity, non-DICOM source: placeholders, no SeriesDescription.
	ds := assembleWithIdentity(t, source.Metadata{}, Identity{}, "NO")
	if got := optStrA(ds, tag.ContainerIdentifier); got != "WSITOOLS" {
		t.Errorf("ContainerIdentifier = %q, want placeholder WSITOOLS", got)
	}
	if hasTag(ds, tag.SeriesDescription) {
		t.Error("SeriesDescription written though empty")
	}
	if hasTag(ds, tag.ImageComments) {
		t.Error("ImageComments written though empty")
	}
	// No caller identity, DICOM source (an in-place associated edit): the
	// source's own identifiers.
	md := source.Metadata{Properties: map[string]string{
		"dicom.ContainerIdentifier": "S99-1 B2-1",
		"dicom.SeriesDescription":   "PAS",
		"dicom.AccessionNumber":     "S99-1",
	}}
	ds = assembleWithIdentity(t, md, Identity{}, "NO")
	for tg, want := range map[tag.Tag]string{
		tag.ContainerIdentifier: "S99-1 B2-1",
		tag.SeriesDescription:   "PAS",
		tag.AccessionNumber:     "S99-1",
	} {
		if got := optStrA(ds, tg); got != want {
			t.Errorf("%v = %q, want %q", tg, got, want)
		}
	}
}

// TestWritePyramidSharesSpecimenAndIdentity: every instance of one slide names
// the same specimen (one SpecimenUID, not one per instance) and carries the
// identity it was given.
func TestWritePyramidSharesSpecimenAndIdentity(t *testing.T) {
	src := openGrundium(t)
	defer src.Close()

	bufs := map[string]*bytes.Buffer{}
	factory := func(name string) (io.WriteCloser, error) {
		b := &bytes.Buffer{}
		bufs[name] = b
		return nopWriteCloser{b}, nil
	}
	id := ResolveIdentity(src.Metadata(), "/x/scan_621_grundium_dicom", "SLIDE-7", false)
	if err := WritePyramid(src, Options{Associated: true, Identity: id}, factory); err != nil {
		t.Fatalf("WritePyramid: %v", err)
	}
	var specimen string
	for name, b := range bufs {
		ds, err := dicom.Parse(bytes.NewReader(b.Bytes()), int64(b.Len()), nil)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		if got := optStrA(ds, tag.ContainerIdentifier); got != "SLIDE-7" {
			t.Errorf("%s: ContainerIdentifier = %q, want SLIDE-7", name, got)
		}
		u := nestedStr(ds, tag.SpecimenUID)
		if u == "" {
			t.Errorf("%s: no SpecimenUID", name)
			continue
		}
		if specimen == "" {
			specimen = u
		} else if u != specimen {
			t.Errorf("%s: SpecimenUID %s differs from %s: one slide, one specimen", name, u, specimen)
		}
	}
	if len(bufs) < 2 {
		t.Fatalf("only %d instance(s) written", len(bufs))
	}
}
