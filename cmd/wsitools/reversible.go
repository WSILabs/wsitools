package main

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/wsilabs/wsireader"
	wsijxl "github.com/wsilabs/wsireader/decoder/jpegxl"

	"github.com/wsilabs/wsitools/internal/codec/jpegxl"
	"github.com/wsilabs/wsitools/internal/source"
	"github.com/wsilabs/wsitools/internal/tiff"
)

// Reversible JPEG XL (wsitools#176 phase 3;
// docs/superpowers/specs/2026-12-27-reversible-jpegxl-design.md): a tile copy
// that recompresses each JPEG tile as JPEG XL carrying the JPEG's
// reconstruction data, so restoring gives back the tiles and the levels'
// JPEGTables byte for byte.

// cvReversible is convert's and transcode's --reversible.
var cvReversible bool

// cvArchive is the archive --reversible asks for, set by runConvert; nil
// when it's off.
var cvArchive *reversibleArchive

func addReversibleFlag(f *pflag.FlagSet, dst *bool) {
	f.BoolVar(dst, "reversible", false,
		"keep the JPEG tiles exactly: with --codec jpegxl, recompress them as JPEG XL that restores\n"+
			"to the same JPEG bytes; with --codec jpeg, restore such an archive (svs, tiff, ome-tiff,\n"+
			"cog-wsi and dicom, into the same format)")
	f.BoolVar(&cvDryRun, "dry-run", false, "check the convert, report the output pyramid it would write with an estimated size (a --rect crop's, a --reversible archive's,\n"+
		"or any convert into svs, tiff, ome-tiff, cog-wsi or dicom), and write nothing")
	f.BoolVar(&cvJSON, "json", false, "with --dry-run: print the report as JSON")
}

// reversibleArchive is --reversible's settings: archiving, or restoring
// an archive.
type reversibleArchive struct {
	restore bool
	effort  int // libjxl's, 1 to 9; archiving only
	workers int
}

// reversibleSourceTargets maps each source format --reversible archives to
// the one target it writes: the same format (a Philips TIFF into a generic
// TIFF, the TIFF it is).
var reversibleSourceTargets = map[wsireader.Format]string{
	wsireader.FormatSVS:         "svs",
	wsireader.FormatGenericTIFF: "tiff",
	wsireader.FormatPhilipsTIFF: "tiff",
	wsireader.FormatOMETIFF:     "ome-tiff",
	wsireader.FormatCOGWSI:      "cog-wsi",
	wsireader.FormatDICOM:       "dicom",
}

// reversibleTarget reports whether --reversible writes target.
func reversibleTarget(target string) bool {
	for _, t := range reversibleSourceTargets {
		if t == target {
			return true
		}
	}
	return false
}

// checkReversible checks --reversible's combination with convert's other
// flags, for input and the resolved target, and returns the archive it asks
// for (nil when --reversible is off).
func checkReversible(cmd *cobra.Command, input, target string) (*reversibleArchive, error) {
	if !cvReversible {
		lossyJPEGXLNote(input)
		return nil, nil
	}
	// Both directions need libjxl (wsitools#215).
	if jpegxl.EncoderVersion() == "" {
		return nil, unsupportedOp(errors.New("--reversible needs JPEG XL, which this build leaves out (-tags nojxl)"))
	}
	restore := false
	switch cvCodec {
	case "jpegxl":
	case "jpeg":
		restore = true
	default:
		return nil, withCode(codeUsage, "", errors.New("--reversible needs --codec jpegxl (archive) or --codec jpeg (restore)"))
	}
	for _, f := range []struct {
		set  bool
		name string
	}{
		{cvFactor != 1, "--factor"},
		{cvTargetMag != 0, "--target-mag"},
		{rectFlagsSet(cmd), "--rect"},
		{cvTileSize > 0, "--tile-size"},
		{cvLossless, "--lossless"},
		{source.Selection().IsMulti(), "--z all / --pyramid all"},
	} {
		if f.set {
			return nil, withCode(codeUsage, "", fmt.Errorf("--reversible keeps the JPEG tiles as they are; it can't be combined with %s", f.name))
		}
	}
	effort := 0
	if restore {
		if cvQuality != "" {
			return nil, withCode(codeUsage, "", errors.New("--reversible --codec jpeg restores the archived JPEG tiles; it takes no --quality"))
		}
	} else {
		var err error
		if effort, err = parseReversibleQuality(cvQuality); err != nil {
			return nil, withCode(codeUsage, "", err)
		}
	}

	f, err := wsireader.OpenFile(input)
	if err != nil {
		return nil, source.OpenFailed(input, err)
	}
	format := f.Format()
	_ = f.Close()
	want, ok := reversibleSourceTargets[format]
	if !ok {
		return nil, unsupportedOp(fmt.Errorf("--reversible archives SVS, TIFF, OME-TIFF, COG-WSI and DICOM slides, not %s", format))
	}
	if target != want {
		return nil, unsupportedOp(fmt.Errorf("--reversible writes a %s source as %s only, not --to %s", format, want, target))
	}
	workers := cvWorkers
	if workers <= 0 {
		workers = runtime.NumCPU()
	}
	return &reversibleArchive{restore: restore, effort: effort, workers: workers}, nil
}

