package main

import (
	"context"
	"errors"
	"fmt"
	"math/bits"
	"regexp"
	"strings"

	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/codec"
	"github.com/wsilabs/wsitools/internal/derivedsource"
	dicomwriter "github.com/wsilabs/wsitools/internal/dicomwriter"
	"github.com/wsilabs/wsitools/internal/retile"
	"github.com/wsilabs/wsitools/internal/source"
	"github.com/wsilabs/wsitools/internal/tiff"
	"github.com/wsilabs/wsitools/internal/tiff/cogwsiwriter"
	"github.com/wsilabs/wsitools/internal/tiff/streamwriter"
)

// writePyramidized writes r's output: level 0 and the associated images
// copied as stored, the rebuilt levels between them, and prov recorded in
// place of depyramidize's record.
func writePyramidized(ctx context.Context, r *pyrRun, prov string) error {
	opened, err := source.Open(r.args.Input)
	if err != nil {
		return source.OpenFailed(r.args.Input, err)
	}
	defer opened.Close()
	switch r.target {
	case "dicom":
		return writePyramidizedDICOM(ctx, r, opened, prov)
	case "ife":
		return writePyramidizedIFE(ctx, r, prov)
	}
	src, err := source.KeepLevels(opened, []int{0})
	if err != nil {
		return err
	}
	return writeTileCopy(src, r.slide, tileCopyJob{
		input: r.args.Input, output: r.args.Output, target: r.target, force: r.args.Force,
		noAssociated: r.args.NoAssociated, rawJP2K: rawJP2KTileCopyTag(r.args.Input, opened),
		provenance: prov, stripProvenance: "depyramidize", keepProvenance: r.sparsifyRecord,
		extraLevels:    func(w *streamwriter.Writer) error { return buildPyrLevels(ctx, r, w) },
		extraLevelsCOG: func(w *cogwsiwriter.Writer) error { return buildPyrLevelsCOGWSI(ctx, r, w) },
	})
}

// pyrChain is the engine's level chain for r: level 0's octaves down to the
// smallest rebuilt level, each rebuilt level at its own size and tile size,
// and the rest (level 0 included) intermediate: computed to feed the box
// descent, not written. byPosition numbers levels by their place in the
// chain (the DICOM spool's numbering); otherwise the written levels are
// numbered 0, 1, ... and the intermediate ones -1 (the TIFF sinks').
func pyrChain(r *pyrRun, byPosition bool) []retile.LevelSpec {
	l0 := wsireader.Size{W: r.l0.w, H: r.l0.h}
	last := r.levels[len(r.levels)-1].factor
	chain := retile.ComputeLevels(l0, r.l0.tileW, r.l0.tileH, 0, 2, bits.Len(uint(last)))
	byFactor := map[int]pyrLevel{}
	for _, l := range r.levels {
		byFactor[l.factor] = l
	}
	written := 0
	for i := range chain {
		c := &chain[i]
		l, ok := byFactor[1<<i]
		if i == 0 || !ok {
			c.Intermediate = true
			c.Index = -1
			if byPosition {
				c.Index = i
			}
			continue
		}
		// The recorded size, exactly: the scanner may have rounded down
		// where the engine rounds up, so the engine builds its own size and
		// the writer records the scanner's, 1 px smaller, dropping that
		// partial row or column as the scanner did (planPyramidize checks
		// the record is within 1 px).
		c.SinkWidth, c.SinkHeight = l.w, l.h
		c.TileW, c.TileH = l.tileW, l.tileH
		c.Cols, c.Rows = (l.w+l.tileW-1)/l.tileW, (l.h+l.tileH-1)/l.tileH
		c.Intermediate = false
		c.Index = written
		if byPosition {
			c.Index = i
		}
		written++
	}
	return chain
}

// pyrEncoders encodes each rebuilt level with its own encoder, keyed by the
// level's LevelSpec.Index (retile.LevelTileEncoder).
type pyrEncoders map[int]retile.TileEncoder

