//go:build integration

package integration

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestHashPlanes: hash --mode pixel covers every plane of the 3DHISTECH
// DICOM Z-stack (the extended-depth-of-field pyramid 0 plus pyramid 1's five
// focal planes) as sha256-pixel-v3, the SHA-256 of one "p<P> z<Z> <v2>"
// line per plane; --pyramid/--z hash one plane as v2, the same digest a
// tile-copy convert of that plane hashes to; and a single-plane slide keeps
// its v2 digest.
func TestHashPlanes(t *testing.T) {
	bin := buildOnce(t)
	zstack := filepath.Join(testdir(t), "dicom", "3DHISTECH-ZSTACK-crop")
	if _, err := os.Stat(zstack); err != nil {
		t.Skip("dicom/3DHISTECH-ZSTACK-crop: fixture missing")
	}
	hash := func(args ...string) string {
		t.Helper()
		out, err := exec.Command(bin, append([]string{"hash", "--mode", "pixel"}, args...)...).Output()
		if err != nil {
			t.Fatalf("hash %v: %v", args, err)
		}
		return strings.Fields(string(out))[0]
	}

	out, err := exec.Command(bin, "hash", "--mode", "pixel", "--json", zstack).Output()
	if err != nil {
		t.Fatalf("hash --json: %v", err)
	}
	var r struct {
		Prefix string `json:"prefix"`
		Hex    string `json:"hex"`
		Planes []struct {
			Pyramid int    `json:"pyramid"`
			Z       int    `json:"z"`
			EDF     bool   `json:"extended_depth_of_field"`
			Hex     string `json:"hex"`
		} `json:"planes"`
	}
	if err := json.Unmarshal(out, &r); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}
	if r.Prefix != "sha256-pixel-v3" {
		t.Errorf("prefix %q, want sha256-pixel-v3", r.Prefix)
	}
	if len(r.Planes) != 6 {
		t.Fatalf("%d planes, want 6 (EDF + 5 focal planes)", len(r.Planes))
	}
	if !r.Planes[0].EDF || r.Planes[1].EDF {
		t.Errorf("EDF flags %v/%v, want only pyramid 0 marked", r.Planes[0].EDF, r.Planes[1].EDF)
	}
	all := sha256.New()
	seen := map[string]bool{}
	for i, p := range r.Planes {
		wantP, wantZ := 1, i-1
		if i == 0 {
			wantP, wantZ = 0, 0
		}
		if p.Pyramid != wantP || p.Z != wantZ {
			t.Errorf("plane %d is p%d z%d, want p%d z%d", i, p.Pyramid, p.Z, wantP, wantZ)
		}
		if seen[p.Hex] {
			t.Errorf("p%d z%d hashes the same as an earlier plane", p.Pyramid, p.Z)
		}
		seen[p.Hex] = true
		fmt.Fprintf(all, "p%d z%d %s\n", p.Pyramid, p.Z, p.Hex)
	}
	if got := hex.EncodeToString(all.Sum(nil)); got != r.Hex {
		t.Errorf("v3 digest %s, want the SHA-256 of the plane lines %s", r.Hex, got)
	}
	if got := hash(zstack); got != "sha256-pixel-v3:"+r.Hex {
		t.Errorf("text output %s disagrees with --json %s", got, r.Hex)
	}

	z3 := hash("--pyramid", "1", "--z", "3", zstack)
	if z3 != "sha256-pixel-v2:"+r.Planes[4].Hex {
		t.Errorf("--pyramid 1 --z 3 = %s, want plane p1 z3's v2 %s", z3, r.Planes[4].Hex)
	}
	if got := hash("--pyramid", "1", zstack); got != "sha256-pixel-v2:"+r.Planes[3].Hex {
		t.Errorf("--pyramid 1 = %s, want the nominal plane p1 z2's %s", got, r.Planes[3].Hex)
	}

	dst := filepath.Join(t.TempDir(), "z3.tiff")
	if o, err := exec.Command(bin, "convert", "--to", "tiff", "--pyramid", "1", "--z", "3", "-o", dst, zstack).CombinedOutput(); err != nil {
		t.Fatalf("convert: %v\n%s", err, o)
	}
	if got := hash(dst); got != z3 {
		t.Errorf("a tile-copy convert of p1 z3 hashes %s, want %s", got, z3)
	}

	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"hash", "--mode", "pixel", "--pyramid", "1", "--z", "5", zstack}, "5 focal planes (0–4)"},
		{[]string{"hash", "--z", "1", zstack}, "need --mode pixel"},
	} {
		o, err := exec.Command(bin, c.args...).CombinedOutput()
		if err == nil || !strings.Contains(string(o), c.want) {
			t.Errorf("%v: err %v, output %q; want a failure naming %q", c.args, err, o, c.want)
		}
	}
}
