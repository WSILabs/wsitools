//go:build integration

package integration

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestCapabilitiesFormatsAgreeWithInfo: every fixture that opens reports, in
// info --json, a format that capabilities --json lists, and a DICOM folder's
// format is the one marked path_only. The list and the opener share
// wsireader's registry, so a format the build reads but capabilities omits
// (or names differently) fails here.
func TestCapabilitiesFormatsAgreeWithInfo(t *testing.T) {
	bin := buildOnce(t)
	out, err := exec.Command(bin, "capabilities", "--json").Output()
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Formats []struct {
			Name     string `json:"name"`
			PathOnly bool   `json:"path_only"`
			Fallback bool   `json:"fallback"`
		} `json:"formats"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	pathOnly := map[string]bool{}
	fallbacks := 0
	for _, f := range doc.Formats {
		if listed[f.Name] {
			t.Errorf("format %q listed twice", f.Name)
		}
		listed[f.Name], pathOnly[f.Name] = true, f.PathOnly
		if f.Fallback {
			fallbacks++
		}
	}
	if fallbacks != 1 {
		t.Errorf("%d fallback formats, want 1 (generic-tiff)", fallbacks)
	}
	ran := 0
	for _, rel := range []string{
		"svs/CMU-1-Small-Region.svs",
		"ndpi/CMU-1.ndpi",
		"cog-wsi/CMU-1-Small-Region_cog-wsi.tiff",
		"ome-tiff/CMU-1-Small-Region.ome.tiff",
		"qptiff/HandEcompressed_crop.qptiff",
		"dicom/3DHISTECH-JP2K",
	} {
		src := filepath.Join(testdir(t), filepath.FromSlash(rel))
		if _, err := os.Stat(src); err != nil {
			continue
		}
		ran++
		b, err := exec.Command(bin, "info", "--json", src).Output()
		if err != nil {
			t.Errorf("%s: info: %v", rel, err)
			continue
		}
		var info struct {
			Format string `json:"format"`
		}
		if err := json.Unmarshal(b, &info); err != nil {
			t.Fatalf("%s: %v", rel, err)
		}
		if !listed[info.Format] {
			t.Errorf("%s: info reports format %q, which capabilities doesn't list", rel, info.Format)
		}
		if isDir := filepath.Ext(src) == ""; isDir != pathOnly[info.Format] {
			t.Errorf("%s: format %q path_only=%v, want %v", rel, info.Format, pathOnly[info.Format], isDir)
		}
	}
	if ran == 0 {
		t.Skip("no fixtures present")
	}
}
