package main

import (
	"context"
	"fmt"

	"github.com/wsilabs/wsireader"
	otresample "github.com/wsilabs/wsireader/resample"

	"github.com/wsilabs/wsitools/internal/codec"
	"github.com/wsilabs/wsitools/internal/source"
)

// cropEstimateSamples is how many tiles of each re-encoded level a crop's
// dry run encodes to estimate the output's size (wsitools#133).
const cropEstimateSamples = 64

// cropEstimate is a crop's estimated size: the pyramid's tiles, estimated,
// and its size uncompressed.
type cropEstimate struct {
	bytes, uncompressed int64
	sampled             int // tiles encoded to estimate the re-encoded levels
}

// samplePosition is the j-th of k sample tiles of a cols × rows grid,
// spread over the whole grid (a 2D low-discrepancy sequence: rows evenly,
// columns by the golden ratio), so samples neither bunch nor line up in a
// few columns, which matters on a slide of tissue and background. With k
// equal to the tile count, every tile.
func samplePosition(j, k, cols, rows int) (int, int) {
	if k == cols*rows {
		return j % cols, j / cols
	}
	const phi = 0.6180339887498949
	f := float64(j) * phi
	c := int((f - float64(int(f))) * float64(cols))
	r := int((float64(j) + 0.5) / float64(k) * float64(rows))
	return min(c, cols-1), min(r, rows-1)
}

// estimateCrop estimates the tiles a crop of region writes into levels
// (level 0 first, tile × tile tiles, encoded by fac at knobs): for a
// lossless crop, level 0's stored tiles' bytes (tilesX × tilesY from
// (stx0, sty0)); for every re-encoded level, up to cropEstimateSamples of its
// tiles, read from the source at the level's scale and encoded, their mean
// times the level's tile count. The associated images aren't counted.
func estimateCrop(ctx context.Context, slide *wsireader.Slide, srcL0 *wsireader.Level, region wsireader.Region,
	lossless bool, stx0, sty0, tilesX, tilesY int, levels []planSize, tile int,
	fac codec.EncoderFactory, knobs map[string]string) (cropEstimate, error) {
	var est cropEstimate
	for _, l := range levels {
		est.uncompressed += int64(l.W) * int64(l.H) * 3
	}
	enc, err := fac.NewEncoder(codec.LevelGeometry{TileWidth: tile, TileHeight: tile, PixelFormat: codec.PixelFormatRGB8},
		codec.Quality{Knobs: withSourceSubsampling(knobs, fac.Name(), slide)})
	if err != nil {
		return est, fmt.Errorf("estimate: %w", err)
	}
	defer enc.Close()
	te := &codecTileEncoder{enc: enc, tileW: tile, tileH: tile}
	plane := source.WritePlane(slide)
	for i, l := range levels {
		if err := ctx.Err(); err != nil {
			return est, err
		}
		if i == 0 && lossless {
			for y := range tilesY {
				for x := range tilesX {
					if loc, err := srcL0.TileLocation(stx0+x, sty0+y); err == nil {
						est.bytes += loc.Length
					}
				}
			}
			continue
		}
		b, n, err := sampleLevelBytes(ctx, plane, region, l, tile, te, i)
		if err != nil {
			return est, err
		}
		est.bytes += b
		est.sampled += n
	}
	return est, nil
}

// sampleLevelBytes estimates the bytes of level l (level i of the output,
// tile × tile tiles) built from region of plane: up to cropEstimateSamples
// of its tiles, read from the source at the level's scale and encoded by te,
// their mean times the level's tile count. sampled is how many it encoded.
func sampleLevelBytes(ctx context.Context, plane *wsireader.Plane, region wsireader.Region, l planSize, tile int, te *codecTileEncoder, i int) (bytes int64, sampled int, err error) {
	cols, rows := (l.W+tile-1)/tile, (l.H+tile-1)/tile
	n := cols * rows
	k := min(n, cropEstimateSamples)
	fx := float64(region.Size.W) / float64(l.W)
	fy := float64(region.Size.H) / float64(l.H)
	var sum int64
	for j := range k {
		if err := ctx.Err(); err != nil {
			return 0, 0, err
		}
		c, r := samplePosition(j, k, cols, rows)
		tw, th := min(tile, l.W-c*tile), min(tile, l.H-r*tile)
		x0, y0 := int(float64(c*tile)*fx), int(float64(r*tile)*fy)
		x1, y1 := min(region.Size.W, int(float64(c*tile+tw)*fx+0.5)), min(region.Size.H, int(float64(r*tile+th)*fy+0.5))
		if x1 <= x0 || y1 <= y0 {
			continue
		}
		rect := wsireader.Region{
			Origin: wsireader.Point{X: region.Origin.X + x0, Y: region.Origin.Y + y0},
			Size:   wsireader.Size{W: x1 - x0, H: y1 - y0},
		}
		rgb, err := readScaledRGB(plane, nil, otresample.Box, rect, tw, th, th)
		if err != nil {
			return 0, 0, fmt.Errorf("estimate: read level %d's tile (%d,%d): %w", i, c, r, err)
		}
		b, err := te.EncodeTile(rgb, tw, th)
		if err != nil {
			return 0, 0, fmt.Errorf("estimate: encode level %d's tile (%d,%d): %w", i, c, r, err)
		}
		sum += int64(len(b))
		sampled++
	}
	if sampled > 0 {
		bytes = sum * int64(n) / int64(sampled)
	}
	return bytes, sampled, nil
}
