package source

// StoredJPEG is how a JPEG level read from a TIFF-family file stores its
// tiles: abbreviated bodies that rely on the level's JPEGTables (tag 347),
// which wsireader splices into each body (TileInto) together with anything
// the format adds (an SVS level's Adobe APP14 marker).
type StoredJPEG struct {
	// Tables is the level's JPEGTables tag, as stored.
	Tables []byte
	// Prefix is what wsireader splices into each body before its SOS marker
	// (wsireader.Level.TilePrefix): the tables' segments, then anything the
	// format adds.
	Prefix []byte
	// BodyMaxSize bounds BodyInto's tiles.
	BodyMaxSize int
	// BodyInto reads a tile's stored bytes, as TileInto does but without the
	// splice.
	BodyInto func(x, y int, dst []byte) (int, error)
}

type storedJPEGLevel interface {
	storedJPEG() (StoredJPEG, bool)
}

func (l *opentileLevel) storedJPEG() (StoredJPEG, bool) {
	if l.Compression() != CompressionJPEG {
		return StoredJPEG{}, false
	}
	tags, ok := l.lvl.TIFFTags()
	if !ok {
		return StoredJPEG{}, false
	}
	t, ok := tags.Tag(347)
	if !ok || len(t.Raw) < 4 {
		return StoredJPEG{}, false
	}
	prefix := l.lvl.TilePrefix()
	if len(prefix) == 0 {
		return StoredJPEG{}, false
	}
	return StoredJPEG{
		Tables:      append([]byte(nil), t.Raw...),
		Prefix:      prefix,
		BodyMaxSize: l.lvl.TileBodyMaxSize(),
		BodyInto:    l.lvl.TileBodyInto,
	}, true
}

// StoredJPEGOf is how lvl stores its tiles, when it is a JPEG level of a
// TIFF-family file with a JPEGTables tag; ok is false for any other level
// (standalone JPEG tiles, DICOM frames, another codec, a level built in
// memory).
func StoredJPEGOf(lvl Level) (StoredJPEG, bool) {
	if l, ok := lvl.(storedJPEGLevel); ok {
		return l.storedJPEG()
	}
	return StoredJPEG{}, false
}

// WithTileReader returns lvl with its tiles read by read, each at most
// maxSize bytes, in place of TileInto and TileMaxSize. The optional methods
// a file's level has (tile locations, stored order, predictor, stitched
// grid, stored JPEG) still come through.
func WithTileReader(lvl Level, read func(x, y int, dst []byte) (int, error), maxSize int) Level {
	return keptLevel{Level: lvl, index: lvl.Index(), read: read, maxSize: maxSize}
}
