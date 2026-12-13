//go:build integration

package integration

import (
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// pyramidPredictors returns, for each tiled (pyramid) IFD, its Predictor (tag
// 317) line, or "" when it has none. Associated images (stripped IFDs) are
// skipped: they are copied verbatim with their own predictor.
func pyramidPredictors(t *testing.T, bin, path string) []string {
	t.Helper()
	out, err := exec.Command(bin, "dump-ifds", "--raw", path).CombinedOutput()
	if err != nil {
		t.Fatalf("dump-ifds %s: %v\n%s", path, err, out)
	}
	tag := regexp.MustCompile(`(?m)^\s*317 \(Predictor\).*$`)
	var preds []string
	for _, ifd := range regexp.MustCompile(`(?m)^IFD `).Split(string(out), -1)[1:] {
		if strings.Contains(ifd, "322 (TileWidth)") {
			preds = append(preds, tag.FindString(ifd))
		}
	}
	if len(preds) == 0 {
		t.Fatalf("%s: no tiled IFDs in dump-ifds output", path)
	}
	return preds
}

// TestConvertLosslessPredictor (wsitools#67): --codec lzw|deflate re-encodes a
// JPEG source losslessly with horizontal differencing, so every pyramid level
// carries Predictor = 2 and the output decodes to exactly the source's pixels;
// --quality predictor=1 writes no Predictor tag and the same pixels.
func TestConvertLosslessPredictor(t *testing.T) {
	td := testdir(t)
	src := filepath.Join(td, "svs", "CMU-1-Small-Region.svs")
	bin := buildOnce(t)
	want := pixelHash(t, bin, src)
	for _, c := range []struct{ target, codec string }{
		{"tiff", "lzw"}, {"tiff", "deflate"}, {"ome-tiff", "lzw"},
		{"cog-wsi", "deflate"}, {"svs", "lzw"},
	} {
		for _, pred := range []string{"", "1"} {
			t.Run(c.target+"/"+c.codec+"/predictor="+pred, func(t *testing.T) {
				ext := map[string]string{"svs": ".svs", "ome-tiff": ".ome.tiff"}[c.target]
				if ext == "" {
					ext = ".tiff"
				}
				out := filepath.Join(t.TempDir(), "o"+ext)
				args := []string{"convert", "-q", "-f", "--to", c.target, "--codec", c.codec, "-o", out}
				if pred != "" {
					args = append(args, "--quality", "predictor="+pred)
				}
				if o, err := exec.Command(bin, append(args, src)...).CombinedOutput(); err != nil {
					t.Fatalf("convert: %v\n%s", err, o)
				}
				if got := pixelHash(t, bin, out); got != want {
					t.Errorf("pixel hash %s, want the source's %s", got, want)
				}
				for i, tag := range pyramidPredictors(t, bin, out) {
					switch {
					case pred == "1" && tag != "":
						t.Errorf("level IFD %d: predictor=1 wrote %q", i, strings.TrimSpace(tag))
					case pred == "" && !strings.Contains(tag, "(2)"):
						t.Errorf("level IFD %d: Predictor %q, want horizontal (2)", i, strings.TrimSpace(tag))
					}
				}
			})
		}
	}
}
