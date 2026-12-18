//go:build integration

package integration

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestInfoPyramids: info --json reports every pyramid's channels and focal
// planes, whatever the format: brightfield as one RGB channel and one plane,
// fluorescence (OME-TIFF, Leica SCN) as a gray channel per stain with its
// name, and an OME-TIFF Z-stack with its focal planes. The OME-TIFF crops are
// in CI's fixtures (wsi-fixtures v16); Leica-Fluorescence-1 is local only.
// Each skips when absent.
func TestInfoPyramids(t *testing.T) {
	bin := buildOnce(t)
	dir := testdir(t)
	type want struct {
		pyramids, channels, planes int
		format, firstName          string
	}
	for rel, w := range map[string]want{
		"svs/CMU-1-Small-Region.svs":          {1, 1, 1, "RGB8", ""},
		"ome-tiff/XT375_crop.ome.tif":         {1, 22, 1, "Gray16", "DNA1"},
		"ome-tiff/retina_large_crop.ome.tiff": {2, 2, 64, "Gray8", ""},
		"scn/Leica-Fluorescence-1.scn":        {1, 3, 1, "Gray8", "405|Empty"},
	} {
		p := filepath.Join(dir, rel)
		if _, err := os.Stat(p); err != nil {
			t.Logf("%s: fixture missing, skipped", rel)
			continue
		}
		out, err := exec.Command(bin, "info", "--json", p).Output()
		if err != nil {
			t.Fatalf("info --json %s: %v", rel, err)
		}
		var res struct {
			Pyramids []struct {
				Channels []struct {
					Name   string `json:"name"`
					Format string `json:"format"`
				} `json:"channels"`
				FocalPlanes       []struct{} `json:"focal_planes"`
				NominalFocalPlane int        `json:"nominal_focal_plane"`
			} `json:"pyramids"`
		}
		if err := json.Unmarshal(out, &res); err != nil {
			t.Fatalf("%s: %v", rel, err)
		}
		if len(res.Pyramids) != w.pyramids {
			t.Errorf("%s: %d pyramids, want %d", rel, len(res.Pyramids), w.pyramids)
			continue
		}
		p0 := res.Pyramids[0]
		if len(p0.Channels) != w.channels || len(p0.FocalPlanes) != w.planes {
			t.Errorf("%s: %d channels × %d planes, want %d × %d", rel, len(p0.Channels), len(p0.FocalPlanes), w.channels, w.planes)
			continue
		}
		if c := p0.Channels[0]; c.Format != w.format || c.Name != w.firstName {
			t.Errorf("%s: channel 0 = %s %q, want %s %q", rel, c.Format, c.Name, w.format, w.firstName)
		}
		if w.planes > 1 && p0.NominalFocalPlane != (w.planes-1)/2 {
			t.Errorf("%s: nominal plane %d, want %d", rel, p0.NominalFocalPlane, (w.planes-1)/2)
		}
	}
}

// TestInfoDICOMZStack: a DICOM Z-stack scanned with an extended-depth-of-field
// image (3DHISTECH, wsi-fixtures v16 dicom/3DHISTECH-ZSTACK-crop) reports the
// EDF image as pyramid 0 and the 5-plane Z-stack, 1 µm apart, as pyramid 1.
// Skips when absent.
func TestInfoDICOMZStack(t *testing.T) {
	bin := buildOnce(t)
	p := filepath.Join(testdir(t), "dicom", "3DHISTECH-ZSTACK-crop")
	if _, err := os.Stat(p); err != nil {
		t.Skip("dicom/3DHISTECH-ZSTACK-crop: fixture missing")
	}
	out, err := exec.Command(bin, "info", "--json", p).Output()
	if err != nil {
		t.Fatalf("info --json: %v", err)
	}
	var res struct {
		Pyramids []struct {
			EDF         bool `json:"extended_depth_of_field"`
			FocalPlanes []struct {
				OffsetMicrons float64 `json:"offset_microns"`
			} `json:"focal_planes"`
			NominalFocalPlane int `json:"nominal_focal_plane"`
		} `json:"pyramids"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Pyramids) != 2 {
		t.Fatalf("%d pyramids, want 2 (EDF + Z-stack)", len(res.Pyramids))
	}
	if p0 := res.Pyramids[0]; !p0.EDF || len(p0.FocalPlanes) != 1 {
		t.Errorf("P0: EDF %v, %d planes; want EDF, 1 plane", p0.EDF, len(p0.FocalPlanes))
	}
	p1 := res.Pyramids[1]
	if p1.EDF || len(p1.FocalPlanes) != 5 || p1.NominalFocalPlane != 2 {
		t.Fatalf("P1: EDF %v, %d planes, nominal %d; want Z-stack of 5, nominal 2", p1.EDF, len(p1.FocalPlanes), p1.NominalFocalPlane)
	}
	for z, fp := range p1.FocalPlanes {
		if want := float64(z - 2); fp.OffsetMicrons != want {
			t.Errorf("P1 Z%d offset %g µm, want %g", z, fp.OffsetMicrons, want)
		}
	}
}