// lossyJPEGXLNote notes on stderr that --codec jpegxl re-encodes a JPEG
// slide's pixels, which is lossy, and that --reversible keeps its JPEGs
// exactly (wsitools#215). A plain re-encode is what was asked for, so it's
// a note, not a refusal.
func lossyJPEGXLNote(input string) {
	if cvCodec != "jpegxl" {
		return
	}
	f, err := wsireader.OpenFile(input)
	if err != nil {
		return
	}
	defer f.Close()
	if ls := f.Default().Levels; len(ls) > 0 && source.CompressionOf(ls[0].Compression) == source.CompressionJPEG {
		fmt.Fprintln(os.Stderr, "note: --codec jpegxl re-encodes this slide's JPEG tiles from pixels, which loses detail; "+
			"--reversible recompresses them instead, so they can be restored byte for byte")
	}
}

// parseReversibleQuality parses --quality for --reversible: empty, or
// effort=N with N from 1 to 9 (libjxl's encoder effort). Returns the effort.
func parseReversibleQuality(q string) (int, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return jpegxl.DefaultEffort, nil
	}
	k, v, ok := strings.Cut(q, "=")
	if !ok || strings.TrimSpace(k) != "effort" || strings.Contains(v, ",") {
		return 0, fmt.Errorf("--reversible takes only --quality effort=N (1 to 9), not %q: the tiles aren't re-encoded", q)
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 1 || n > 9 {
		return 0, fmt.Errorf("--quality effort=%s: want 1 to 9", strings.TrimSpace(v))
	}
	return n, nil
}

// checkSource refuses a source --reversible can't archive (a level that
// isn't JPEG) or restore (a level that isn't a reversible JPEG XL
// archive's).
func (a *reversibleArchive) checkSource(src source.Source) error {
	check := a.checkLevel
	if src.Format() == string(wsireader.FormatDICOM) {
		check = a.checkDICOMLevel
	}
	for _, lvl := range src.Levels() {
		if err := check(lvl); err != nil {
			return err
		}
	}
	return nil
}

func (a *reversibleArchive) checkLevel(lvl source.Level) error {
	c := lvl.Compression()
	if !a.restore {
		if c != source.CompressionJPEG {
			return unsupportedOp(fmt.Errorf("--reversible archives JPEG tiles; level %d is %s", lvl.Index(), c))
		}
		return nil
	}
	// The stored compression: wsireader's SVS and OME-TIFF readers don't
	// name JPEG XL, which their formats don't define.
	comp, _ := source.StoredShort(lvl, tiff.TagCompression)
	if _, ok := source.StoredShort(lvl, tiff.TagWSISourcePhotometric); comp != tiff.CompressionJPEGXL || !ok {
		return unsupportedOp(fmt.Errorf("--reversible --codec jpeg restores a reversible JPEG XL archive (made with --codec jpegxl --reversible); level %d isn't one (compression %d, no tag %d)",
			lvl.Index(), comp, tiff.TagWSISourcePhotometric))
	}
	return nil
}

// levelArchive archives one level's tiles as reversible JPEG XL, or
// restores them.
type levelArchive struct {
	// lvl reads the level's tiles as stored: for archiving a level with
	// JPEGTables, bodies without the tables the reader splices in.
	lvl source.Level
	// tables is the JPEG level's JPEGTables: the source's when archiving,
	// the restored level's when restoring. nil when its tiles are
	// standalone JPEGs.
	tables []byte
	// tags are an archived level's private tags (65088–65090).
	tags []tiff.RawTag
	// photometric is a restored level's Photometric.
	photometric uint16

	restore       bool
	prefix        []byte
	width, height int
	effort        int
}

// level sets up archiving or restoring orig, a level of a TIFF-family
// source.
func (a *reversibleArchive) level(orig source.Level) (*levelArchive, error) {
	if err := a.checkLevel(orig); err != nil {
		return nil, err
	}
	ts := orig.TileSize()
	if a.restore {
		la := &levelArchive{lvl: orig, restore: true, width: ts.X, height: ts.Y}
		la.photometric, _ = source.StoredShort(orig, tiff.TagWSISourcePhotometric)
		tables, tok := source.StoredTag(orig, tiff.TagWSISourceJPEGTables)
		prefix, pok := source.StoredTag(orig, tiff.TagWSISourceTilePrefix)
		if tok != pok {
			return nil, fmt.Errorf("--reversible: level %d has one of tags %d and %d, not both",
				orig.Index(), tiff.TagWSISourceJPEGTables, tiff.TagWSISourceTilePrefix)
		}
		if tok {
			la.tables, la.prefix = tables.Raw, prefix.Raw
		}
		return la, nil
	}
	photometric, ok := source.StoredPhotometric(orig)
	if !ok {
		return nil, fmt.Errorf("--reversible: level %d has no Photometric tag to keep", orig.Index())
	}
	la := &levelArchive{lvl: orig, width: ts.X, height: ts.Y, effort: a.effort}
	if sj, ok := source.StoredJPEGOf(orig); ok {
		la.lvl = source.WithTileReader(orig, sj.BodyInto, sj.BodyMaxSize)
		la.tables = sj.Tables
		la.prefix = sj.Prefix
		la.tags = append(la.tags,
			tiff.RawTag{Tag: tiff.TagWSISourceJPEGTables, Type: tiff.TypeUNDEFINED, Value: sj.Tables},
			tiff.RawTag{Tag: tiff.TagWSISourceTilePrefix, Type: tiff.TypeUNDEFINED, Value: sj.Prefix})
	}
	la.tags = append(la.tags, tiff.RawTag{Tag: tiff.TagWSISourcePhotometric, Type: tiff.TypeSHORT, Value: []uint16{photometric}})
	return la, nil
}

