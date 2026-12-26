package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"strings"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/tileorder"

	"github.com/wsilabs/wsitools/internal/blanktile"
	"github.com/wsilabs/wsitools/internal/dicomedit"
	"github.com/wsilabs/wsitools/internal/dicomwriter"
	"github.com/wsilabs/wsitools/internal/source"
	"github.com/wsilabs/wsitools/internal/sparsify"
	"github.com/wsilabs/wsitools/internal/tiff/cogwsiwriter"
)

// tileDrops names the tiles a tile copy stores as its level's shared blank
// tile instead of copying (sparsify). A nil *tileDrops drops nothing.
type tileDrops struct {
	grids  []*sparsify.Grid // per level, level 0 first
	blanks [][]byte         // per level; nil where the level drops nothing
	bg     [3]uint8         // the blank tiles' color
}

// blankFor is level i's blank tile, or nil when it drops nothing.
func (d *tileDrops) blankFor(i int) []byte {
	if d == nil || i >= len(d.blanks) {
		return nil
	}
	return d.blanks[i]
}

// dropped reports whether level i's tile (x, y) is dropped.
func (d *tileDrops) dropped(i, x, y int) bool {
	return d != nil && i < len(d.grids) && d.grids[i].At(x, y)
}

// errNoBlankTile reports a level whose tiles sparsify can't make a matching
// blank tile for.
var errNoBlankTile = errors.New("sparsify can't make a blank tile matching")

// likeCodecs are the codecs whose blank tile blanktile.Like encodes and
// checks against one of the level's own tiles.
var likeCodecs = map[source.Compression]bool{
	source.CompressionJPEG2000: true, source.CompressionHTJ2K: true,
	source.CompressionWebP: true, source.CompressionAVIF: true, source.CompressionJPEGXL: true,
}

// checkBlankable refuses a plane with a level sparsify can't make a blank
// tile for: the dry run's check and the real run's. A level of a codec
// blanktile.Like encodes has its blank built and checked here, as the write
// will build it.
func checkBlankable(p *wsireader.Plane) error {
	for i := range p.Levels {
		l := &p.Levels[i]
		switch c := source.CompressionOf(l.Compression); {
		case c == source.CompressionJPEG, c == source.CompressionNone, c == source.CompressionLZW, c == source.CompressionDeflate:
		case likeCodecs[c]:
			sample, err := firstStoredTile(l.Grid.W, l.Grid.H, func(x, y int) ([]byte, error) { return l.Tile(x, y) })
			if err == nil {
				_, err = blanktile.Like(c.String(), l.TileSize.W, l.TileSize.H, sample, blanktile.RGB{255, 255, 255})
			}
			if err != nil {
				return unsupportedOp(fmt.Errorf("%w %s tiles (level %d): %v", errNoBlankTile, c, i, err))
			}
		default:
			return unsupportedOp(fmt.Errorf("%w %s tiles (level %d)", errNoBlankTile, c, i))
		}
	}
	return nil
}

// firstStoredTile is the first tile of a w×h grid that tile reads, skipping
// tiles a sparse source doesn't store.
func firstStoredTile(w, h int, tile func(x, y int) ([]byte, error)) ([]byte, error) {
	for y := range h {
		for x := range w {
			if b, err := tile(x, y); err == nil {
				return b, nil
			}
		}
	}
	return nil, errors.New("no tile to frame the blank tile on")
}

// newTileDrops builds the drops of plan for src, the slide plan was made
// for: each level's dropped tiles and, with blanks, a blank tile of color bg
// framed like the level's own tiles (internal/blanktile).
func newTileDrops(src source.Source, plan *sparsify.Plan, srcRawJP2K uint16, blanks bool) (*tileDrops, error) {
	levels := src.Levels()
	if len(levels) != len(plan.Levels) {
		return nil, fmt.Errorf("sparsify: the plan has %d levels, the slide %d", len(plan.Levels), len(levels))
	}
	d := &tileDrops{blanks: make([][]byte, len(levels)), bg: plan.Background}
	for i, lvl := range levels {
		g := plan.Levels[i].Dropped
		if lvl.Grid().X != g.W || lvl.Grid().Y != g.H {
			return nil, fmt.Errorf("sparsify: level %d is %dx%d tiles, the plan %dx%d", i, lvl.Grid().X, lvl.Grid().Y, g.W, g.H)
		}
		d.grids = append(d.grids, g)
		if !blanks || g.Count() == 0 {
			continue
		}
		b, err := blankTileFor(lvl, srcRawJP2K, plan.Background)
		if err != nil {
			return nil, fmt.Errorf("level %d: %w", i, err)
		}
		d.blanks[i] = b
	}
	return d, nil
}

