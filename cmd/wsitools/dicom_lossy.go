package main

import (
	"fmt"
	"image"

	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/dicomedit"
	"github.com/wsilabs/wsitools/internal/dicomwriter"
	"github.com/wsilabs/wsitools/internal/source"
)

// dicomLossy is a source's lossy compression history, for the DICOM writer
// to carry (wsitools#227): Lossy Image Compression stays "01" once any step
// was lossy (PS3.3 C.7.6.1.1.5), and Method and Ratio list every step.
//
// Frames copied as stored (a verbatim copy, a reversible JPEG XL archive or
// restore, sparsify, level 0 of a lossless crop or pyramidize) keep a DICOM
// source's recorded history as it is; from any other source their own
// coding is the one step. Re-encoded frames follow the history of the
// source's level 0: a DICOM source's recorded one, else its tiles' coding,
// with a ratio from its stored bytes.
type dicomLossy struct {
	recorded map[image.Point]dicomedit.LevelLossy // a DICOM source's, by level size
	l0       *dicomwriter.LossyHistory            // before a re-encode
}

// newDICOMLossy reads src's history; input is the path src was opened from.
func newDICOMLossy(src source.Source, input string) (*dicomLossy, error) {
	levels := src.Levels()
	if len(levels) == 0 {
		return &dicomLossy{}, nil
	}
	l0 := levels[0]
	d := &dicomLossy{}
	if src.Format() == string(wsireader.FormatDICOM) {
		d.recorded = dicomedit.LossyHistory(input)
		if r, ok := d.recorded[l0.Size()]; ok {
			d.l0 = &dicomwriter.LossyHistory{Lossy: r.Lossy, Methods: r.Methods, Ratios: r.Ratios}
			return d, nil
		}
	}
	h, err := dicomwriter.StoredLossy(l0)
	if err != nil {
		return nil, fmt.Errorf("lossy history: %w", err)
	}
	d.l0 = &h
	return d, nil
}

// copied is the history of frames copied as stored from the source level
// of size: a DICOM source's recorded one, else none (nil).
func (d *dicomLossy) copied(size image.Point) *dicomwriter.LossyHistory {
	r, ok := d.recorded[size]
	if !ok {
		return nil
	}
	return &dicomwriter.LossyHistory{Lossy: r.Lossy, Methods: r.Methods, Ratios: r.Ratios, Carried: true}
}

// asCopied is Options.LossyHistory for a pyramid whose every level is
// copied as stored.
func (d *dicomLossy) asCopied() func(int, image.Point) *dicomwriter.LossyHistory {
	return func(_ int, size image.Point) *dicomwriter.LossyHistory { return d.copied(size) }
}

// reencoded is Options.LossyHistory for a pyramid whose every level is
// re-encoded, except level 0 when storedL0: copied as stored from the
// source level 0, of size l0Size.
func (d *dicomLossy) reencoded(storedL0 bool, l0Size image.Point) func(int, image.Point) *dicomwriter.LossyHistory {
	return func(i int, _ image.Point) *dicomwriter.LossyHistory {
		if i == 0 && storedL0 {
			return d.copied(l0Size)
		}
		return d.l0
	}
}
