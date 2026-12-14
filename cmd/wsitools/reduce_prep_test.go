package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
)

func TestResolveReduceFactor(t *testing.T) {
	for _, c := range []struct {
		factor, targetMag int
		srcMag            float64
		want              int
		err               string
	}{
		{factor: 2, want: 2},
		{factor: 16, want: 16},
		{factor: 3, err: "--factor must be one of"},
		{factor: 1, err: "--factor must be one of"},
		{targetMag: 10, srcMag: 40, want: 4},
		{factor: 2, targetMag: 20, srcMag: 40, want: 2}, // --target-mag wins
		{targetMag: 10, srcMag: 0, err: "source magnification is unknown"},
		{targetMag: 15, srcMag: 40, err: "not a valid power-of-2"},
		{targetMag: 40, srcMag: 40, err: "not a valid power-of-2"}, // ratio 1
	} {
		got, err := resolveReduceFactor(c.factor, c.targetMag, c.srcMag)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%+v: err %v, want %q", c, err, c.err)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("%+v: got %d, %v; want %d", c, got, err, c.want)
		}
	}
}

func TestReducedL0Size(t *testing.T) {
	if w, h, err := reducedL0Size(wsireader.Size{W: 1001, H: 999}, 4); err != nil || w != 250 || h != 249 {
		t.Errorf("got %dx%d, %v; want 250x249", w, h, err)
	}
	if _, _, err := reducedL0Size(wsireader.Size{W: 1000, H: 7}, 8); err == nil {
		t.Error("want a degenerate-size error")
	}
}

func TestCheckReducePaths(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "in.svs")
	out := filepath.Join(dir, "out.svs")
	if err := os.WriteFile(in, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if w, err := checkReducePaths(in, out, false, 85, 0); err != nil || w != 1 {
		t.Errorf("valid: workers %d, err %v; want 1, nil", w, err)
	}
	for name, c := range map[string]struct {
		in, out string
		force   bool
		quality int
		err     string
	}{
		"quality":   {in, out, false, 0, "--quality must be"},
		"no input":  {filepath.Join(dir, "missing"), out, false, 85, "input:"},
		"exists":    {in, in + ".x", false, 85, ""},
		"same path": {in, in, true, 85, "same"},
	} {
		if name == "exists" {
			if err := os.WriteFile(c.out, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := checkReducePaths(c.in, c.out, false, c.quality, 1); err == nil || !strings.Contains(err.Error(), "--force") {
				t.Errorf("exists: err %v, want --force hint", err)
			}
			if _, err := checkReducePaths(c.in, c.out, true, c.quality, 1); err != nil {
				t.Errorf("exists+force: %v", err)
			}
			continue
		}
		if _, err := checkReducePaths(c.in, c.out, c.force, c.quality, 1); err == nil || !strings.Contains(err.Error(), c.err) {
			t.Errorf("%s: err %v, want %q", name, err, c.err)
		}
	}
}
