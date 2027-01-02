//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"testing"
)

// TestRegionProgress (wsitools#282): region reports its reading and, for
// PNG and TIFF, its encoding as phases of rows, each ending at done ==
// total; JPEG's one-call encode is a phase of unknown length.
func TestRegionProgress(t *testing.T) {
	bin := buildOnce(t)
	in := filepath.Join(testdir(t), "svs/CMU-1-Small-Region.svs")
	if _, err := os.Stat(in); err != nil {
		t.Skip("CMU-1-Small-Region.svs missing")
	}
	dir := t.TempDir()
	for _, c := range []struct {
		name string
		args []string
		rows int64
	}{
		{"level png", []string{"--level", "0", "--rect", "100,100,1500,1300"}, 1300},
		{"level tif", []string{"--level", "0", "--rect", "100,100,1500,1300"}, 1300},
		{"scaled png", []string{"--scale", "0.5"}, 1484}, // 2967 / 2, rounded
		{"level jpg", []string{"--level", "0", "--rect", "100,100,1500,1300"}, 1300},
	} {
		ext := c.name[len(c.name)-3:]
		out := filepath.Join(dir, c.name[:len(c.name)-4]+"."+ext)
		events, _ := runEvents(t, bin, append(append([]string{"region"}, c.args...), "-o", out, in)...)
		phases := map[string]progressEvent{}
		last := map[string]progressEvent{}
		var order []string
		for _, e := range events {
			switch e.Event {
			case "phase":
				phases[e.Label] = e
				order = append(order, e.Label)
			case "progress":
				last[e.Label] = e
			}
		}
		if len(order) != 2 || order[0] != "reading" || order[1] != "encoding" {
			t.Errorf("%s: phases %v, want [reading encoding]", c.name, order)
			continue
		}
		if r := phases["reading"]; r.Unit != "rows" || r.Total != c.rows {
			t.Errorf("%s: reading phase %+v, want %d rows", c.name, r, c.rows)
		}
		if p := last["reading"]; p.Done != c.rows || p.Total != c.rows {
			t.Errorf("%s: last reading progress %+v, want %d of %d", c.name, p, c.rows, c.rows)
		}
		enc := phases["encoding"]
		if ext == "jpg" {
			if enc.Total != 0 {
				t.Errorf("%s: JPEG encoding phase %+v, want total 0 (unknown length)", c.name, enc)
			}
			continue
		}
		if enc.Unit != "rows" || enc.Total != c.rows {
			t.Errorf("%s: encoding phase %+v, want %d rows", c.name, enc, c.rows)
		}
		if p := last["encoding"]; p.Done != c.rows || p.Total != c.rows {
			t.Errorf("%s: last encoding progress %+v, want %d of %d", c.name, p, c.rows, c.rows)
		}
	}
}