// blankTileFor is a tile of color bg framed like lvl's tiles as a tile copy
// writes them: a JPEG level's from one of its own tiles, as TileInto returns
// it; an uncompressed, LZW or Deflate level's encoded with its compression and
// predictor; a JPEG 2000, HTJ2K, WebP, AVIF or JPEG XL level's encoded to
// decode as one of its own tiles does (blanktile.Like).
func blankTileFor(lvl source.Level, srcRawJP2K uint16, bg [3]uint8) ([]byte, error) {
	c := lvl.Compression()
	ts := lvl.TileSize()
	switch {
	case c == source.CompressionNone, c == source.CompressionLZW, c == source.CompressionDeflate:
		return blanktile.Raw(tileCopyLevelCompression(c, srcRawJP2K), int(source.LevelPredictor(lvl)), ts.X, ts.Y, blanktile.RGB(bg))
	case c != source.CompressionJPEG && !likeCodecs[c]:
		return nil, fmt.Errorf("%w %s tiles", errNoBlankTile, c)
	}
	buf := make([]byte, lvl.TileMaxSize())
	g := lvl.Grid()
	sample, err := firstStoredTile(g.X, g.Y, func(x, y int) ([]byte, error) {
		n, err := lvl.TileInto(x, y, buf)
		return buf[:n], err
	})
	if err != nil {
		return nil, err
	}
	if c == source.CompressionJPEG {
		return blanktile.JPEG(sample, nil, jpegDecodesRGB(sample), blanktile.RGB(bg))
	}
	b, err := blanktile.Like(c.String(), ts.X, ts.Y, sample, blanktile.RGB(bg))
	if err != nil {
		return nil, fmt.Errorf("%w %s tiles: %v", errNoBlankTile, c, err)
	}
	return b, nil
}

// jpegDecodesRGB reports whether a decoder reads the components of the JPEG
// tile as R, G, B rather than Y, Cb, Cr, by libjpeg's rule: a JFIF marker
// means YCbCr; else an Adobe APP14 marker's transform (0 is RGB); else
// component IDs 'R', 'G', 'B' mean RGB, and anything else YCbCr. The blank
// tile must decode as the copied tiles beside it do. (jpegTilePhotometric,
// which picks a TIFF tag, takes a stream with none of these as RGB, as
// Aperio's are: wsireader then adds the APP14 marker when it splices the
// level's JPEGTables, and TileInto returns it.)
func jpegDecodesRGB(tile []byte) bool {
	jfif, adobe := false, -1
	var ids []byte
	for i := 0; i+3 < len(tile); {
		if tile[i] != 0xFF {
			i++
			continue
		}
		m := tile[i+1]
		switch {
		case m == 0xFF:
			i++
			continue
		case m == 0xD8 || m == 0x01 || (m >= 0xD0 && m <= 0xD7):
			i += 2
			continue
		case m == 0xDA || m == 0xD9:
			i = len(tile)
			continue
		}
		n := int(tile[i+2])<<8 | int(tile[i+3])
		if n < 2 || i+2+n > len(tile) {
			break
		}
		seg := tile[i+4 : i+2+n]
		switch {
		case m == 0xE0 && len(seg) >= 5 && string(seg[:5]) == "JFIF\x00":
			jfif = true
		case m == 0xEE && len(seg) >= 12 && string(seg[:5]) == "Adobe":
			adobe = int(seg[11])
		case m >= 0xC0 && m <= 0xCF && m != 0xC4 && m != 0xC8 && m != 0xCC && len(seg) >= 6:
			for c := range int(seg[5]) {
				if 6+3*c < len(seg) {
					ids = append(ids, seg[6+3*c])
				}
			}
		}
		i += 2 + n
	}
	switch {
	case jfif:
		return false
	case adobe >= 0:
		return adobe == 0
	}
	return string(ids) == "RGB"
}

