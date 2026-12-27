package jpegxl

import (
	"os"
	"testing"
)

func TestHasJPEGDigest(t *testing.T) {
	plain, err := os.ReadFile("testdata/aperio-cjxl013-lfs0.jxl")
	if err != nil {
		t.Fatal(err)
	}
	if HasJPEGDigest(plain) {
		t.Error("cjxl's container has a digest")
	}
	for _, b := range [][]byte{nil, {0, 0, 0, 9}, {0, 0, 0, 1, 'u', 'u', 'i', 'd'}} {
		if HasJPEGDigest(b) {
			t.Errorf("% x has a digest", b)
		}
	}
}
