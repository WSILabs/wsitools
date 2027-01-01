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
	"github.com/wsilabs/wsitools/internal/tiff/streamwriter"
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
	return provenanceOf(src, path, "sparsify")
}

// provenanceOf is the provenance the wsitools command cmd (sparsify,
// depyramidize) recorded in src, opened from path, or "": in a DICOM
// series' Derivation Description, the IFE attribute "wsitools-<cmd>", or the
// TIFF family's level-0 description.
func provenanceOf(src source.Source, path, cmd string) string {
	var desc string
	switch wsireader.Format(src.Format()) {
	case wsireader.FormatDICOM:
		desc = dicomedit.DerivationDescription(path)
	case wsireader.FormatIFE:
		desc = src.Metadata().Properties["iris.wsitools-"+cmd]
	default:
		desc = src.SourceImageDescription()
	}
	return provenanceIn(desc, cmd)
}

// provenanceIn is the provenance of cmd in a description, or "" if it has
// none.
func provenanceIn(desc, cmd string) string {
	re := regexp.MustCompile(`wsitools/[^\s<>"]+ ` + regexp.QuoteMeta(cmd) + ` [^|<\r\n]*`)
	return strings.TrimSpace(re.FindString(desc))
}

// sparsifiedBy is the sparsify provenance recorded in a level-0 description,
// or "" if it has none.
func sparsifiedBy(desc string) string { return provenanceIn(desc, "sparsify") }

// provenanceCommand is the wsitools command a provenance string names
// ("wsitools/<version> <command> ..."): sparsify or depyramidize.
func provenanceCommand(prov string) string {
	if f := strings.Fields(prov); len(f) > 1 {
		return f[1]
	}
	return "sparsify"
}

// withAperioProvenance adds the provenance to an Aperio ImageDescription as
// the property "WSITools Sparsify" or "WSITools Depyramidize", for the
// command it names.
func withAperioProvenance(desc, prov string) string {
	cmd := provenanceCommand(prov)
	return desc + "|WSITools " + strings.ToUpper(cmd[:1]) + cmd[1:] + " = " + prov
}

// withOMEProvenance adds the provenance to an OME-XML document as a
// CommentAnnotation in its StructuredAnnotations, with the ID
// "Annotation:wsitools-<command>" for the command it names.
func withOMEProvenance(xml, prov string) string {
	cmd := provenanceCommand(prov)
	ann := `<CommentAnnotation ID="Annotation:wsitools-` + cmd + `" Namespace="wsitools/` + cmd + `"><Value>` + xmlEscape(prov) + `</Value></CommentAnnotation>`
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
		cs, err := cropSource(ctx, opened, r.slide, r.plane, r.window, r.rebuild, svs, workers)
		if err != nil {
			return err
		}
		defer cs.Release()
		src = cs
	}
	drops, err := newTileDrops(src, r.plan, rawJP2K, r.storage == "shared")
	if err != nil {
		return err
	}
	return writeTileCopy(src, r.slide, tileCopyJob{
		input: r.args.Input, output: r.args.Output, target: r.target, force: r.args.Force,
		noAssociated: r.args.NoAssociated, rawJP2K: rawJP2K, drops: drops,
		provenance: sparsifyProvenance(r.plan), ifeAttribute: ifeSparsifyAttribute,
	})
}

// tileCopyJob is a tile copy that sparsify or depyramidize writes.
type tileCopyJob struct {
	input, output, target string
	force, noAssociated   bool
	rawJP2K               uint16
	// drops, when set, are the tiles to store as blank or leave out.
	drops *tileDrops
	// provenance is what the output records about how it was made, and
	// ifeAttribute the IFE attribute that holds it.
	provenance, ifeAttribute string
	// extraLevels and extraLevelsCOG, when set, write more pyramid levels
	// after the copied ones (pyramidize's rebuilt levels).
	extraLevels    func(*streamwriter.Writer) error
	extraLevelsCOG func(*cogwsiwriter.Writer) error
	// stripProvenance names a wsitools command whose provenance the copy
	// leaves out of the source's description (pyramidize: depyramidize's).
	stripProvenance string
	// keepProvenance is sparsify's record in the source, which the output
	// keeps beside provenance through depyramidize and pyramidize, for a
	// later pyramidize to read its background (wsitools#252): joined to it
	// where the format holds one provenance string (generic TIFF, COG-WSI,
	// DICOM), in its own attribute in IFE. SVS and OME-TIFF keep the
	// source's record as they copy its description.
	keepProvenance string
}

