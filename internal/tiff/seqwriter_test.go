package tiff

import (
	"bytes"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
)

// TestSeqWriterMatchesWriteAt writes the same positioned pieces through plain
// os.File.WriteAt and through SeqWriter and requires byte-identical files:
// in-order pieces with alignment gaps (the COG-WSI tile area), large gaps
// (holes), and backward jumps.
func TestSeqWriterMatchesWriteAt(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	type piece struct {
		off  int64
		data []byte
	}
	var pieces []piece
	cur := int64(4096)
	for i := 0; i < 3000; i++ {
		n := 1 + r.Intn(9000)
		d := make([]byte, n)
		r.Read(d)
		switch k := r.Intn(100); {
		case k < 2: // large forward gap: left as a hole
			cur += 100000
		case k < 4: // backward jump into an earlier region (overwrite)
			cur = int64(r.Intn(int(cur)))
		default: // 16-byte alignment, as the COG-WSI layout does
			cur = (cur + 15) / 16 * 16
		}
		pieces = append(pieces, piece{cur, d})
		cur += int64(n)
	}

	dir := t.TempDir()
	want := filepath.Join(dir, "writeat")
	got := filepath.Join(dir, "seq")

	f, err := os.Create(want)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range pieces {
		if _, err := f.WriteAt(p.data, p.off); err != nil {
			t.Fatal(err)
		}
	}
	f.Close()

	g, err := os.Create(got)
	if err != nil {
		t.Fatal(err)
	}
	sw := NewSeqWriter(g, 1<<16, 16)
	for _, p := range pieces {
		if n, err := sw.WriteAt(p.data, p.off); err != nil || n != len(p.data) {
			t.Fatalf("WriteAt(%d bytes @ %d) = %d, %v", len(p.data), p.off, n, err)
		}
	}
	if err := sw.Flush(); err != nil {
		t.Fatal(err)
	}
	g.Close()

	a, _ := os.ReadFile(want)
	b, _ := os.ReadFile(got)
	if !bytes.Equal(a, b) {
		t.Fatalf("SeqWriter output differs from WriteAt: %d vs %d bytes", len(b), len(a))
	}
}

// TestSeqWriterZeroFillsSmallGaps: a gap below maxPad is written as zeros; one at
// or above it is seeked over.
func TestSeqWriterZeroFillsSmallGaps(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "f"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sw := NewSeqWriter(f, 64, 16)
	mustW := func(p []byte, off int64) {
		t.Helper()
		if _, err := sw.WriteAt(p, off); err != nil {
			t.Fatal(err)
		}
	}
	mustW([]byte("ab"), 0)
	mustW([]byte("cd"), 5)  // 3-byte gap: zero-filled
	mustW([]byte("ef"), 40) // 33-byte gap: seek
	if err := sw.Flush(); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(f.Name())
	want := append([]byte("ab\x00\x00\x00cd"), make([]byte, 33)...)
	want = append(want, "ef"...)
	if !bytes.Equal(b, want) {
		t.Fatalf("got %q\nwant %q", b, want)
	}
}

func TestSeqWriterRejectsNegativeOffset(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "f"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := NewSeqWriter(f, 64, 16).WriteAt([]byte("x"), -1); err == nil {
		t.Fatal("negative offset accepted")
	}
}
