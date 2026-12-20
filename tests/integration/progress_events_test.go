//go:build integration

package integration

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// progressEvent is the union of the --progress json event fields.
type progressEvent struct {
	Event   string `json:"event"`
	Schema  int    `json:"schema"`
	Command string `json:"command"`
	Input   string `json:"input"`
	Output  string `json:"output"`
	Label   string `json:"label"`
	Unit    string `json:"unit"`
	Done    int64  `json:"done"`
	Total   int64  `json:"total"`
	Bytes   int64  `json:"bytes"`
}

// runEvents runs wsitools with --progress json, stderr a pipe, and returns
// the events and the other stderr lines.
func runEvents(t *testing.T, bin string, args ...string) ([]progressEvent, []string) {
	t.Helper()
	cmd := exec.Command(bin, append(args, "--progress", "json")...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("%v: %v\n%s", args, err, stderr.String())
	}
	var events []progressEvent
	var other []string
	for _, line := range strings.Split(strings.TrimRight(stderr.String(), "\r\n"), "\n") {
		line = strings.TrimRight(line, "\r")
		if !strings.HasPrefix(line, `{"event":`) {
			other = append(other, line)
			continue
		}
		var e progressEvent
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("event line isn't JSON: %q: %v", line, err)
		}
		events = append(events, e)
	}
	return events, other
}

// TestProgressEvents: every write command, run with --progress json and
// stderr not a terminal, sends start first, done last (with the output's
// size), and for each tile phase progress events that end at done == total.
func TestProgressEvents(t *testing.T) {
	bin := buildOnce(t)
	src := filepath.Join(testdir(t), "svs", "CMU-1-Small-Region.svs")
	dir := t.TempDir()
	out := func(name string) string { return filepath.Join(dir, name) }
	for _, c := range []struct {
		name    string
		command string
		args    []string
		tiles   bool // has at least one tile phase
	}{
		{"convert cog-wsi", "convert", []string{"convert", "--to", "cog-wsi", "-o", out("a.tiff"), src}, true},
		{"convert svs", "convert", []string{"convert", "--to", "svs", "-o", out("a.svs"), src}, true},
		{"convert tiff jpeg2000", "convert", []string{"convert", "--to", "tiff", "--codec", "jpeg2000", "-o", out("b.tiff"), src}, true},
		{"convert ome-tiff", "convert", []string{"convert", "--to", "ome-tiff", "-o", out("a.ome.tiff"), src}, true},
		{"convert dzi", "convert", []string{"convert", "--to", "dzi", "-o", out("a.dzi"), src}, true},
		{"convert szi", "convert", []string{"convert", "--to", "szi", "-o", out("a.szi"), src}, true},
		{"convert dicom", "convert", []string{"convert", "--to", "dicom", "-o", out("dcm"), src}, true},
		{"convert bif", "convert", []string{"convert", "--to", "bif", "-o", out("a.bif"), src}, true},
		{"convert ife", "convert", []string{"convert", "--to", "ife", "-o", out("a.iris"), src}, true},
		{"downsample", "downsample", []string{"downsample", "--factor", "2", "-o", out("ds.svs"), src}, true},
		{"crop", "crop", []string{"crop", "--rect", "100,100,1000,800", "-o", out("crop.svs"), src}, true},
		{"crop lossless", "crop", []string{"crop", "--lossless", "--rect", "100,100,1000,800", "-o", out("cropl.svs"), src}, true},
		{"label remove", "label remove", []string{"label", "remove", "-o", out("nolabel.svs"), src}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			ev, _ := runEvents(t, bin, c.args...)
			if len(ev) < 2 {
				t.Fatalf("%d events, want start … done", len(ev))
			}
			first, last := ev[0], ev[len(ev)-1]
			if first.Event != "start" || first.Schema != 1 || first.Command != c.command || first.Input != src {
				t.Errorf("first event %+v, want start (schema 1) of %q on the input", first, c.command)
			}
			if last.Event != "done" || last.Bytes <= 0 || last.Output == "" {
				t.Errorf("last event %+v, want done with the output and its size", last)
			}
			var phase *progressEvent
			tilePhases := 0
			for i := range ev[1 : len(ev)-1] {
				e := ev[1+i]
				switch e.Event {
				case "phase":
					if phase != nil && phase.Total > 0 && phase.Done != phase.Total {
						t.Errorf("phase %q ended at %d/%d", phase.Label, phase.Done, phase.Total)
					}
					e := e
					phase = &e
					if e.Total > 0 {
						tilePhases++
						if e.Unit != "tiles" {
							t.Errorf("phase %+v: unit %q, want tiles", e, e.Unit)
						}
					}
				case "progress":
					if phase == nil || e.Label != phase.Label || e.Total != phase.Total || e.Done > e.Total || e.Done <= phase.Done {
						t.Errorf("progress %+v doesn't follow phase %+v", e, phase)
						continue
					}
					phase.Done = e.Done
				default:
					t.Errorf("unexpected event %+v between start and done", e)
				}
			}
			if phase != nil && phase.Total > 0 && phase.Done != phase.Total {
				t.Errorf("phase %q ended at %d/%d", phase.Label, phase.Done, phase.Total)
			}
			if c.tiles && tilePhases == 0 {
				t.Error("no tile phase")
			}
		})
	}
}

// TestProgressDefaultUnchanged: without --progress, a piped run writes no
// events and no terminal escape codes, as before.
func TestProgressDefaultUnchanged(t *testing.T) {
	bin := buildOnce(t)
	src := filepath.Join(testdir(t), "svs", "CMU-1-Small-Region.svs")
	cmd := exec.Command(bin, "downsample", "--factor", "2", "-o", filepath.Join(t.TempDir(), "ds.svs"), src)
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	if bytes.Contains(b, []byte(`{"event"`)) || bytes.Contains(b, []byte("\x1b[")) {
		t.Errorf("default piped output has events or escape codes:\n%q", b)
	}
}

// TestProgressEventsWithJSONLogs: with --log-format json too, the two kinds
// of line stay apart: events have "event", log records never do.
func TestProgressEventsWithJSONLogs(t *testing.T) {
	bin := buildOnce(t)
	src := filepath.Join(testdir(t), "svs", "CMU-1-Small-Region.svs")
	ev, other := runEvents(t, bin, "--log-format", "json", "downsample", "--factor", "2", "-o", filepath.Join(t.TempDir(), "ds.svs"), src)
	if len(ev) < 3 {
		t.Fatalf("%d events", len(ev))
	}
	logs := 0
	for _, l := range other {
		var m map[string]any
		if json.Unmarshal([]byte(l), &m) != nil {
			continue
		}
		logs++
		if _, ok := m["event"]; ok {
			t.Errorf("log record has an event key: %s", l)
		}
		if _, ok := m["msg"]; !ok {
			t.Errorf("JSON stderr line is neither an event nor a log record: %s", l)
		}
	}
	if logs == 0 {
		t.Error("no JSON log records")
	}
}
