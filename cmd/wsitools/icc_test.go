package main

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/png"
	"io"
	"testing"

	"github.com/wsilabs/wsitools/internal/source"
)

func TestParseICC(t *testing.T) {
	for in, want := range map[string]source.ColorChoice{
		"": source.ColorEmbed, "embed": source.ColorEmbed, "apply": source.ColorSRGB, "ignore": source.ColorIgnore,
	} {
		got, err := parseICC(in)
		if err != nil || got != want {
			t.Errorf("parseICC(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	if _, err := parseICC("srgb"); err == nil {
		t.Error("parseICC(srgb) passed")
	}
}

func TestWriteICC(t *testing.T) {
	defer source.SelectColor(source.ColorEmbed)
	p := []byte("profile")
	for c, keep := range map[source.ColorChoice]bool{source.ColorEmbed: true, source.ColorIgnore: false, source.ColorSRGB: false} {
		source.SelectColor(c)
		if got := source.WriteICC(p); (got != nil) != keep {
			t.Errorf("%v: WriteICC = %q, want kept %v", c, got, keep)
		}
	}
}

// TestPNGWithICC checks the iCCP chunk: right after IHDR, a valid CRC, the
// profile back after zlib, and a PNG that still decodes.
func TestPNGWithICC(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 3))); err != nil {
		t.Fatal(err)
	}
	profile := bytes.Repeat([]byte("icc-profile "), 100)
	out, err := pngWithICC(buf.Bytes(), profile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := png.Decode(bytes.NewReader(out)); err != nil {
		t.Fatalf("the PNG doesn't decode: %v", err)
	}
	at := 8 + 25
	n := int(binary.BigEndian.Uint32(out[at:]))
	if string(out[at+4:at+8]) != "iCCP" {
		t.Fatalf("chunk after IHDR is %q", out[at+4:at+8])
	}
	chunk := out[at+4 : at+8+n]
	if crc := binary.BigEndian.Uint32(out[at+8+n:]); crc != crc32.ChecksumIEEE(chunk) {
		t.Error("bad CRC")
	}
	data := chunk[4:]
	z := bytes.IndexByte(data, 0)
	if string(data[:z]) != "ICC Profile" || data[z+1] != 0 {
		t.Fatalf("name %q, method %d", data[:z], data[z+1])
	}
	r, err := zlib.NewReader(bytes.NewReader(data[z+2:]))
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(r)
	if !bytes.Equal(got, profile) {
		t.Error("the profile doesn't come back")
	}
	if _, err := pngWithICC([]byte("not a png"), profile); err == nil {
		t.Error("pngWithICC took a non-PNG")
	}
}
