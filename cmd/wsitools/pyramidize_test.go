package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
)

// TestDepyramidizeRecordsEncoding (wsitools#213): depyramidize records each
// dropped JPEG level's tables and colorspace, once where levels share
// them, and drops them where a DICOM's record would run past 1024.
func TestDepyramidizeRecordsEncoding(t *testing.T) {
	a := &jpegEncoding{dqt: []byte{0xFF, 0xDB, 0x00, 0x43, 0x00, 1, 2, 3}, tq: "000", rgb: true}
	b := &jpegEncoding{dqt: []byte{0xFF, 0xDB, 0x00, 0x43, 0x00, 9}, tq: "011"}
	levels := []depyrLevel{
		{size: wsireader.Size{W: 4000, H: 4000}, tile: wsireader.Size{W: 256, H: 256}, codec: "jpeg"},
		{size: wsireader.Size{W: 1000, H: 1000}, tile: wsireader.Size{W: 256, H: 256}, codec: "jpeg", quality: "q59", enc: a},
		{size: wsireader.Size{W: 250, H: 250}, tile: wsireader.Size{W: 256, H: 256}, codec: "jpeg", quality: "q59", enc: a},
		{size: wsireader.Size{W: 125, H: 125}, tile: wsireader.Size{W: 256, H: 256}, codec: "jpeg", quality: "q70", enc: b},
	}
	got := depyramidizeProvenance(levels, true)
	for _, want := range []string{"1:1000x1000/256/jpeg/q59/rgb/tq000/_9sAQwABAgM,", "2:250x250/256/jpeg/q59/same,", "3:125x125/256/jpeg/q70/ycbcr/tq011/_9sAQwAJ"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %q", want, got)
		}
	}
	// It reads back.
	rec, err := parseDepyrRecord(got)
	if err != nil || len(rec) != 3 {
		t.Fatalf("%v, %d levels", err, len(rec))
	}
	if !bytes.Equal(rec[0].enc.dqt, a.dqt) || rec[0].enc.tq != "000" || !rec[0].enc.rgb || rec[1].enc != rec[0].enc ||
		!bytes.Equal(rec[2].enc.dqt, b.dqt) || rec[2].enc.rgb || rec[0].q != 59 || rec[2].w != 125 {
		t.Errorf("read back %+v", rec)
	}
	// A DICOM record too long for its Derivation Description keeps no tables.
	long := &jpegEncoding{dqt: bytes.Repeat([]byte{7}, 900), tq: "011"}
	levels[1].enc, levels[3].enc = long, &jpegEncoding{dqt: bytes.Repeat([]byte{8}, 900), tq: "011"}
	if p := depyramidizeProvenanceFor(levels, "dicom", ""); len(p) > depyrDICOMMax || strings.Contains(p, "tq011") {
		t.Errorf("DICOM record %d long, with tables", len(p))
	}
	if p := depyramidizeProvenanceFor(levels, "svs", ""); !strings.Contains(p, "tq011") {
		t.Error("an SVS record lost its tables")
	}
}

func TestParseDepyrRecord(t *testing.T) {
	for _, c := range []struct {
		in   string
		n    int
		fail bool
	}{
		{"wsitools/0.48.0 depyramidize kept=0 dropped=none", 0, false},
		{"", 0, false},
		{"wsitools/0.48.0 depyramidize kept=0 dropped=1:11500x8228/256/jpeg/q59,2:2875x2057/512x256/jpeg2000", 2, false},
		{"wsitools/0.48.0 depyramidize kept=0 dropped=1:11500x8228/256/jpeg/q59/same", 0, true}, // nothing before
		{"wsitools/0.48.0 depyramidize kept=0 dropped=1:11500/256/jpeg", 0, true},
	} {
		rec, err := parseDepyrRecord(c.in)
		if (err != nil) != c.fail || len(rec) != c.n {
			t.Errorf("%q: %d levels, %v", c.in, len(rec), err)
		}
	}
	rec, _ := parseDepyrRecord("x depyramidize kept=0 dropped=1:2875x2057/512x256/jpeg2000/lossless")
	if l := rec[0]; l.tileW != 512 || l.tileH != 256 || l.codec != "jpeg2000" || l.quality != "lossless" || l.q != 0 {
		t.Errorf("%+v", l)
	}
}

