package source

import (
	"context"

	"github.com/wsilabs/wsireader/tileorder"
)

// storedOrderLevel is implemented by levels whose reader can measure the
// order their tiles are stored in (the wsireader-backed levels).
type storedOrderLevel interface {
	storedOrder(ctx context.Context) tileorder.OrderStrategy
}

// StoredOrder is the tile order lvl's bytes are stored in, as measured from
// the tile offsets by wsireader's Level.TileOrder (wsitools#86), or nil when
// no known order fits or the reader can't tell (built tiles such as NDPI,
// synthesized levels).
func StoredOrder(ctx context.Context, lvl Level) tileorder.OrderStrategy {
	if l, ok := lvl.(storedOrderLevel); ok {
		return l.storedOrder(ctx)
	}
	return nil
}

func (l *opentileLevel) storedOrder(ctx context.Context) tileorder.OrderStrategy {
	o, err := l.lvl.TileOrder(ctx)
	if err != nil || o.Stored == 0 {
		return nil
	}
	return o.Strategy
}
