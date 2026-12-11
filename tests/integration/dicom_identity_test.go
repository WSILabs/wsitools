//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/WSILabs/dicom"
	"github.com/WSILabs/dicom/pkg/tag"
)

// dcmStrings reads one string attribute (top level, or nested when nested is
// true) from every .dcm in dir, keyed by file name. "" when absent.
func dcmStrings(t *testing.T, dir string, tg tag.Tag, nested bool) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	out := map[string]string{}
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".dcm" {
			continue
		}
		ds, err := dicom.ParseFile(filepath.Join(dir, e.Name()), nil, dicom.SkipPixelData())
		if err != nil {
			t.Fatalf("parse %s: %v", e.Name(), err)
		}
		find := ds.FindElementByTag
		if nested {
			find = ds.FindElementByTagNested
		}
		v := ""
		if el, err := find(tg); err == nil {
			if vs, ok := el.Value.GetValue().([]string); ok && len(vs) > 0 {
				v = vs[0]
			}
		}
		out[e.Name()] = v
	}
	if len(out) == 0 {
		t.Fatalf("no .dcm in %s", dir)
	}
	return out
}

func wantAll(t *testing.T, what string, got map[string]string, want string) {
	t.Helper()
	for name, v := range got {
		if v != want {
			t.Errorf("%s: %s = %q, want %q", name, what, v, want)
		}
	}
}

// TestDICOMIdentity_FromFileName: a non-DICOM source's slide identifier is its
// file name without extension (wsitools#47), in Container Identifier, Specimen
// Identifier and Series Description of every instance; one SpecimenUID.
func TestDICOMIdentity_FromFileName(t *testing.T) {
	bin := buildOnce(t)
	src := filepath.Join(testdir(t), "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(src); err != nil {
		t.Skip("no svs fixture")
	}
	out := filepath.Join(t.TempDir(), "id.dcmdir")
	if o, err := runCLI(bin, "convert", "--to", "dicom", "-f", "-o", out, src); err != nil {
		t.Fatalf("convert --to dicom: %v\n%s", err, o)
	}
	wantAll(t, "ContainerIdentifier", dcmStrings(t, out, tag.ContainerIdentifier, false), "CMU-1-Small-Region")
	wantAll(t, "SpecimenIdentifier", dcmStrings(t, out, tag.SpecimenIdentifier, true), "CMU-1-Small-Region")
	wantAll(t, "SeriesDescription", dcmStrings(t, out, tag.SeriesDescription, false), "CMU-1-Small-Region")
	uids := map[string]bool{}
	for _, u := range dcmStrings(t, out, tag.SpecimenUID, true) {
		uids[u] = true
	}
	if len(uids) != 1 {
		t.Errorf("%d distinct SpecimenUIDs across the slide's instances, want 1", len(uids))
	}
}

func TestDICOMIdentity_ContainerIDFlag(t *testing.T) {
	bin := buildOnce(t)
	src := filepath.Join(testdir(t), "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(src); err != nil {
		t.Skip("no svs fixture")
	}
	out := filepath.Join(t.TempDir(), "flag.dcmdir")
	if o, err := runCLI(bin, "convert", "--to", "dicom", "--container-id", "S12-3456 A1-2", "-f", "-o", out, src); err != nil {
		t.Fatalf("convert --to dicom --container-id: %v\n%s", err, o)
	}
	wantAll(t, "ContainerIdentifier", dcmStrings(t, out, tag.ContainerIdentifier, false), "S12-3456 A1-2")
	wantAll(t, "SpecimenIdentifier", dcmStrings(t, out, tag.SpecimenIdentifier, true), "S12-3456 A1-2")
}

func TestDICOMIdentity_Anonymous(t *testing.T) {
	bin := buildOnce(t)
	src := filepath.Join(testdir(t), "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(src); err != nil {
		t.Skip("no svs fixture")
	}
	out := filepath.Join(t.TempDir(), "anon.dcmdir")
	if o, err := runCLI(bin, "convert", "--to", "dicom", "--anonymous", "-f", "-o", out, src); err != nil {
		t.Fatalf("convert --to dicom --anonymous: %v\n%s", err, o)
	}
	wantAll(t, "ContainerIdentifier", dcmStrings(t, out, tag.ContainerIdentifier, false), "ANONYMOUS")
	wantAll(t, "PatientID", dcmStrings(t, out, tag.PatientID, false), "ANONYMOUS")
	wantAll(t, "SeriesDescription", dcmStrings(t, out, tag.SeriesDescription, false), "")
}

// TestDICOMIdentity_DICOMSourceKeepsItsOwn: a DICOM → DICOM transform keeps the
// source's own Container Identifier (it is the same physical slide).
func TestDICOMIdentity_DICOMSourceKeepsItsOwn(t *testing.T) {
	bin := buildOnce(t)
	src := dicomFixture(t, "scan_621_grundium_dicom")
	srcIDs := dcmStrings(t, src, tag.ContainerIdentifier, false)
	var want string
	for _, v := range srcIDs {
		want = v
		break
	}
	if want == "" {
		t.Skip("fixture has no Container Identifier")
	}
	out := filepath.Join(t.TempDir(), "down.dcmdir")
	if o, err := runCLI(bin, "downsample", "--factor", "2", "-f", "-o", out, src); err != nil {
		t.Fatalf("downsample <dicom>: %v\n%s", err, o)
	}
	wantAll(t, "ContainerIdentifier", dcmStrings(t, out, tag.ContainerIdentifier, false), want)
}

func TestDICOMIdentity_CropFlag(t *testing.T) {
	bin := buildOnce(t)
	src := dicomFixture(t, "scan_621_grundium_dicom")
	out := filepath.Join(t.TempDir(), "crop.dcmdir")
	if o, err := runCLI(bin, "crop", "--rect", "0,0,512,512", "--container-id", "CROP-1", "-f", "-o", out, src); err != nil {
		t.Fatalf("crop <dicom> --container-id: %v\n%s", err, o)
	}
	wantAll(t, "ContainerIdentifier", dcmStrings(t, out, tag.ContainerIdentifier, false), "CROP-1")
}
