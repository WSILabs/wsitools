package pzlib

import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"io"
	"math/rand"
	"sync/atomic"
	"testing"
)

// TestCompressRoundTrip: the pieces concatenate into a zlib stream that
// decompresses to the input, for empty, sub-chunk, exact-multiple and
// ragged sizes, and the progress callback sees every byte.
func TestCompressRoundTrip(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for _, size := range []int{0, 1, 1000, 4096, 4096 * 3, 4096*3 + 17, 100000} {
		data := make([]byte, size)
		// Compressible but not trivial: runs of random bytes.
		for i := 0; i < size; {
			b, run := byte(rng.Intn(256)), 1+rng.Intn(40)
			for j := 0; j < run && i < size; j++ {
				data[i] = b
				i++
			}
		}
		var seen atomic.Int64
		pieces, err := Compress(data, flate.DefaultCompression, 4096, 3, func(n int) { seen.Add(int64(n)) })
		if err != nil {
			t.Fatalf("size %d: %v", size, err)
		}
		if want := max(1, (size+4095)/4096); len(pieces) != want {
			t.Errorf("size %d: %d pieces, want %d", size, len(pieces), want)
		}
		if seen.Load() != int64(size) {
			t.Errorf("size %d: progress saw %d bytes", size, seen.Load())
		}
		zr, err := zlib.NewReader(bytes.NewReader(bytes.Join(pieces, nil)))
		if err != nil {
			t.Fatalf("size %d: %v", size, err)
		}
		got, err := io.ReadAll(zr)
		if err != nil {
			t.Fatalf("size %d: %v", size, err)
		}
		if err := zr.Close(); err != nil {
			t.Fatalf("size %d: close (checksum): %v", size, err)
		}
		if !bytes.Equal(got, data) {
			t.Errorf("size %d: round trip differs", size)
		}
	}
}
