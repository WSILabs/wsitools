package main

import (
	"fmt"

	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/source"
)

// oneMPP is source.OneMPP's value, 0 for non-square pixels (refused up
// front for the targets that need one value: checkSquarePixels).
func oneMPP(x, y float64) float64 {
	v, _ := source.OneMPP(x, y)
	return v
}

// singleMPPTargets keep one pixel size for both axes.
var singleMPPTargets = map[string]bool{"svs": true, "bif": true, "ife": true}

// checkSquarePixels refuses writing input into a target with one pixel size
// when input's pixels aren't square (wsitools#203): one value would misstate
// an axis.
func checkSquarePixels(input, target string) error {
	if !singleMPPTargets[target] {
		return nil
	}
	s, err := wsireader.OpenFile(input)
	if err != nil {
		return nil // the command reports it
	}
	defer s.Close()
	mpp := s.Metadata().MPP
	if _, err := source.OneMPP(mpp.X, mpp.Y); err != nil {
		return unsupportedOp(fmt.Errorf("%s keeps one pixel size for both axes, and %s: %w", target, input, err))
	}
	return nil
}
