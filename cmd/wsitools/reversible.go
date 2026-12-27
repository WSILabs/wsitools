package main

import (
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/wsilabs/wsireader"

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
			"to the same JPEG bytes (svs, tiff, ome-tiff and cog-wsi, into the same format)")
}

// reversibleArchive is a --reversible archive's settings.
type reversibleArchive struct {
	effort  int // libjxl's, 1 to 9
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
}

// checkReversible checks --reversible's combination with convert's other
// flags, for input and the resolved target, and returns the archive it asks
// for (nil when --reversible is off).
func checkReversible(cmd *cobra.Command, input, target string) (*reversibleArchive, error) {
	if !cvReversible {
		return nil, nil
	}
	switch cvCodec {
	case "jpegxl":
	case "jpeg":
		return nil, errors.New("--reversible --codec jpeg restores an archive, which isn't built yet")
	default:
		return nil, errors.New("--reversible needs --codec jpegxl (archive) or --codec jpeg (restore)")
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
			return nil, fmt.Errorf("--reversible keeps the JPEG tiles as they are; it can't be combined with %s", f.name)
		}
	}
	effort, err := parseReversibleQuality(cvQuality)
	if err != nil {
		return nil, err
	}

	f, err := wsireader.OpenFile(input)
	if err != nil {
		return nil, source.OpenFailed(input, err)
	}
	format := f.Format()
	_ = f.Close()
	want, ok := reversibleSourceTargets[format]
	if !ok {
		return nil, fmt.Errorf("--reversible archives SVS, TIFF, OME-TIFF and COG-WSI slides, not %s", format)
	}
	if target != want {
		return nil, fmt.Errorf("--reversible writes a %s source as %s only, not --to %s", format, want, target)
	}
	workers := cvWorkers
	if workers <= 0 {
		workers = runtime.NumCPU()
	}
	return &reversibleArchive{effort: effort, workers: workers}, nil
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

// checkReversibleSource refuses a source whose levels aren't all JPEG.
func checkReversibleSource(src source.Source) error {
	for _, lvl := range src.Levels() {
		if c := lvl.Compression(); c != source.CompressionJPEG {
			return fmt.Errorf("--reversible archives JPEG tiles; level %d is %s", lvl.Index(), c)
		}
	}
	return nil
}

// levelArchive recompresses one level's tiles as reversible JPEG XL.
type levelArchive struct {
	// lvl reads the level's tiles as stored: bodies without the tables the
	// reader splices in, for a level with JPEGTables.
	lvl source.Level
	// tables is the level's JPEGTables, as stored; nil when its tiles are
	// standalone JPEGs.
	tables []byte
	// tags are the level's private tags (65088–65090).
	tags []tiff.RawTag

	prefix        []byte
	width, height int
	effort        int
}

// level sets up archiving orig: a JPEG level of a TIFF-family source.
func (a *reversibleArchive) level(orig source.Level) (*levelArchive, error) {
	if orig.Compression() != source.CompressionJPEG {
		return nil, fmt.Errorf("--reversible archives JPEG tiles; level %d is %s", orig.Index(), orig.Compression())
	}
	photometric, ok := source.StoredPhotometric(orig)
	if !ok {
		return nil, fmt.Errorf("--reversible: level %d has no Photometric tag to keep", orig.Index())
	}
	ts := orig.TileSize()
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

// recompress turns a stored tile into its reversible JPEG XL: the tables
// it uses spliced in (wsireader.ReferencedJPEGTables, as libjxl can't keep
// reconstruction data for unused tables that differ from the used ones),
// then recompressed and checked to rebuild the same JPEG.
func (la *levelArchive) recompress(stored []byte) ([]byte, error) {
	jpg := stored
	if la.prefix != nil {
		ref, err := wsireader.ReferencedJPEGTables(la.prefix, stored)
		if err != nil {
			return nil, err
		}
		if jpg, err = wsireader.SpliceJPEGTile(ref, stored); err != nil {
			return nil, err
		}
	}
	return jpegxl.RecompressJPEG(jpg, la.width, la.height, la.effort)
}

// archiveTile is a tile of a batch archiveBatch recompresses.
type archiveTile struct {
	x, y uint32
	data []byte // the stored tile, then its JPEG XL
	skip bool   // written as something else (shared or empty): not recompressed
}

// archiveBatch recompresses the tiles of batch not marked skip, on up to
// workers goroutines, in place. The first error names its tile.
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
				jxl, err := la.recompress(t.data)
				if err != nil {
					mu.Lock()
					if ferr == nil {
						ferr = fmt.Errorf("tile (%d,%d): %w", t.x, t.y, err)
					}
					mu.Unlock()
					continue
				}
				t.data = jxl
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
		return fmt.Errorf("--reversible: level %d %w; nothing written (a level holds one compression, so the slide can't be archived)", level, err)
	}
	return fmt.Errorf("--reversible: level %d %w", level, err)
}
