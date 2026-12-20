package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestResolveProgressMode(t *testing.T) {
	for _, c := range []struct {
		flag       string
		quiet, tty bool
		want       progressMode
	}{
		{"auto", false, true, progressBarMode},
		{"auto", false, false, progressNone}, // a pipe: unchanged, nothing
		{"auto", true, true, progressNone},
		{"", false, true, progressBarMode},
		{"bar", false, false, progressBarMode},
		{"bar", true, true, progressNone},
		{"json", false, false, progressJSON},
		{"json", false, true, progressJSON},
		{"json", true, false, progressJSON}, // explicit json wins over --quiet
		{"none", false, true, progressNone},
	} {
		got, err := resolveProgressMode(c.flag, c.quiet, c.tty)
		if err != nil || got != c.want {
			t.Errorf("resolveProgressMode(%q, quiet=%v, tty=%v) = %v, %v; want %v", c.flag, c.quiet, c.tty, got, err, c.want)
		}
	}
	if _, err := resolveProgressMode("ndjson", false, false); err == nil {
		t.Error("an unknown --progress value was accepted")
	}
}

// captureEvents switches --progress json on with events going to a buffer.
func captureEvents(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	oldMode, oldOut := currentProgressMode, eventOut
	currentProgressMode, eventOut = progressJSON, &buf
	t.Cleanup(func() { currentProgressMode, eventOut = oldMode, oldOut })
	return &buf
}

// decodeEvents parses NDJSON, requiring every line to be one object whose
// first key is "event".
func decodeEvents(t *testing.T, s string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSuffix(s, "\n"), "\n") {
		if !strings.HasPrefix(line, `{"event":`) {
			t.Fatalf("event line doesn't start with the event key: %q", line)
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("event line isn't JSON: %q: %v", line, err)
		}
		out = append(out, m)
	}
	return out
}

func TestProgressEventsPhaseAndThrottle(t *testing.T) {
	buf := captureEvents(t)
	const total = 5000
	bar := newTileProgress("encoding", total)
	for i := 0; i < total; i++ {
		bar.Increment()
	}
	bar.Wait()
	ev := decodeEvents(t, buf.String())
	if ev[0]["event"] != "phase" || ev[0]["label"] != "encoding" || ev[0]["total"] != float64(total) || ev[0]["unit"] != "tiles" {
		t.Fatalf("first event %v, want the encoding phase of %d tiles", ev[0], total)
	}
	progress := ev[1:]
	if len(progress) == 0 || len(progress) > 20 {
		t.Fatalf("%d progress events for a fast loop; want a few (throttled)", len(progress))
	}
	last := progress[len(progress)-1]
	if last["event"] != "progress" || last["done"] != float64(total) || last["total"] != float64(total) {
		t.Errorf("last event %v, want progress %d/%d", last, total, total)
	}
	prev := -1.0
	for _, e := range progress {
		if d := e["done"].(float64); d <= prev {
			t.Errorf("progress went from %v to %v", prev, d)
		} else {
			prev = d
		}
	}
}

func TestProgressEventsStartDone(t *testing.T) {
	buf := captureEvents(t)
	out := filepath.Join(t.TempDir(), "o.bin")
	if err := os.WriteFile(out, make([]byte, 1234), 0o644); err != nil {
		t.Fatal(err)
	}
	emitStart("label remove", "in.svs", out)
	startPhase("finalizing")
	emitDone(out, 0)
	ev := decodeEvents(t, buf.String())
	if len(ev) != 3 {
		t.Fatalf("%d events, want 3", len(ev))
	}
	if ev[0]["event"] != "start" || ev[0]["schema"] != float64(progressEventSchema) || ev[0]["command"] != "label remove" || ev[0]["input"] != "in.svs" {
		t.Errorf("start event %v", ev[0])
	}
	if ev[1]["event"] != "phase" || ev[1]["total"] != float64(0) {
		t.Errorf("indeterminate phase %v, want total 0", ev[1])
	}
	if ev[2]["event"] != "done" || ev[2]["bytes"] != float64(1234) || ev[2]["output"] != out {
		t.Errorf("done event %v", ev[2])
	}
}

func TestProgressEventsOffByDefault(t *testing.T) {
	var buf bytes.Buffer
	oldOut := eventOut
	eventOut = &buf
	defer func() { eventOut = oldOut }()
	if currentProgressMode == progressJSON {
		t.Fatal("json progress on by default")
	}
	emitStart("convert", "a", "b")
	bar := newTileProgress("encoding", 3)
	bar.Increment()
	emitDone("", 0)
	if buf.Len() != 0 {
		t.Errorf("events written without --progress json: %q", buf.String())
	}
}

// TestNoSlogEventKey keeps progress events and --log-format json records
// apart: events have a top-level "event" key, so no log call may log an
// attribute named "event".
func TestNoSlogEventKey(t *testing.T) {
	re := regexp.MustCompile(`slog\.[A-Za-z]+\([^\n]*"event"`)
	for _, dir := range []string{".", "../../internal"} {
		err := filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() || !strings.HasSuffix(p, ".go") {
				return err
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			if loc := re.Find(b); loc != nil {
				t.Errorf("%s logs an \"event\" attribute: %s", p, loc)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