func (e pyrEncoders) EncodeTile([]byte, int, int) ([]byte, error) {
	return nil, errors.New("pyramidize: a tile came without its level")
}

func (e pyrEncoders) EncodeLevelTile(level int, rgb []byte, w, h int) ([]byte, error) {
	enc, ok := e[level]
	if !ok {
		return nil, fmt.Errorf("pyramidize: no encoder for level %d", level)
	}
	return enc.EncodeTile(rgb, w, h)
}

// pyrTIFFLevel is a rebuilt level's encoder, for the TIFF-family writers.
type pyrTIFFLevel struct {
	spec retile.LevelSpec
	enc  codec.Encoder
}

// newPyrTIFFEncoders makes each written level of chain its encoder, at its
// codec and quality (keeping the source's chroma subsampling, as every
// re-encode does). close closes them.
func newPyrTIFFEncoders(r *pyrRun, chain []retile.LevelSpec) (levels []pyrTIFFLevel, encs pyrEncoders, closeAll func(), err error) {
	encs = pyrEncoders{}
	closeAll = func() {
		for _, l := range levels {
			l.enc.Close()
		}
	}
	k := 0
	for _, c := range chain {
		if c.Intermediate {
			continue
		}
		l := r.levels[k]
		k++
		fac, ferr := codec.Lookup(l.codec)
		if ferr != nil {
			closeAll()
			return nil, nil, nil, fmt.Errorf("pyramidize: level %d's codec %q: %w", k, l.codec, ferr)
		}
		knobs := r.levelKnobs(l)
		enc, eerr := fac.NewEncoder(codec.LevelGeometry{TileWidth: l.tileW, TileHeight: l.tileH, PixelFormat: codec.PixelFormatRGB8}, codec.Quality{Knobs: knobs})
		if eerr != nil {
			closeAll()
			return nil, nil, nil, fmt.Errorf("pyramidize: level %d's encoder: %w", k, eerr)
		}
		levels = append(levels, pyrTIFFLevel{spec: c, enc: enc})
		encs[c.Index] = &codecTileEncoder{enc: enc, tileW: l.tileW, tileH: l.tileH}
	}
	return levels, encs, closeAll, nil
}

// levelKnobs are the encoder knobs for rebuilt level l: its codec's
// defaults at its quality, and for JPEG its recorded (or level 0's)
// tables and colorspace, so it's encoded as the source's levels were
// (--quality keeps the colorspace and replaces the tables), keeping the
// source's chroma subsampling.
func (r *pyrRun) levelKnobs(l pyrLevel) map[string]string {
	knobs := codecDefaultKnobs(l.codec)
	if l.q > 0 {
		knobs["q"] = fmt.Sprint(l.q)
	}
	if l.quality == "lossless" && l.codec == "jpeg2000" {
		knobs["reversible"] = "true"
	}
	if l.codec == "jpeg" && l.enc != nil {
		ek := l.enc.knobs(r.target == "svs")
		if r.args.Quality != 0 {
			delete(ek, "dqt")
			delete(ek, "tq")
		}
		for k, v := range ek {
			knobs[k] = v
		}
	}
	return withSourceSubsampling(knobs, l.codec, r.slide)
}

// pyrRegion is level 0, whole.
func (r *pyrRun) pyrRegion() wsireader.Region {
	return wsireader.Region{Size: wsireader.Size{W: r.l0.w, H: r.l0.h}}
}

func (r *pyrRun) workers() int {
	if r.args.Workers > 0 {
		return r.args.Workers
	}
	return 0
}