// convert archives or restores a stored tile.
func (la *levelArchive) convert(stored []byte) ([]byte, error) {
	if la.restore {
		return la.rebuild(stored)
	}
	return la.recompress(stored)
}

// recompress turns a stored tile into its reversible JPEG XL: the tables
// it uses spliced in (wsireader.ReferencedJPEGTables, as libjxl can't keep
// reconstruction data for unused tables that differ from the used ones),
// then recompressed and checked to rebuild the same JPEG.
func (la *levelArchive) recompress(stored []byte) ([]byte, error) {
	jpg, err := la.spliced(stored)
	if err != nil {
		return nil, err
	}
	// What libjxl refuses, named (arithmetic coding, 12-bit, CMYK, ...).
	if err := jpegxl.CheckRecompressible(jpg); err != nil {
		return nil, err
	}
	return jpegxl.RecompressJPEG(jpg, la.width, la.height, la.effort)
}

// spliced is a stored tile as the complete JPEG archiving recompresses:
// with the tables it uses spliced in, for a level with JPEGTables.
func (la *levelArchive) spliced(stored []byte) ([]byte, error) {
	if la.prefix == nil {
		return stored, nil
	}
	ref, err := wsireader.ReferencedJPEGTables(la.prefix, stored)
	if err != nil {
		return nil, err
	}
	return wsireader.SpliceJPEGTile(ref, stored)
}

// rebuild turns an archived tile back into the tile it was archived from:
// the JPEG rebuilt from its reconstruction data (checked against its
// digest), with the tables archiving spliced in taken out again.
func (la *levelArchive) rebuild(jxl []byte) ([]byte, error) {
	jpg, err := wsijxl.ReconstructJPEG(jxl, la.width, la.height)
	if err != nil {
		return nil, err
	}
	if la.prefix == nil {
		return jpg, nil
	}
	ref, err := wsireader.ReferencedJPEGTables(la.prefix, jpg)
	if err != nil {
		return nil, err
	}
	return wsireader.UnspliceJPEGTile(ref, jpg)
}

// jpegFirstTile is a restored level's tile (0, 0) as a complete JPEG, for
// reading its framing; ok is false when it can't be read.
func (la *levelArchive) jpegFirstTile() ([]byte, bool) {
	buf := make([]byte, la.lvl.TileMaxSize())
	n, err := la.lvl.TileInto(0, 0, buf)
	if err != nil {
		return nil, false
	}
	jpg, err := wsijxl.ReconstructJPEG(buf[:n], la.width, la.height)
	return jpg, err == nil
}

// archiveTile is a tile of a batch archiveBatch converts.
type archiveTile struct {
	x, y uint32
	data []byte // the stored tile, then the tile to write
	skip bool   // written as something else (empty): not converted
}

// archiveBatch archives or restores the tiles of batch not marked skip, on
// up to workers goroutines, in place. The first error names its tile.
func (la *levelArchive) archiveBatch(batch []archiveTile, workers int) error {
	if workers < 1 {
		workers = 1
	}
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		ferr error
		next = make(chan int)
	)
	for range min(workers, len(batch)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				t := &batch[i]
				out, err := la.convert(t.data)
				if err != nil {
					mu.Lock()
					if ferr == nil {
						ferr = fmt.Errorf("tile (%d,%d): %w", t.x, t.y, err)
					}
					mu.Unlock()
					continue
				}
				t.data = out
			}
		}()
	}
	for i := range batch {
		if !batch[i].skip {
			next <- i
		}
	}
	close(next)
	wg.Wait()
	return ferr
}

// archiveBatchSize is how many tiles a level's copy reads before
// recompressing them together.
func (a *reversibleArchive) batchSize() int { return 4 * a.workers }

// reversibleError explains an archive's refusal.
func reversibleError(level int, err error) error {
	if errors.Is(err, jpegxl.ErrNotReversible) {
		return unsupportedOp(fmt.Errorf("--reversible: level %d %w; nothing written (a level holds one compression, so the slide can't be archived)", level, err))
	}
	return fmt.Errorf("--reversible: level %d %w", level, err)
}
