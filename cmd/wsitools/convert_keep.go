package main

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/wsilabs/wsitools/internal/source"
)

// --keep-levels (WSILabs/wsitools#176, docs/superpowers/specs/
// 2026-12-25-depyramidize-design.md): convert copies only the pyramid levels
// it names, by the indices info prints, tiles as stored. The levels left out
// are gone from the output; pyramidize (to come) rebuilds levels.
var (
	cvKeepLevels string
	// cvKeep is --keep-levels parsed by checkKeepLevels, or nil.
	cvKeep []int
)

func init() {
	convertCmd.Flags().StringVar(&cvKeepLevels, "keep-levels", "",
		"copy only these pyramid levels, tiles as stored, e.g. 0 or 0,2 (the indices info prints; level 0 is always kept)")
}

// parseKeepLevels parses a --keep-levels list: level indices, ascending,
// each once, starting with 0.
func parseKeepLevels(s string) ([]int, error) {
	var keep []int
	for _, f := range strings.Split(s, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(f))
		if err != nil || n < 0 {
			return nil, fmt.Errorf("%q is not a level index", strings.TrimSpace(f))
		}
		if len(keep) > 0 && n <= keep[len(keep)-1] {
			return nil, errors.New("list each level once, in ascending order")
		}
		keep = append(keep, n)
	}
	if keep[0] != 0 {
		return nil, errors.New("level 0 is always kept; include it")
	}
	return keep, nil
}

// checkKeepLevels parses --keep-levels into cvKeep and refuses what it can't
// do in this version, before any work: a target without levels to drop
// (DZI, SZI), one not tested with fewer levels (BIF), IFE beyond level 0,
// and any re-encode or transform (--keep-levels copies tiles as stored).
func checkKeepLevels(cmd *cobra.Command) error {
	cvKeep = nil
	if cvKeepLevels == "" {
		return nil
	}
	keep, err := parseKeepLevels(cvKeepLevels)
	if err != nil {
		return withCode(codeUsage, "", fmt.Errorf("--keep-levels %s: %w", cvKeepLevels, err))
	}
	switch {
	case cvTo == "dzi" || cvTo == "szi":
		return unsupportedOp(fmt.Errorf("--keep-levels: a %s needs every level down to 1 × 1", strings.ToUpper(cvTo)))
	case cvTo == "bif":
		return unsupportedOp(errors.New("--keep-levels: a BIF with fewer levels is untested with real readers"))
	case cvTo == "ife" && len(keep) > 1:
		return unsupportedOp(errors.New("--keep-levels: IFE can keep only level 0 in this version (its layers are 2× apart)"))
	}
	for _, c := range []struct {
		set  bool
		flag string
	}{
		// --reversible archives the kept levels' tiles exactly.
		{cmd.Flags().Changed("codec") && !(cvReversible && cvCodec == "jpegxl"), "--codec"},
		{cvFactor != 1 || cvTargetMag != 0, "--factor/--target-mag"},
		{rectFlagsSet(cmd), "--rect"},
		{cvTileSize > 0, "--tile-size"},
		{cvLossless, "--lossless"},
		{cmd.Flags().Changed("level"), "--level"},
		{source.Selection().IsMulti(), "--z all/--pyramid all"},
	} {
		if c.set {
			return withCode(codeUsage, "", fmt.Errorf("--keep-levels copies the kept levels' tiles as stored; it can't be combined with %s", c.flag))
		}
	}
	cvKeep = keep
	return nil
}

// keepConvertLevels applies --keep-levels to src (the source a convert
// runner opened): a Source showing only the kept levels, renumbered from 0.
// Without --keep-levels it returns src. A stitched source, whose tiles
// can't be copied as stored, is refused.
func keepConvertLevels(src source.Source) (source.Source, error) {
	if cvKeep == nil {
		return src, nil
	}
	if sourceIsOverlapping(src) {
		return nil, unsupportedOp(errors.New("--keep-levels: this slide's levels are stitched from overlapping tiles (BIF, MRXS, a multi-region Leica SCN), so they can't be copied as stored"))
	}
	k, err := source.KeepLevels(src, cvKeep)
	if err != nil {
		return nil, withCode(codeUsage, "", fmt.Errorf("--keep-levels %s: %w", cvKeepLevels, err))
	}
	return k, nil
}

// errKeepNeedsCopy refuses --keep-levels when the runner would re-encode.
func errKeepNeedsCopy(format, target string) error {
	return unsupportedOp(fmt.Errorf("--keep-levels copies tiles as stored, which this %s slide's tiles can't be into --to %s", format, target))
}