// TestPyrChain: the engine's chain runs level 0's octaves down to the last
// rebuilt level; the others, level 0 included, only feed the descent; the
// rebuilt levels have their recorded sizes for the writers.
func TestPyrChain(t *testing.T) {
	r := &pyrRun{
		l0:     pyrLevel{factor: 1, w: 46000, h: 32914, tileW: 256, tileH: 256},
		levels: []pyrLevel{{factor: 4, w: 11500, h: 8228, tileW: 256, tileH: 256}, {factor: 16, w: 2875, h: 2057, tileW: 256, tileH: 256}},
	}
	chain := pyrChain(r, false)
	if len(chain) != 5 {
		t.Fatalf("%d levels in the chain, want 5 (1, 2, 4, 8, 16)", len(chain))
	}
	for i, c := range chain {
		written := i == 2 || i == 4
		if c.Intermediate == written {
			t.Errorf("level %d (1/%d): intermediate %v", i, 1<<i, c.Intermediate)
		}
	}
	if c := chain[2]; c.Index != 0 || c.SinkWidth != 11500 || c.SinkHeight != 8228 || c.Width != 11500 || c.Height != 8229 || c.Rows != 33 {
		t.Errorf("level 1/4: %+v", c)
	}
	if c := chain[4]; c.Index != 1 || c.SinkHeight != 2057 {
		t.Errorf("level 1/16: %+v", c)
	}
	if byPos := pyrChain(r, true); byPos[2].Index != 2 || byPos[4].Index != 4 || byPos[1].Index != 1 {
		t.Errorf("by position: %d, %d, %d", byPos[1].Index, byPos[2].Index, byPos[4].Index)
	}
}

func TestParseLevelFactors(t *testing.T) {
	if f, err := parseLevelFactors(" 4, 8,16"); err != nil || len(f) != 3 || f[2] != 16 {
		t.Errorf("%v, %v", f, err)
	}
	if f, err := parseLevelFactors(""); err != nil || f != nil {
		t.Errorf("%v, %v", f, err)
	}
	if _, err := parseLevelFactors("4,x"); err == nil {
		t.Error("4,x accepted")
	}
}

// TestJPEGEncodingFrom reads an Aperio tile's tables, its components'
// table numbers and its colorspace.
func TestJPEGEncodingFrom(t *testing.T) {
	jpg, err := os.ReadFile("../../internal/codec/jpegxl/testdata/aperio.jpg")
	if err != nil {
		t.Fatal(err)
	}
	e, ok := jpegEncodingFrom(jpg)
	if !ok || !e.rgb || e.tq != "000" || len(e.dqt) == 0 || e.dqt[0] != 0xFF || e.dqt[1] != 0xDB {
		t.Errorf("%+v, %v", e, ok)
	}
	if _, ok := jpegEncodingFrom([]byte{0xFF, 0xD8, 0xFF, 0xD9}); ok {
		t.Error("an empty JPEG has an encoding")
	}
}

func TestWithoutProvenance(t *testing.T) {
	dp := "wsitools/0.48.0 depyramidize kept=0 dropped=1:100x100/256/jpeg/q59"
	desc := withAperioProvenance("Aperio Image Library v10.0.51\r\n46920x33014 (256x256) JPEG/RGB Q=30|AppMag = 20", dp)
	if got := withoutProvenance(desc, "depyramidize"); strings.Contains(got, "Depyramidize") || !strings.HasSuffix(got, "|AppMag = 20") {
		t.Errorf("%q", got)
	}
	xml := withOMEProvenance("<OME><Image/></OME>", dp)
	if got := withoutProvenance(xml, "depyramidize"); got != "<OME><Image/></OME>" {
		t.Errorf("%q", got)
	}
}

// TestSamplePosition: sample tiles cover the grid without repeating, and a
// sample as large as the grid is every tile.
func TestSamplePosition(t *testing.T) {
	seen := map[[2]int]bool{}
	for j := range 64 {
		c, r := samplePosition(j, 64, 100, 80)
		if c < 0 || c >= 100 || r < 0 || r >= 80 {
			t.Fatalf("sample %d at (%d,%d), off the grid", j, c, r)
		}
		seen[[2]int{c, r}] = true
	}
	if len(seen) < 60 {
		t.Errorf("%d distinct tiles of 64 samples", len(seen))
	}
	all := map[[2]int]bool{}
	for j := range 12 {
		c, r := samplePosition(j, 12, 4, 3)
		all[[2]int{c, r}] = true
	}
	if len(all) != 12 {
		t.Errorf("%d of 12 tiles", len(all))
	}
}
