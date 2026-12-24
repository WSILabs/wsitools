// Package maskfile reads sparsify's --mask: a GeoJSON file of polygons that
// say which tiles of a slide to keep. The geometry (repair, union, holes,
// clipping) is the wsiannotations library's, so a mask keeps the same tiles
// here as in any other tool built on it.
package maskfile

import (
	"errors"

	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/sparsify"
)

// Options say how to read a mask.
type Options struct {
	// Class, when set, keeps only the features of that class.
	Class string
	// Slide is level 0's size, and Tile its tiles', in pixels.
	Slide, Tile wsireader.Size
}

// Mask is a mask file read onto a slide's level-0 tile grid.
type Mask struct {
	// Keep holds the level-0 tiles the mask's areas overlap.
	Keep *sparsify.Grid
	// Features is how many area features (polygons and multipolygons) were
	// used, Ignored how many points and lines were left out, and Outside
	// how many of the areas lie wholly outside the slide.
	Features, Ignored, Outside int
	// Pieces is how many separate pieces the merged mask has, and Small how
	// many of them are smaller than one level-0 tile.
	Pieces, Small int
	// Issues are what the reader fixed or skipped in the file.
	Issues []string
}

// Fragmented reports whether the merged mask looks like scattered detections
// rather than an outline: more than FragmentPieces pieces, most of them
// smaller than a tile. Tissue between the pieces could then be dropped.
func (m *Mask) Fragmented() bool { return m.Pieces > FragmentPieces && 2*m.Small > m.Pieces }

// FragmentPieces is how many pieces a mask has before Fragmented looks at
// their size.
const FragmentPieces = 50

var (
	// ErrNotBuilt is returned by a build without the wsiannotations library
	// (the nowsiannotations tag).
	ErrNotBuilt = errors.New("--mask isn't built into this wsitools (built with the nowsiannotations tag)")
	// ErrNoAreas is returned for a mask with no polygons to keep.
	ErrNoAreas = errors.New("the mask has no polygons, so it would drop every tile")
	// ErrOutside is returned for a mask whose polygons all lie outside the
	// slide.
	ErrOutside = errors.New("the mask's polygons all lie outside the slide, so it would drop every tile")
)
