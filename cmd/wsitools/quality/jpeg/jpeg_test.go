package jpeg

import (
	"bytes"
	"encoding/binary"
	"image"
	stdjpeg "image/jpeg"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsitools/cmd/wsitools/quality"
)

// encodeJPEG encodes a 16x16 YCbCr 4:2:0 image at quality q using
// Go's standard library JPEG encoder (always 4:2:0).
func encodeJPEG(t *testing.T, q int) []byte {
	t.Helper()
	img := image.NewYCbCr(image.Rect(0, 0, 16, 16), image.YCbCrSubsampleRatio420)
	for i := range img.Y {
		img.Y[i] = 128
	}
	var buf bytes.Buffer
	if err := stdjpeg.Encode(&buf, img, &stdjpeg.Options{Quality: q}); err != nil {
		t.Fatalf("encode: %v", err)
	}
	return buf.Bytes()
}

// buildJPEGWithSampling builds a minimal JPEG with a hand-crafted SOF0
// segment specifying the given Y horizontal/vertical sampling factors.
// Cb and Cr always use 1,1. This allows testing 4:4:4 (Y H=1,V=1),
// 4:2:2 (Y H=2,V=1), and 4:2:0 (Y H=2,V=2) without needing a
// full JPEG encoder that supports subsampling control.
func buildJPEGWithSampling(t *testing.T, yH, yV byte) []byte {
	t.Helper()
	// Build a minimal JPEG: SOI + DQT + SOF0 + SOS (truncated is fine;
	// the inspector stops at SOS).

	var b bytes.Buffer

	// SOI
	b.Write([]byte{0xFF, 0xD8})

	// DQT (Define Quantization Table): 8-bit luma table (all 16s → Q≈84).
	// Format: 0xFF 0xDB, length (2+1+64=67), precision|id=0x00, 64 bytes.
	dqtPayload := make([]byte, 65) // 1 byte precision+id + 64 byte table
	dqtPayload[0] = 0x00           // 8-bit precision, table id 0
	for i := 1; i <= 64; i++ {
		dqtPayload[i] = 16 // uniform value
	}
	b.Write([]byte{0xFF, 0xDB})
	writeUint16BE(&b, uint16(2+len(dqtPayload)))
	b.Write(dqtPayload)

	// SOF0 (Baseline DCT): 3 components.
	// Length = 2 + 1 + 2 + 2 + 1 + 3*3 = 17
	sofPayload := []byte{
		8,          // precision
		0x00, 0x10, // height = 16
		0x00, 0x10, // width  = 16
		3,                  // number of components
		1, (yH<<4 | yV), 0, // Y: id=1, H/V sampling, quant table 0
		2, 0x11, 0, // Cb: id=2, 1x1 sampling, quant table 0
		3, 0x11, 0, // Cr: id=3, 1x1 sampling, quant table 0
	}
	b.Write([]byte{0xFF, 0xC0})
	writeUint16BE(&b, uint16(2+len(sofPayload)))
	b.Write(sofPayload)

	// SOS — inspector stops here; no actual scan data needed.
	b.Write([]byte{0xFF, 0xDA})

	return b.Bytes()
}

func writeUint16BE(b *bytes.Buffer, v uint16) {
	var buf [2]byte
	binary.BigEndian.PutUint16(buf[:], v)
	b.Write(buf[:])
}

func TestJPEGInspectorRegistered(t *testing.T) {
	insp, ok := quality.For(wsireader.CompressionJPEG)
	if !ok {
		t.Fatalf("JPEG inspector not registered")
	}
	if insp.Compression() != wsireader.CompressionJPEG {
		t.Errorf("Compression(): got %v, want JPEG", insp.Compression())
	}
}

func TestInspectJPEGQualityEstimate(t *testing.T) {
	cases := []int{50, 75, 90}
	insp := &inspector{}
	for _, q := range cases {
		b := encodeJPEG(t, q)
		info, err := insp.Inspect(b)
		if err != nil {
			t.Fatalf("Inspect(Q=%d): %v", q, err)
		}
		// Allow ±10 since the standard libjpeg table → Q mapping
		// isn't an exact inverse.
		if info.QualityEstimate < q-10 || info.QualityEstimate > q+10 {
			t.Errorf("Q=%d: estimate %d outside [%d, %d]", q, info.QualityEstimate, q-10, q+10)
		}
		if info.Codec != "JPEG" {
			t.Errorf("Codec: got %q, want \"JPEG\"", info.Codec)
		}
		if info.Lossless {
			t.Errorf("Lossless should be false for JPEG")
		}
	}
}

func TestInspectJPEGChromaSubsampling(t *testing.T) {
	cases := []struct {
		yH, yV byte
		want   string
	}{
		{1, 1, "4:4:4"},
		{2, 1, "4:2:2"},
		{2, 2, "4:2:0"},
	}
	insp := &inspector{}
	for _, c := range cases {
		b := buildJPEGWithSampling(t, c.yH, c.yV)
		info, err := insp.Inspect(b)
		if err != nil {
			t.Fatalf("Inspect(%s): %v", c.want, err)
		}
		if info.ChromaSubsampling != c.want {
			t.Errorf("sampling Y H=%d,V=%d: got %q, want %q", c.yH, c.yV, info.ChromaSubsampling, c.want)
		}
	}
}

func TestInspectJPEGTruncated(t *testing.T) {
	// JPEG SOI only (no DQT/SOF) — should error.
	insp := &inspector{}
	_, err := insp.Inspect([]byte{0xFF, 0xD8})
	if err == nil {
		t.Error("expected error on truncated JPEG, got nil")
	}
}

