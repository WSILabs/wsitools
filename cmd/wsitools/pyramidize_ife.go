package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/wsilabs/wsireader"
)

// pyramidize into IFE (wsitools#225). The IFE writer builds its own layers,
// 2x apart down to one 256-pixel tile, from level 0 kept as stored (writeIFE's
// lossless mode), so pyramidize plans exactly those layers: --level-ratio 2,
// or a depyramidize record of 2x steps.

// ifeLayers is the IFE writer's layers below level 0 for a level 0 of
// size, at quality q (0: the codec's default) in codecName. An IFE layer's
// size is level 0's over its scale, rounded to the nearest pixel, as
// readers report it.
func ifeLayers(size wsireader.Size, codecName string, q int) []pyrLevel {
	chain := octaveLevelSpecsFor(size, 256)
	var out []pyrLevel
	for i := 1; i < len(chain); i++ {
		f := 1 << i
		w := int(math.Round(float64(size.W) / float64(f)))
		h := int(math.Round(float64(size.H) / float64(f)))
		l := pyrLevel{factor: f, w: w, h: h, tileW: 256, tileH: 256, codec: codecName}
		if q > 0 {
			l.q, l.quality = q, fmt.Sprintf("q%d", q)
		}
		out = append(out, l)
	}
	return out
}

// planIFELayers replaces r's planned levels with the IFE writer's layers,
// refusing a plan IFE can't hold: other than 2x steps, or level 0 not in a
// codec IFE stores.
func planIFELayers(r *pyrRun, a pyrArgs, l0 *wsireader.Level) error {
	switch r.l0.codec {
	case "jpeg", "avif":
	default:
		return unsupportedOp(fmt.Errorf("pyramidize: an IFE's level 0 is %s; IFE holds jpeg or avif", r.l0.codec))
	}
	if l0.TileSize.W != 256 || l0.TileSize.H != 256 {
		return unsupportedOp(fmt.Errorf("pyramidize: an IFE's level 0 has %dx%d tiles, not IFE's 256", l0.TileSize.W, l0.TileSize.H))
	}
	if len(a.Factors) > 0 || (a.Ratio != 0 && a.Ratio != 2) {
		return withCode(codeUsage, "", errors.New("pyramidize: IFE layers are 2x apart down to one tile; give --level-ratio 2 (or rebuild from depyramidize's record)"))
	}
	q := 0
	var enc *jpegEncoding // level 1's JPEG tables and colorspace, for every layer
	for i, l := range r.levels {
		if l.factor != 1<<(i+1) {
			return unsupportedOp(fmt.Errorf("pyramidize: level %d is 1/%d of level 0, but IFE layers are 2x apart", i+1, l.factor))
		}
		if l.codec != r.l0.codec {
			return unsupportedOp(fmt.Errorf("pyramidize: level %d is %s, but an IFE holds one codec (level 0's %s)", i+1, l.codec, r.l0.codec))
		}
		if i == 0 {
			q, enc = l.q, l.enc
		} else if l.q != q {
			r.warnings = append(r.warnings, fmt.Sprintf("IFE layers share one quality; all are written at level 1's (q%d)", q))
			break
		}
	}
	r.levels = ifeLayers(l0.Size, r.l0.codec, q)
	for i := range r.levels {
		r.levels[i].enc = enc
	}
	if len(r.levels) == 0 {
		return withCode(codeUsage, "", errors.New("no levels to build: level 0 is already within one tile"))
	}
	return nil
}

// writePyramidizedIFE writes r as an IFE: level 0 copied as stored and the
// layers rebuilt from it, with prov in the wsitools-pyramidize attribute
// and depyramidize's record removed.
func writePyramidizedIFE(ctx context.Context, r *pyrRun, prov string) error {
	// The IFE writer encodes every layer with one encoder: level 1's knobs
	// (its quality, and for JPEG the record's or level 0's tables), as k=v
	// --quality knobs.
	knobs := r.levelKnobs(r.levels[0])
	keys := make([]string, 0, len(knobs))
	for k := range knobs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var kv []string
	for _, k := range keys {
		kv = append(kv, k+"="+knobs[k])
	}
	quality := strings.Join(kv, ",")
	_, _, err := writeIFE(ctx, ifeJob{
		input: r.args.Input, output: r.args.Output, force: r.args.Force,
		codec: r.l0.codec, quality: quality,
		rect:     &[4]int{0, 0, r.l0.w, r.l0.h},
		lossless: true, workers: r.workers(),
		noAssociated: r.args.NoAssociated, sparse: r.sparse,
		attrs: ifeProvenanceAttrs(map[string]string{"wsitools-pyramidize": prov, "wsitools-depyramidize": ""}, r.sparsifyRecord),
	})
	return err
}