// sparsifyProvenance is what a sparsified output records about how it was
// made. Every format carries this one string (sparsifiedBy finds it).
func sparsifyProvenance(p *sparsify.Plan) string {
	var b strings.Builder
	fmt.Fprintf(&b, "wsitools/%s sparsify", Version)
	if p.Detected {
		fmt.Fprintf(&b, " mask=detector threshold=%.1f", p.Threshold)
		if p.Fallback {
			fmt.Fprintf(&b, " fallback=%.1f", p.FallbackThreshold)
		}
	} else {
		b.WriteString(" mask=supplied")
	}
	fmt.Fprintf(&b, " margin=%d check=%s min-object=%gum2 background=%d,%d,%d",
		p.Margin, p.Check, p.MinObject, p.Background[0], p.Background[1], p.Background[2])
	if w := p.Window; w != nil {
		fmt.Fprintf(&b, " rect=%d,%d,%d,%d", w.Rect.Origin.X, w.Rect.Origin.Y, w.Rect.Size.W, w.Rect.Size.H)
	}
	return b.String()
}

// ifeSparsifyAttribute is the IFE free-text attribute holding the
// provenance; wsireader shows it as the property "iris.wsitools-sparsify".
const ifeSparsifyAttribute = "wsitools-sparsify"

// sparsifiedOf is the sparsify provenance src, opened from path, records, or
// "": in a DICOM series' Derivation Description, an IFE attribute, or the
// TIFF family's level-0 description.
func sparsifiedOf(src source.Source, path string) string {
	switch wsireader.Format(src.Format()) {
	case wsireader.FormatDICOM:
		return sparsifiedBy(dicomedit.DerivationDescription(path))
	case wsireader.FormatIFE:
		return sparsifiedBy(src.Metadata().Properties["iris."+ifeSparsifyAttribute])
	}
	return sparsifiedBy(src.SourceImageDescription())
}

// sparsifiedRE finds sparsifyProvenance's string in a description.
var sparsifiedRE = regexp.MustCompile(`wsitools/[^\s<>"]+ sparsify [^|<\r\n]*`)

// sparsifiedBy is the sparsify provenance recorded in a level-0 description,
// or "" if it has none.
func sparsifiedBy(desc string) string {
	return strings.TrimSpace(sparsifiedRE.FindString(desc))
}

// withAperioProvenance adds the provenance to an Aperio ImageDescription as
// the property "WSITools Sparsify".
func withAperioProvenance(desc, prov string) string {
	return desc + "|WSITools Sparsify = " + prov
}

// withOMEProvenance adds the provenance to an OME-XML document as a
// CommentAnnotation in its StructuredAnnotations.
func withOMEProvenance(xml, prov string) string {
	ann := `<CommentAnnotation ID="Annotation:wsitools-sparsify" Namespace="wsitools/sparsify"><Value>` + xmlEscape(prov) + `</Value></CommentAnnotation>`
	if i := strings.LastIndex(xml, "</StructuredAnnotations>"); i >= 0 {
		return xml[:i] + ann + xml[i:]
	}
	if i := strings.LastIndex(xml, "</OME>"); i >= 0 {
		return xml[:i] + "<StructuredAnnotations>" + ann + "</StructuredAnnotations>" + xml[i:]
	}
	return xml
}

// droppedSource is a source whose dropped tiles read as empty
// (wsireader.ErrSparseTile), as a sparse source's do: the DICOM and IFE
// writers then leave them out.
type droppedSource struct {
	source.Source
	drops *tileDrops
}

func (s droppedSource) Levels() []source.Level {
	ls := s.Source.Levels()
	out := make([]source.Level, len(ls))
	for i, l := range ls {
		out[i] = droppedLevel{Level: l, i: i, drops: s.drops}
	}
	return out
}

type droppedLevel struct {
	source.Level
	i     int
	drops *tileDrops
}

