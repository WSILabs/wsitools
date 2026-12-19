//go:build integration

package integration

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
)

// TestDICOMEDFLabel: a DICOM written from the 3DHISTECH Z-stack's
// extended-depth-of-field image (pyramid 0, the default) is labeled EDF and
// says how it was made (5 focal planes 1 µm apart), whether frames are
// copied (convert) or re-encoded (downsample); one written from a focal
// plane of the Z-stack (pyramid 1) is not EDF. validate finds nothing
// missing from the EDF output (wsireader v0.89.0 reports an EDF instance
// without Number of / Distance Between Focal Planes).
func TestDICOMEDFLabel(t *testing.T) {
	bin := buildOnce(t)
	zstack := filepath.Join(testdir(t), "dicom", "3DHISTECH-ZSTACK-crop")
	if _, err := os.Stat(zstack); err != nil {
		t.Skip("dicom/3DHISTECH-ZSTACK-crop: fixture missing")
	}
	out := t.TempDir()
	for _, c := range []struct {
		name    string
		args    []string
		wantEDF bool
	}{
		{"convert EDF", []string{"convert", "--to", "dicom"}, true},
		{"downsample EDF", []string{"downsample", "--factor", "2"}, true},
		{"convert focal plane", []string{"convert", "--to", "dicom", "--pyramid", "1", "--z", "2"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dst := filepath.Join(out, filepath.Base(t.Name()))
			args := append(append([]string{}, c.args...), "-o", dst, zstack)
			if o, err := exec.Command(bin, args...).CombinedOutput(); err != nil {
				t.Fatalf("%v: %v\n%s", args, err, o)
			}
			s, err := wsireader.OpenFile(dst)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			p, err := s.Pyramid(0)
			if err != nil {
				t.Fatal(err)
			}
			if p.ExtendedDepthOfField != c.wantEDF {
				t.Fatalf("ExtendedDepthOfField %v, want %v", p.ExtendedDepthOfField, c.wantEDF)
			}
			wantN, wantD := 0, 0.0
			if c.wantEDF {
				wantN, wantD = 5, 1
			}
			if p.EDFFocalPlanes != wantN || p.EDFFocalPlaneSpacingMicrons != wantD {
				t.Errorf("EDF provenance %d planes, %g µm; want %d, %g", p.EDFFocalPlanes, p.EDFFocalPlaneSpacingMicrons, wantN, wantD)
			}
			if n := len(s.Pyramids()); n != 1 {
				t.Errorf("%d pyramids, want 1", n)
			}
			vo, _ := exec.Command(bin, "validate", "--json", dst).Output()
			var r struct {
				Findings []struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"findings"`
			}
			if err := json.Unmarshal(vo, &r); err != nil {
				t.Fatalf("validate --json: %v\n%s", err, vo)
			}
			for _, f := range r.Findings {
				if strings.Contains(f.Message, "Focal Planes") {
					t.Errorf("validate: %s: %s", f.Code, f.Message)
				}
			}
		})
	}
}
