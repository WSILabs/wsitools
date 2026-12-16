package main

import (
	"context"
	"fmt"
	"sort"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/tileorder"

	"github.com/wsilabs/wsitools/internal/source"
	"github.com/wsilabs/wsitools/internal/tiff/cogwsiwriter"
)

// probeBlockOrder checks a COG-WSI file's declared tile order against the
// stored one (wsitools#86). Since spec v0.2 the ghost area's BLOCK_ORDER
// names the order each level's tiles are stored in. wsitools v0.10.0 through
// v0.32.0 wrote Hilbert and Morton files that still said ROW_MAJOR. They read
// fine, since readers find tiles through TileOffsets, but GDAL's COG
// validator rejects a ROW_MAJOR claim the offsets contradict.
//
// It returns one warning per level whose tiles don't follow the declared
// order, plus one for a BLOCK_ORDER value wsitools doesn't know. Files whose
// ghost area or tile locations can't be read are left to the other checks.
func probeBlockOrder(ctx context.Context, path string) []validateFinding {
	g, err := cogwsiwriter.ReadGhostFile(path)
	if err != nil || g.BlockOrder == "" {
		return nil
	}
	declared, err := cogwsiwriter.OrderForBlockOrder(g.BlockOrder)
	if err != nil {
		return []validateFinding{{
			Severity: wsireader.Warning.String(),
			Code:     "block-order-unknown",
			Message:  fmt.Sprintf("ghost area BLOCK_ORDER=%s is not an order wsitools knows; its tile order was not checked", g.BlockOrder),
			Count:    1,
		}}
	}
	src, slide, err := source.OpenAnyWithSlide(path)
	if err != nil {
		return nil
	}
	defer src.Close()
	var out []validateFinding
	pl := slide.Default()
	for i := range pl.Levels {
		lv := &pl.Levels[i]
		tiles, err := lv.TilesInFileOrder(ctx)
		if err != nil {
			continue
		}
		if storedInOrder(declared, uint32(lv.Grid.W), uint32(lv.Grid.H), tiles) {
			continue
		}
		actual := "no known order"
		if to, err := lv.TileOrder(ctx); err == nil && to.Strategy != nil {
			actual = to.Strategy.Name() + " order"
		}
		out = append(out, validateFinding{
			Severity: wsireader.Warning.String(),
			Code:     "block-order-mismatch",
			Message: fmt.Sprintf("ghost area declares BLOCK_ORDER=%s, but this level's tiles are stored in %s "+
				"(GDAL's COG validator rejects this; rewrite the file with wsitools v0.33.0 or later to fix the header)",
				g.BlockOrder, actual),
			Pyramid: locusPtr(0),
			Level:   locusPtr(i),
			Count:   1,
		})
	}
	return out
}

// storedInOrder reports whether tiles, listed in file order, follow s. Tiles
// that share one stored byte range may come in either order, as in
// wsireader's Level.TileOrder.
func storedInOrder(s tileorder.OrderStrategy, w, h uint32, tiles []wsireader.StoredTile) bool {
	seq := make([]tileorder.Tile, len(tiles))
	for i, t := range tiles {
		seq[i] = tileorder.Tile{X: uint32(t.Tile.X), Y: uint32(t.Tile.Y)}
	}
	for i := 0; i < len(tiles); {
		j := i + 1
		for j < len(tiles) && tiles[j].Location == tiles[i].Location {
			j++
		}
		if j-i > 1 {
			run := seq[i:j]
			sort.Slice(run, func(a, b int) bool {
				return s.Index(run[a].X, run[a].Y, w, h) < s.Index(run[b].X, run[b].Y, w, h)
			})
		}
		i = j
	}
	return tileorder.InOrder(s, w, h, seq)
}