// writeTileCopy writes j's output from src (slide, open on j.input): a tile
// copy with j.drops' tiles stored as each level's shared blank tile (the
// TIFF family) or left out (COG-WSI, DICOM, IFE), and j.provenance in the
// output's native place.
func writeTileCopy(src source.Source, slide *wsireader.Slide, j tileCopyJob) error {
	prov, drops := j.provenance, j.drops
	// The DICOM and IFE writers leave out a tile that reads as empty.
	var dropped source.Source = src
	if drops != nil {
		dropped = droppedSource{src, drops}
	}
	switch j.target {
	case "dicom":
		md := src.Metadata()
		lossy, err := newDICOMLossy(src, j.input)
		if err != nil {
			return err
		}
		return emitDICOM(dropped, dicomwriter.Options{
			Associated:            !j.noAssociated,
			L0ImageType:           []string{"DERIVED", "PRIMARY", "VOLUME", "NONE"},
			Identity:              dicomIdentity(md, j.input),
			EmptyTiles:            true,
			DerivationDescription: joinProvenance(j.keepProvenance, prov),
			LossyHistory:          lossy.asCopied(),
			Slide:                 dicomSlide(src, j.input, wsireader.Region{}),
			Carried:               dicomCarried(src, j.input),
		}, j.output, j.force)
	case "ife":
		md := slide.Metadata()
		_, err := copyIFE(dropped, j.output, ifeCopyOpts{
			order: tileorder.RowMajor, mpp: oneMPP(md.MPP.X, md.MPP.Y), mag: md.Magnification,
			emptyTiles: true, noAssociated: j.noAssociated,
			attrs: ifeProvenanceAttrs(map[string]string{j.ifeAttribute: prov}, j.keepProvenance),
		})
		return err
	}
	if j.target != "cog-wsi" {
		return tiffTileCopy(src, j.input, tiffCopyParams{
			Output: j.output, Target: j.target, BigTIFF: "auto", TileOrder: "row-major",
			NoAssociated: j.noAssociated, Drops: drops, Provenance: prov,
			ExtraLevels: j.extraLevels, StripProvenance: j.stripProvenance, KeepProvenance: j.keepProvenance,
		})
	}

	if err := checkArchiveCopy(src, "cog-wsi"); err != nil {
		return err
	}
	desc := fmt.Sprintf("source=%s; %s", src.Format(), joinProvenance(j.keepProvenance, prov))
	// A copy of an archive keeps its provenance (wsitools#216).
	if ap := reversibleProvenanceOf(src, j.input); ap != "" {
		desc += " " + ap
	}
	md := src.Metadata()
	w, err := createCOG(j.output, cogwsiwriter.Options{
		BigTIFF:         cogwsiwriter.BigTIFFAuto,
		ToolsVersion:    Version,
		DefaultOrder:    tileorder.RowMajor,
		EmptyTileNoData: cogwsiEmptyNoData,
		Metadata: cogwsiwriter.Metadata{
			MPPX: md.MPPX, MPPY: md.MPPY, Magnification: md.Magnification,
			ICCProfile: md.ICCProfile, Make: md.Make, Model: md.Model, Software: md.Software,
			AcquisitionDateTime: md.AcquisitionDateTime,
			SourceFormat:        src.Format(),
			SourceImageDesc:     desc,
		},
	})
	if err != nil {
		return fmt.Errorf("create output: %w", err)
	}
	if err := writeCOGWSI(w, src, j.rawJP2K, assocEditPlan{dropAll: j.noAssociated}, drops, nil, j.extraLevelsCOG); err != nil {
		w.Abort()
		return err
	}
	if err := closeCOGWSI(w); err != nil {
		return fmt.Errorf("close output: %w", err)
	}
	return nil
}
