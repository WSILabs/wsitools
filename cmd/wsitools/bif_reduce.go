package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/wsilabs/wsitools/internal/osutil"
)

// BIF as a reduce/crop target (wsitools#11, #12): convert --to bif
// --factor/--target-mag/--rect, and format-preserving downsample/crop of a BIF.
//
// The reduced or cropped pyramid is first written as a temporary JPEG TIFF by
// the existing TIFF emitters, which composite a stitched (Ventana) source, scale
// MPP and magnification, and carry the ICC profile and associated images. That
// file's JPEG tiles are then copied verbatim into the BIF, so the pixels are
// encoded once, exactly as for any other target. A lossless crop stays lossless:
// both steps copy the source's L0 tiles unchanged.

// checkBIFCodec rejects a --codec BIF can't hold: BIF is a JPEG container.
func checkBIFCodec(codecName string) error {
	if codecName != "" && codecName != "jpeg" {
		return withCode(codeUnsupportedCodec, "", fmt.Errorf("convert --to bif: --codec %q not supported; BIF is a JPEG container (only --codec jpeg)", codecName))
	}
	return nil
}

// factorKnobs resolves the tile encoder knobs for a reduce: the codec's
// defaults, with the default quality raised to the source's own estimated
// quality (the default is a floor), or the parsed --quality when given.
func factorKnobs(input, codecName, qualityStr string) (map[string]string, error) {
	if qualityStr != "" {
		return parseQualityKnobs(qualityStr)
	}
	knobs := codecDefaultKnobs(codecName)
	if q := sourceQualityEstimateFor(input); q > qFromKnobs(knobs) {
		knobs["q"] = strconv.Itoa(q)
	}
	return knobs, nil
}

// viaTempTIFF runs emit to write a temporary TIFF next to output, then copies
// it into a BIF at output. emit's own "wrote <temp>" report is suppressed.
// It returns the number of BIF pyramid levels.
func viaTempTIFF(input, output string, force, noAssociated bool, workers int, emit func(tmp string) error) (int, error) {
	if !force {
		if _, err := os.Stat(output); err == nil {
			return 0, outputExists(output)
		}
	}
	f, err := os.CreateTemp(filepath.Dir(output), osutil.TempPrefix+filepath.Base(output)+"-*.tiff")
	if err != nil {
		return 0, fmt.Errorf("create temporary TIFF: %w", err)
	}
	tmp := f.Name()
	f.Close()
	defer os.Remove(tmp)

	quiet := flagQuiet
	flagQuiet = true // the temp file is an implementation detail
	err = emit(tmp)
	flagQuiet = quiet
	if err != nil {
		return 0, err
	}
	// The pyramid comes from the temp TIFF; the overview, label and tissue map
	// from the original input (a BIF's tissue map doesn't survive the TIFF).
	return writeBIF(bifJob{input: tmp, output: output, force: true, workers: workers, assocInput: input, noAssociated: noAssociated})
}

// reduceToBIF writes input reduced by factor (or to targetMag) as a BIF.
func reduceToBIF(ctx context.Context, input, output string, factor, targetMag, quality, workers int, tileOrderName string, force, noAssociated bool, qualityStr string) (int, error) {
	return viaTempTIFF(input, output, force, noAssociated, workers, func(tmp string) error {
		return dispatchDownsampleByTarget(ctx, "tiff", input, tmp, factor, targetMag, quality, workers,
			tileOrderName, "auto", true, noAssociated, "jpeg", qualityStr)
	})
}