func TestInspectJPEGNonJPEG(t *testing.T) {
	insp := &inspector{}
	_, err := insp.Inspect([]byte("Not a JPEG"))
	if err == nil {
		t.Error("expected error on non-JPEG bytes, got nil")
	}
}

// buildJPEGWithTables builds a minimal 3-component JPEG whose Y component uses
// luma (table 0) and whose Cb and Cr use chroma (table 1), both in DQT order.
func buildJPEGWithTables(luma, chroma []byte) []byte {
	var b bytes.Buffer
	b.Write([]byte{0xFF, 0xD8})
	for id, tbl := range [][]byte{luma, chroma} {
		b.Write([]byte{0xFF, 0xDB})
		writeUint16BE(&b, uint16(3+len(tbl)))
		b.WriteByte(byte(id))
		b.Write(tbl)
	}
	b.Write([]byte{0xFF, 0xC0})
	sof := []byte{8, 0, 16, 0, 16, 3, 1, 0x22, 0, 2, 0x11, 1, 3, 0x11, 1}
	writeUint16BE(&b, uint16(2+len(sof)))
	b.Write(sof)
	b.Write([]byte{0xFF, 0xDA})
	return b.Bytes()
}

// TestInspectJPEGQualityExact: Go's encoder scales the Annex K tables as
// libjpeg does (with force_baseline), so the estimate is its quality exactly,
// at every quality, with no custom-table note (wsitools#253).
func TestInspectJPEGQualityExact(t *testing.T) {
	insp := &inspector{}
	for q := 1; q <= 100; q++ {
		info, err := insp.Inspect(encodeJPEG(t, q))
		if err != nil {
			t.Fatalf("Inspect(Q=%d): %v", q, err)
		}
		if info.QualityEstimate != q {
			t.Errorf("Q=%d: estimate %d", q, info.QualityEstimate)
		}
		if strings.Contains(info.Notes, "custom quantization table") {
			t.Errorf("Q=%d: notes %q", q, info.Notes)
		}
	}
}

// TestInspectJPEGQualityGT450: a Leica GT450 tile's tables (c021b_leica.svs,
// whose ImageDescription says Q=91) are IJG q91's, so the estimate is 91, not
// the 90 the averaged estimate gave (wsitools#253).
func TestInspectJPEGQualityGT450(t *testing.T) {
	luma := []byte{3, 2, 2, 3, 2, 2, 3, 3, 2, 3, 3, 3, 3, 3, 4, 7, 5, 4, 4, 4, 4, 9, 6, 7, 5, 7, 10, 9, 11, 11, 10, 9,
		10, 10, 12, 13, 17, 14, 12, 12, 16, 12, 10, 10, 14, 20, 15, 16, 17, 18, 19, 19, 19, 11, 14, 20, 22, 20, 18, 22, 17, 18, 19, 18}
	chroma := bytes.Repeat([]byte{18}, 64)
	copy(chroma, []byte{3, 3, 3, 4, 4, 4, 8, 5, 5, 8, 18, 12, 10, 12})
	info, err := (&inspector{}).Inspect(buildJPEGWithTables(luma, chroma))
	if err != nil {
		t.Fatal(err)
	}
	if info.QualityEstimate != 91 || info.Notes != "" {
		t.Errorf("estimate %d, notes %q; want 91 and none", info.QualityEstimate, info.Notes)
	}
}

// TestIJGQualityUnbaselined: libjpeg without force_baseline stores entries
// above 255 (16-bit tables); those match exactly too.
func TestIJGQualityUnbaselined(t *testing.T) {
	for _, q := range []int{1, 5, 10, 20} {
		luma, chroma := ijgTable(&stdLuma, q, 32767), ijgTable(&stdChroma, q, 32767)
		if got, ok := ijgQuality(&luma, &chroma); !ok || got != q {
			t.Errorf("q%d: ijgQuality = %d, %v", q, got, ok)
		}
	}
}

// TestInspectJPEGQualityCustom: a table no libjpeg quality produces (a flat
// one, and the Annex K luma at q91 with q80's chroma) gets the
// averaged estimate and the custom-table note.
func TestInspectJPEGQualityCustom(t *testing.T) {
	flat := bytes.Repeat([]byte{16}, 64)
	info, err := (&inspector{}).Inspect(buildJPEGWithTables(flat, flat))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(info.Notes, "custom quantization table") {
		t.Errorf("flat table: notes %q, want the custom-table note", info.Notes)
	}
	if _, ok := ijgQuality(new([64]int), nil); ok {
		t.Error("all-zero table matched an IJG quality")
	}
	l91, c80 := ijgTable(&stdLuma, 91, 255), ijgTable(&stdChroma, 80, 255)
	if q, ok := ijgQuality(&l91, &c80); ok {
		t.Errorf("q91 luma with q80 chroma matched q%d", q)
	}
	lb, cb := make([]byte, 64), make([]byte, 64)
	for i := range lb {
		lb[i], cb[i] = byte(l91[i]), byte(c80[i])
	}
	info, err = (&inspector{}).Inspect(buildJPEGWithTables(lb, cb))
	if err != nil {
		t.Fatal(err)
	}
	if info.QualityEstimate != 91 || !strings.Contains(info.Notes, "custom quantization table") {
		t.Errorf("q91 luma, q80 chroma: estimate %d, notes %q; want the averaged 91 and the custom-table note", info.QualityEstimate, info.Notes)
	}
}