// buildPyrLevels writes r's rebuilt levels into w, after level 0.
func buildPyrLevels(ctx context.Context, r *pyrRun, w *streamwriter.Writer) error {
	chain := pyrChain(r, false)
	levels, encs, closeAll, err := newPyrTIFFEncoders(r, chain)
	if err != nil {
		return err
	}
	defer closeAll()
	handles := make([]*streamwriter.LevelHandle, len(levels))
	for i, l := range levels {
		h, err := w.AddLevel(streamwriter.LevelSpec{
			ImageWidth: uint32(l.spec.SinkWidth), ImageHeight: uint32(l.spec.SinkHeight),
			TileWidth: uint32(l.spec.TileW), TileHeight: uint32(l.spec.TileH),
			Compression: l.enc.TIFFCompressionTag(), Predictor: codec.TIFFPredictor(l.enc), Photometric: l.enc.TIFFPhotometric(),
			SamplesPerPixel: 3, BitsPerSample: []uint16{8, 8, 8}, JPEGTables: l.enc.LevelHeader(),
			NewSubfileType: newSubfileTypeForLevel(i+1, r.target), WSIImageType: tiff.WSIImageTypePyramid,
		})
		if err != nil {
			return fmt.Errorf("add level %d: %w", i+1, err)
		}
		handles[i] = h
	}
	ep, err := r.sparseEngine(chain)
	if err != nil {
		return err
	}
	var blanks []*streamwriter.SharedTile
	if r.sparse != nil {
		// Each level's blank tile, encoded as its other tiles are.
		for i, l := range levels {
			b, err := encs[l.spec.Index].EncodeTile(flatRGB(l.spec.TileW, l.spec.TileH, r.sparse.bg), l.spec.TileW, l.spec.TileH)
			if err != nil {
				return fmt.Errorf("level %d's blank tile: %w", i+1, err)
			}
			st, err := handles[i].NewSharedTile(b)
			if err != nil {
				return fmt.Errorf("level %d's blank tile: %w", i+1, err)
			}
			blanks = append(blanks, st)
		}
	}
	var sink retileSink = newStreamwriterSink(handles)
	if blanks != nil {
		sink = &sharedBlankSink{streamwriterSink: sink.(*streamwriterSink), blanks: blanks}
	}
	region := r.pyrRegion()
	return runEngineRetileAt(ctx, r.slide, ep, region, region.Size, chain, encs, sink, r.workers())
}

// sparseEngine is the engine pass over r's level 0: with a sparse level 0,
// chain's tiles over only dropped level-0 tiles are dropped, and the
// dropped tiles are painted the background (wsitools#252).
func (r *pyrRun) sparseEngine(chain []retile.LevelSpec) (enginePlane, error) {
	if r.sparse == nil {
		return enginePlane{}, nil
	}
	drop, err := r.sparse.dropped(chain)
	if err != nil {
		return enginePlane{}, err
	}
	return enginePlane{dropped: drop, prepare: r.sparse.paint}, nil
}

// buildPyrLevelsCOGWSI is buildPyrLevels for COG-WSI.
func buildPyrLevelsCOGWSI(ctx context.Context, r *pyrRun, w *cogwsiwriter.Writer) error {
	chain := pyrChain(r, false)
	levels, encs, closeAll, err := newPyrTIFFEncoders(r, chain)
	if err != nil {
		return err
	}
	defer closeAll()
	handles := make([]*cogwsiwriter.LevelHandle, len(levels))
	specs := make([]retile.LevelSpec, len(levels))
	for i, l := range levels {
		h, err := w.AddLevel(cogwsiwriter.LevelSpec{
			ImageWidth: uint32(l.spec.SinkWidth), ImageHeight: uint32(l.spec.SinkHeight),
			TileWidth: uint32(l.spec.TileW), TileHeight: uint32(l.spec.TileH),
			Compression: l.enc.TIFFCompressionTag(), Predictor: codec.TIFFPredictor(l.enc), Photometric: l.enc.TIFFPhotometric(),
			SamplesPerPixel: 3, BitsPerSample: []uint16{8, 8, 8}, JPEGTables: l.enc.LevelHeader(),
		})
		if err != nil {
			return fmt.Errorf("add level %d: %w", i+1, err)
		}
		handles[i], specs[i] = h, l.spec
	}
	ep, err := r.sparseEngine(chain)
	if err != nil {
		return err
	}
	region := r.pyrRegion()
	return runEngineRetileAt(ctx, r.slide, ep, region, region.Size, chain, encs, newCogwsiSink(handles, specs), r.workers())
}

