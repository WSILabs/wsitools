package jpegxl

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestCheckRecompressible(t *testing.T) {
	jpg, err := os.ReadFile("testdata/aperio.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckRecompressible(jpg); err != nil {
		t.Fatalf("aperio.jpg: %v", err)
	}
	sof := bytes.Index(jpg, []byte{0xFF, 0xC0})
	if sof < 0 {
		t.Fatal("no SOF0")
	}
	for _, c := range []struct {
		name string
		edit func(b []byte)
		want string
	}{
		{"arithmetic", func(b []byte) { b[sof+1] = 0xC9 }, "arithmetic"},
		{"lossless", func(b []byte) { b[sof+1] = 0xC3 }, "lossless"},
		{"12-bit", func(b []byte) { b[sof+4] = 12 }, "12-bit"},
		{"cmyk", func(b []byte) { b[sof+9] = 4 }, "4 components"},
		{"not a jpeg", func(b []byte) { b[0] = 0 }, "not a JPEG"},
	} {
		b := append([]byte(nil), jpg...)
		c.edit(b)
		err := CheckRecompressible(b)
		if !errors.Is(err, ErrNotReversible) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want %q", c.name, err, c.want)
		}
	}
}
