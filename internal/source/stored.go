package source

import "github.com/wsilabs/wsireader"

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

type storedTagsLevel interface {
	storedTags() (wsireader.TIFFTags, bool)
}

func (l *opentileLevel) storedTags() (wsireader.TIFFTags, bool) { return l.lvl.TIFFTags() }

// StoredTag is lvl's TIFF tag as its TIFF-family file stores it; ok is
// false when the level has no such tag, or isn't a TIFF-family file's (a
// level of another source, or one built in memory).
func StoredTag(lvl Level, tag uint16) (wsireader.TIFFTag, bool) {
	l, ok := lvl.(storedTagsLevel)
	if !ok {
		return wsireader.TIFFTag{}, false
	}
	tags, ok := l.storedTags()
	if !ok {
		return wsireader.TIFFTag{}, false
	}
	return tags.Tag(tag)
}

// StoredShort is lvl's one-value integer TIFF tag that fits a SHORT, as
// StoredTag reads it.
func StoredShort(lvl Level, tag uint16) (uint16, bool) {
	t, ok := StoredTag(lvl, tag)
	if !ok {
		return 0, false
	}
	v, ok := t.Uints()
	if !ok || len(v) != 1 || v[0] > 0xFFFF {
		return 0, false
	}
	return uint16(v[0]), true
}

// StoredPhotometric is lvl's Photometric tag (262) as its TIFF-family file
// stores it; ok is false for a level of any other source, or one built in
// memory.
func StoredPhotometric(lvl Level) (uint16, bool) { return StoredShort(lvl, 262) }
