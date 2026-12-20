package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/tileorder"

	"github.com/wsilabs/wsitools/internal/source"
	"github.com/wsilabs/wsitools/internal/tiff"
)

// Shared preamble of the downsampleTo* emitters (convert --factor/--target-mag
// and format-preserving downsample), wsitools#6. Each emitter keeps only its
// container-specific writer setup.

// checkReducePaths validates the common transform arguments: quality range,
// input exists, output absent unless force, and input != output. It returns
// workers clamped to at least 1.
func checkReducePaths(input, output string, force bool, quality, workers int) (int, error) {
	if quality < 1 || quality > 100 {
		return 0, fmt.Errorf("--quality must be in [1, 100], got %d", quality)
	}
	if workers < 1 {
		workers = 1
	}
	if _, err := os.Stat(input); err != nil {
		return 0, fmt.Errorf("input: %w", err)
	}
	if !force {
		if _, err := os.Stat(output); err == nil {
			return 0, outputExists(output, "output exists (use --force to overwrite): %s", output)
		}
	}
	absIn, _ := filepath.Abs(input)
	absOut, _ := filepath.Abs(output)
	if absIn == absOut {
		return 0, fmt.Errorf("input and output paths are the same")
	}
	return workers, nil
}

// resolveReduceFactor applies --target-mag (when > 0) against the source
// magnification srcMag and validates the resulting factor.
func resolveReduceFactor(factor, targetMag int, srcMag float64) (int, error) {
	if targetMag > 0 {
		if srcMag <= 0 {
			return 0, fmt.Errorf("--target-mag set but source magnification is unknown/zero")
		}
		ratio := srcMag / float64(targetMag)
		f := int(ratio + 0.0001)
		if !isValidFactor(f) || float64(f) != ratio {
			return 0, fmt.Errorf("source magnification %g / target %d = %g is not a valid power-of-2 in {2,4,8,16}", srcMag, targetMag, ratio)
		}
		factor = f
	}
	if !isValidFactor(factor) {
		return 0, fmt.Errorf("--factor must be one of {2,4,8,16}, got %d", factor)
	}
	return factor, nil
}

// reducedL0Size is the output L0 size for factor, rejecting a degenerate result.
func reducedL0Size(l0 wsireader.Size, factor int) (int, int, error) {
	outW, outH := l0.W/factor, l0.H/factor
	if outW <= 0 || outH <= 0 {
		return 0, 0, fmt.Errorf("output L0 dimensions degenerate: %dx%d (factor %d too large)", outW, outH, factor)
	}
	return outW, outH, nil
}

// reduceSource is an opened source plus the resolved factor, output size,
// source scale and tile order of a downsampleTo* run.
type reduceSource struct {
	src     *wsireader.Slide
	srcL0   *wsireader.Level
	desc    *AperioDescription // parsed source Aperio ImageDescription
	descErr error              // non-nil when the source has none
	// Source scale: from the Aperio description when it is used, else from
	// the reader's metadata.
	srcMPPX, srcMPPY, srcMag float64
	factor                   int
	outW, outH               int
	order                    tileorder.OrderStrategy
}

// openReduceSource opens input and resolves factor/--target-mag, the output
// size and the tile order. The source scale comes from its Aperio
// ImageDescription when one parses (and, with svsOnly, only when the source is
// an SVS); otherwise from the reader's metadata. The caller must Close r.src.
func openReduceSource(input string, factor, targetMag int, tileOrderName string, svsOnly bool) (*reduceSource, error) {
	src, err := wsireader.OpenFile(input)
	if err != nil {
		return nil, fmt.Errorf("open source: %w", err)
	}
	if err := source.CheckBrightfield(src); err != nil {
		_ = src.Close()
		return nil, fmt.Errorf("open source: %w", err)
	}
	r := &reduceSource{src: src, srcL0: &source.WritePlane(src).Levels[0]}
	rawDesc, _ := source.ReadSourceImageDescription(input)
	r.desc, r.descErr = ParseImageDescription(rawDesc)
	if r.descErr == nil && (!svsOnly || src.Format() == wsireader.FormatSVS) {
		r.srcMPPX, r.srcMPPY, r.srcMag = r.desc.MPP, r.desc.MPP, r.desc.AppMag
	} else {
		md := src.Metadata()
		r.srcMPPX, r.srcMPPY, r.srcMag = md.MPP.X, md.MPP.Y, md.Magnification
	}
	fail := func(err error) (*reduceSource, error) {
		src.Close()
		return nil, err
	}
	if r.factor, err = resolveReduceFactor(factor, targetMag, r.srcMag); err != nil {
		return fail(err)
	}
	if r.outW, r.outH, err = reducedL0Size(wsireader.Size{W: r.srcL0.Size.W, H: r.srcL0.Size.H}, r.factor); err != nil {
		return fail(err)
	}
	if r.order, err = tileorder.ByName(tileOrderName); err != nil {
		return fail(fmt.Errorf("--tile-order: %w", err))
	}
	return r, nil
}

// aperioScaled reports whether the source scale came from its Aperio
// ImageDescription (an SVS source when opened with svsOnly).
func (r *reduceSource) aperioScaled(svsOnly bool) bool {
	return r.descErr == nil && (!svsOnly || r.src.Format() == wsireader.FormatSVS)
}

// scaled returns the output MPP and magnification: MPP grows by the factor,
// magnification shrinks by it.
func (r *reduceSource) scaled() (mppX, mppY, mag float64) {
	f := float64(r.factor)
	return r.srcMPPX * f, r.srcMPPY * f, r.srcMag / f
}

// streamBigTIFF resolves --bigtiff for the streamwriter targets: auto predicts
// from the source pyramid reduced by the factor.
func (r *reduceSource) streamBigTIFF(flag string) tiff.BigTIFFMode {
	switch flag {
	case "on":
		return tiff.BigTIFFOn
	case "off":
		return tiff.BigTIFFOff
	}
	if predictBigTIFFNeeded(r.srcL0, source.WritePlane(r.src).Levels, r.factor) {
		return tiff.BigTIFFOn
	}
	return tiff.BigTIFFOff
}