// writePyramidizedDICOM writes r's output as a DICOM series: level 0's
// frames as stored, and the rebuilt levels spooled from the engine.
func writePyramidizedDICOM(ctx context.Context, r *pyrRun, opened source.Source, prov string) error {
	chain := pyrChain(r, true)
	encs := pyrEncoders{}
	var comp source.Compression
	k := 0
	for i, c := range chain {
		if c.Intermediate {
			continue
		}
		l := r.levels[k]
		k++
		var fe *dicomFrameEncoder
		var fc source.Compression
		var err error
		switch {
		case l.codec == "jpeg":
			fe, fc, err = newDicomJPEGFrameEncoder(r.levelKnobs(l))
		case l.codec == "jpeg2000" && l.quality == "lossless":
			// A lossless JPEG 2000 level kept lossless (wsitools#218).
			fe, fc, err = newJ2KFrameEncoderKnobs(l.codec, r.levelKnobs(l))
		default:
			fe, fc, err = newDicomFrameEncoder(l.codec, l.q, sourceJPEGSubsampling(r.slide))
		}
		if err != nil {
			return err
		}
		defer fe.Close()
		fe.tileW, fe.tileH = l.tileW, l.tileH
		encs[i], comp = fe, fc
	}
	src0 := opened.Levels()[0]
	g := src0.Grid()
	l0 := derivedsource.PassthroughLevel(src0, 0, 0, g.X, g.Y, r.l0.w, r.l0.h)
	md := opened.Metadata()
	region := r.pyrRegion()
	lossy, err := newDICOMLossy(opened, r.args.Input)
	if err != nil {
		return err
	}
	ep, err := r.sparseEngine(chain)
	if err != nil {
		return err
	}
	// A sparse level 0's missing frames stay missing, and so do the rebuilt
	// frames over only those (EmptyTiles, wsitools#252); sparsify's record
	// stays beside pyramidize's, as it does in the TIFF family.
	return runDICOMEngine(ctx, r.slide, region, region.Size, "", 0, r.workers(), opened.Format(), md, opened.Associated(), dicomwriter.Options{
		Associated:            !r.args.NoAssociated,
		L0ImageType:           []string{"DERIVED", "PRIMARY", "VOLUME", "NONE"},
		Identity:              dicomIdentity(md, r.args.Input),
		EmptyTiles:            true,
		DerivationDescription: joinProvenance(r.sparsifyRecord, prov),
		LossyHistory:          lossy.reencoded(true, src0.Size()),
		Slide:                 dicomSlide(opened, r.args.Input, region),
		Carried:               dicomCarried(opened, r.args.Input),
	}, r.args.Output, r.args.Force, &dicomEngineExtra{storedL0: l0, levels: chain, enc: encs, comp: comp, dropped: ep.dropped, prepare: ep.prepare})
}

// withoutProvenance is desc without the provenance the wsitools command cmd
// recorded in it: an Aperio "|WSITools <Cmd> = ..." property, or an OME-XML
// CommentAnnotation "Annotation:wsitools-<cmd>" (withAperioProvenance,
// withOMEProvenance).
func withoutProvenance(desc, cmd string) string {
	if cmd == "" {
		return desc
	}
	key := "WSITools " + strings.ToUpper(cmd[:1]) + cmd[1:]
	aperio := regexp.MustCompile(`\|` + regexp.QuoteMeta(key) + ` = wsitools/[^\s|]+ ` + regexp.QuoteMeta(cmd) + `[^|]*`)
	ome := regexp.MustCompile(`<CommentAnnotation ID="Annotation:wsitools-` + regexp.QuoteMeta(cmd) + `"[^>]*><Value>[^<]*</Value></CommentAnnotation>`)
	desc = aperio.ReplaceAllString(desc, "")
	desc = ome.ReplaceAllString(desc, "")
	return strings.Replace(desc, "<StructuredAnnotations></StructuredAnnotations>", "", 1)
}