func (l droppedLevel) TileInto(x, y int, dst []byte) (int, error) {
	if l.drops.dropped(l.i, x, y) {
		return 0, &wsireader.TileError{Level: l.i, X: x, Y: y, Err: wsireader.ErrSparseTile}
	}
	return l.Level.TileInto(x, y, dst)
}

func (l droppedLevel) DecodedTile(x, y int) (*decoder.Image, error) {
	if l.drops.dropped(l.i, x, y) {
		return nil, &wsireader.TileError{Level: l.i, X: x, Y: y, Err: wsireader.ErrSparseTile}
	}
	return l.Level.DecodedTile(x, y)
}

// writeSparsified writes r's output: a tile copy of the input with the
// plan's dropped tiles stored as each level's shared blank tile (the TIFF
// family) or left out (DICOM, IFE).
func writeSparsified(ctx context.Context, r *sparsifyRun) error {
	opened, err := source.Open(r.args.Input)
	if err != nil {
		return source.OpenFailed(r.args.Input, err)
	}
	defer opened.Close()
	rawJP2K := rawJP2KTileCopyTag(r.args.Input, opened)
	src := opened
	if r.cropped {
		svs := r.target == "svs" && !r.args.NoAssociated
		workers := r.args.Workers
		if workers <= 0 {
			workers = runtime.NumCPU()
		}
		if src, err = cropSource(ctx, opened, r.slide, &r.plane.Levels[0], r.window, r.rebuild, svs, workers); err != nil {
			return err
		}
	}
	drops, err := newTileDrops(src, r.plan, rawJP2K, r.storage == "shared")
	if err != nil {
		return err
	}
	prov := sparsifyProvenance(r.plan)
	switch r.target {
	case "dicom":
		md := src.Metadata()
		return emitDICOM(droppedSource{src, drops}, dicomwriter.Options{
			Associated:            !r.args.NoAssociated,
			L0ImageType:           []string{"DERIVED", "PRIMARY", "VOLUME", "NONE"},
			Identity:              dicomIdentity(md, r.args.Input),
			EmptyTiles:            true,
			DerivationDescription: prov,
		}, r.args.Output, r.args.Force)
	case "ife":
		md := r.slide.Metadata()
		_, err := copyIFE(droppedSource{src, drops}, r.args.Output, ifeCopyOpts{
			order: tileorder.RowMajor, mpp: md.MPP.X, mag: md.Magnification,
			emptyTiles: true, noAssociated: r.args.NoAssociated,
			attrs: map[string]string{ifeSparsifyAttribute: prov},
		})
		return err
	}
	if r.target != "cog-wsi" {
		return tiffTileCopy(src, r.args.Input, tiffCopyParams{
			Output: r.args.Output, Target: r.target, BigTIFF: "auto", TileOrder: "row-major",
			NoAssociated: r.args.NoAssociated, Drops: drops, Provenance: prov,
		})
	}

	md := src.Metadata()
	w, err := cogwsiwriter.Create(r.args.Output, cogwsiwriter.Options{
		BigTIFF:         cogwsiwriter.BigTIFFAuto,
		ToolsVersion:    Version,
		DefaultOrder:    tileorder.RowMajor,
		EmptyTileNoData: cogwsiEmptyNoData,
		Metadata: cogwsiwriter.Metadata{
			MPPX: md.MPPX, MPPY: md.MPPY, Magnification: md.Magnification,
			ICCProfile: md.ICCProfile, Make: md.Make, Model: md.Model, Software: md.Software,
			AcquisitionDateTime: md.AcquisitionDateTime,
			SourceFormat:        src.Format(),
			SourceImageDesc:     fmt.Sprintf("source=%s; %s", src.Format(), prov),
		},
	})
	if err != nil {
		return fmt.Errorf("create output: %w", err)
	}
	if err := writeCOGWSI(w, src, rawJP2K, assocEditPlan{dropAll: r.args.NoAssociated}, drops); err != nil {
		w.Abort()
		return err
	}
	if err := closeCOGWSI(w); err != nil {
		return fmt.Errorf("close output: %w", err)
	}
	return nil
}
