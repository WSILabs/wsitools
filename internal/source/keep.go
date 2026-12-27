package source

import (
	"context"
	"fmt"
	"image"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/tileorder"
)

// KeepLevels returns a Source over src that shows only the levels keep
// names, by their indices in src.Levels(), renumbered from 0 in that order:
// writers number levels by Index (a TIFF's NewSubfileType and thumbnail
// placement, a DICOM instance's), so a kept level must not keep its old
// index. keep must be strictly ascending, start with 0 (level 0 is always
// kept), and name existing levels. Everything else (associated images,
// metadata, Close) is src's.
func KeepLevels(src Source, keep []int) (Source, error) {
	ls := src.Levels()
	if len(keep) == 0 || keep[0] != 0 {
		return nil, fmt.Errorf("the kept levels must include level 0")
	}
	out := make([]Level, 0, len(keep))
	for i, k := range keep {
		if i > 0 && k <= keep[i-1] {
			return nil, fmt.Errorf("the kept levels must be listed once each, in ascending order")
		}
		if k < 0 || k >= len(ls) {
			return nil, fmt.Errorf("level %d doesn't exist (the slide has levels 0 to %d)", k, len(ls)-1)
		}
		out = append(out, keptLevel{Level: ls[k], index: i})
	}
	return &keptSource{Source: src, levels: out}, nil
}

type keptSource struct {
	Source
	levels []Level
}

func (s *keptSource) Levels() []Level { return s.levels }

// keptLevel is a source level under a new index (KeepLevels), or read
// another way (WithTileReader). It forwards the optional methods the copy
// paths look for on a file's level (tile locations, so shared tiles stay
// shared; stored order; predictor; stitched grid; stored JPEG), which
// embedding the Level interface alone would hide.
type keptLevel struct {
	Level
	index int
	// read and maxSize, when read is set, replace TileInto and TileMaxSize
	// (WithTileReader).
	read    func(x, y int, dst []byte) (int, error)
	maxSize int
}

func (l keptLevel) Index() int { return l.index }

func (l keptLevel) TileInto(x, y int, dst []byte) (int, error) {
	if l.read != nil {
		return l.read(x, y, dst)
	}
	return l.Level.TileInto(x, y, dst)
}

func (l keptLevel) TileMaxSize() int {
	if l.read != nil {
		return l.maxSize
	}
	return l.Level.TileMaxSize()
}

func (l keptLevel) storedJPEG() (StoredJPEG, bool) { return StoredJPEGOf(l.Level) }
func (l keptLevel) storedTags() (wsireader.TIFFTags, bool) {
	if in, ok := l.Level.(storedTagsLevel); ok {
		return in.storedTags()
	}
	return nil, false
}

func (l keptLevel) tileLocation(x, y int) (wsireader.TileLocation, error) {
	if in, ok := l.Level.(tileLocationLevel); ok {
		return in.tileLocation(x, y)
	}
	return wsireader.TileLocation{}, wsireader.ErrTileNotStored
}

func (l keptLevel) storedOrder(ctx context.Context) tileorder.OrderStrategy {
	return StoredOrder(ctx, l.Level)
}

func (l keptLevel) Predictor() int { return int(LevelPredictor(l.Level)) }

func (l keptLevel) StitchedGrid() image.Point {
	if in, ok := l.Level.(interface{ StitchedGrid() image.Point }); ok {
		return in.StitchedGrid()
	}
	return l.Grid()
}
