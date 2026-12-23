package ife

import (
	"bytes"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type tileKey struct{ level, col, row int }

// writeOrdered writes a 3-level pyramid (3x2, 2x1, 1x1 tiles; distinct blob per
// tile) with tiles in the given order, minus any in skip, and returns the bytes.
func writeOrdered(t *testing.T, order []tileKey, skip map[tileKey]bool) []byte {
	t.Helper()
	dir := t.TempDir()
	out := filepath.Join(dir, "out.iris")
	w, err := Create(out, Options{Encoding: encJPEG, XExtent: 768, YExtent: 512})
	if err != nil {
		t.Fatal(err)
	}
	w.AddLevel(3, 2)
	w.AddLevel(2, 1)
	w.AddLevel(1, 1)
	for _, k := range order {
		if skip[k] {
			continue
		}
		blob := bytes.Repeat([]byte{byte(k.level*16 + k.row*4 + k.col)}, 10+k.level*7+k.col*3+k.row)
		if err := w.WriteTile(k.level, k.col, k.row, blob); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Finalize(); err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".wsitools-") || strings.HasSuffix(e.Name(), ".spool") || strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("leftover %s", e.Name())
		}
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func allTiles() []tileKey {
	var ks []tileKey
	for l, g := range [][2]int{{3, 2}, {2, 1}, {1, 1}} {
		for r := 0; r < g[1]; r++ {
			for c := 0; c < g[0]; c++ {
				ks = append(ks, tileKey{l, c, r})
			}
		}
	}
	return ks
}

// TestWriterLayoutIndependentOfOrder: the file's bytes depend only on the tiles,
// not on the order WriteTile sees them (the retile engine's is nondeterministic).
func TestWriterLayoutIndependentOfOrder(t *testing.T) {
	for _, tc := range []struct {
		name string
		skip map[tileKey]bool
	}{
		{"full", nil},
		{"sparse", map[tileKey]bool{{0, 1, 0}: true, {1, 1, 0}: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := writeOrdered(t, allTiles(), tc.skip)
			rng := rand.New(rand.NewSource(1))
			for i := 0; i < 20; i++ {
				order := allTiles()
				rng.Shuffle(len(order), func(a, b int) { order[a], order[b] = order[b], order[a] })
				if got := writeOrdered(t, order, tc.skip); !bytes.Equal(got, want) {
					t.Fatalf("shuffle %d: file differs from the in-order write", i)
				}
			}
		})
	}
}

func TestWriterDuplicateTile(t *testing.T) {
	w, err := Create(filepath.Join(t.TempDir(), "out.iris"), Options{Encoding: encJPEG})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Abort()
	w.AddLevel(2, 1)
	w.AddLevel(1, 1)
	for _, k := range []tileKey{{1, 0, 0}, {0, 0, 0}} {
		if err := w.WriteTile(k.level, k.col, k.row, []byte{1}); err != nil {
			t.Fatal(err)
		}
	}
	for _, k := range []tileKey{{1, 0, 0}, {0, 0, 0}} { // spooled, then written
		if err := w.WriteTile(k.level, k.col, k.row, []byte{1}); err == nil {
			t.Errorf("rewriting tile %v: no error", k)
		}
	}
	if err := w.WriteTile(0, 2, 0, []byte{1}); err == nil {
		t.Error("tile outside the grid: no error")
	}
}

// TestWriterSkipTile: a skipped tile is absent, as one never written is, and
// in-order tiles after it are written at once rather than held or spooled.
func TestWriterSkipTile(t *testing.T) {
	skip := map[tileKey]bool{{0, 1, 0}: true, {1, 1, 0}: true}
	want := writeOrdered(t, allTiles(), skip)

	dir := t.TempDir()
	out := filepath.Join(dir, "out.iris")
	w, err := Create(out, Options{Encoding: encJPEG, XExtent: 768, YExtent: 512})
	if err != nil {
		t.Fatal(err)
	}
	w.AddLevel(3, 2)
	w.AddLevel(2, 1)
	w.AddLevel(1, 1)
	for _, k := range allTiles() {
		if skip[k] {
			if err := w.SkipTile(k.level, k.col, k.row); err != nil {
				t.Fatal(err)
			}
		} else {
			blob := bytes.Repeat([]byte{byte(k.level*16 + k.row*4 + k.col)}, 10+k.level*7+k.col*3+k.row)
			if err := w.WriteTile(k.level, k.col, k.row, blob); err != nil {
				t.Fatal(err)
			}
		}
		if w.memHeld != 0 {
			t.Fatalf("after tile %v: %d tiles held", k, w.memHeld)
		}
		for i := range w.levels {
			if w.levels[i].spool != nil {
				t.Fatalf("after tile %v: level %d spooled", k, i)
			}
		}
	}
	if err := w.SkipTile(0, 1, 0); err == nil {
		t.Error("skipping a slot twice: no error")
	}
	if err := w.Finalize(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Error("skipping tiles wrote a different file than leaving them out")
	}
}
