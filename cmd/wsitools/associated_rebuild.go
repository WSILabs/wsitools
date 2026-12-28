package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"log/slog"
	"os"

	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/osutil"

	"github.com/wsilabs/wsitools/internal/source"
	"github.com/wsilabs/wsitools/internal/tiff"
	"github.com/wsilabs/wsitools/internal/tiff/cogwsiwriter"
)

// assocEditPlan parameterizes writeCOGWSI's associated-image output.
// At most one of remove/replace is set. The empty plan writes all associated
// images verbatim; dropAll writes none (convert's --no-associated).
type assocEditPlan struct {
	remove  string                       // type to drop ("" = none)
	replace string                       // type to substitute/append ("" = none)
	spec    *cogwsiwriter.AssociatedSpec // replacement (when replace != "")
	dropAll bool                         // write no associated images
}

// cogwsiEmptyNoData is the GDAL_NODATA a COG-WSI with empty tiles carries:
// 255, so GDAL shows an empty tile white, as wsireader does, rather than
// black. GDAL also treats pure-white pixels as no data.
const cogwsiEmptyNoData = "255"

// writeCOGWSI copies the source pyramid (verbatim tiles) into w and writes its
// associated images per plan. It does NOT Abort/Close w — the caller owns the
// writer lifecycle. Pyramid tiles are copied, not re-encoded: JPEG tiles as
// storedFraming stores them.
// Tiles drops names (sparsify), and tiles the source doesn't store (a DICOM
// TILED_SPARSE or IFE gap) or the reader fills in (a Philips TIFF's
// background), are written empty: offset and byte count 0, which
// wsireader reads as white and GDAL as Options.EmptyTileNoData. A tile the
// source stores once for many slots (a sparsified slide's blank) is copied
// into each: a COG stores a level's tiles at ascending offsets in
// BLOCK_ORDER, which one copy pointed at from many slots breaks
// (wsitools#178), and making it empty would change its color. arch, when
// set, recompresses the JPEG tiles as reversible JPEG XL, or restores an
// archive's (--reversible).
// extra, when set, writes more pyramid levels after the copied ones, before
// the associated images (pyramidize's rebuilt levels).
func writeCOGWSI(w *cogwsiwriter.Writer, src source.Source, srcRawJP2K uint16, plan assocEditPlan, drops *tileDrops, arch *reversibleArchive, extra func(*cogwsiwriter.Writer) error) error {
	levels := src.Levels()
	var total int64
	for _, l := range levels {
		total += int64(l.Grid().X) * int64(l.Grid().Y)
	}
	bar := newTileProgress("copying", total)
	defer bar.Wait()
	// Verbatim JPEG tiles must carry the photometric matching their own framing
	// (JFIF/Adobe-YCbCr → YCbCr(6); bare/Aperio → RGB(2)); sampled once from L0.
	jpegPhoto := uint16(2)
	if len(levels) > 0 && compressionTagFor(levels[0].Compression()) == tiff.CompressionJPEG {
		probe := make([]byte, levels[0].TileMaxSize())
		if n, err := levels[0].TileInto(0, 0, probe); err == nil {
			jpegPhoto = jpegTilePhotometric(probe[:n])
		}
	}
	for _, orig := range levels {
		photometric := uint16(2)
		if compressionTagFor(orig.Compression()) == tiff.CompressionJPEG {
			photometric = levelJPEGPhotometric(orig, jpegPhoto)
		}
		// JPEG tiles stay abbreviated, with the source's JPEGTables (the
		// spec's §5; storedFraming).
		lvl, tables := storedFraming(orig, false)
		var la *levelArchive
		// An archived level's restore tags, kept by a verbatim copy
		// (wsitools#216).
		var kept []tiff.RawTag
		if arch == nil {
			if kept = archivedLevelTags(orig); kept != nil && drops != nil {
				return errArchive("sparsify")
			}
		}
		if arch != nil {
			var err error
			if la, err = arch.level(orig); err != nil {
				return err
			}
			lvl, tables = la.lvl, nil
		}
		spec := cogwsiwriter.LevelSpec{
			ImageWidth:      uint32(lvl.Size().X),
			ImageHeight:     uint32(lvl.Size().Y),
			TileWidth:       uint32(lvl.TileSize().X),
			TileHeight:      uint32(lvl.TileSize().Y),
			Compression:     tileCopyLevelCompression(lvl.Compression(), srcRawJP2K),
			Predictor:       source.LevelPredictor(lvl), // verbatim differenced rows keep tag 317
			Photometric:     photometric,
			SamplesPerPixel: 3,
			BitsPerSample:   []uint16{8, 8, 8},
			JPEGTables:      tables,
			IsL0:            lvl.Index() == 0,
		}
		// An archived level is JPEG XL, keeping what restoring it needs in
		// its private tags; a restored level is JPEG again, with the
		// source's tables and Photometric those tags kept.
		switch {
		case la != nil && la.restore:
			spec.Compression = tiff.CompressionJPEG
			spec.Photometric = la.photometric
			spec.JPEGTables = la.tables
		case la != nil:
			spec.Compression = tiff.CompressionJPEGXL
			spec.Photometric = 2
			spec.ExtraTags = la.tags
		default:
			spec.ExtraTags = kept
		}
		h, err := w.AddLevel(spec)
		if err != nil {
			return fmt.Errorf("add level %d: %w", lvl.Index(), err)
		}
		// Tiles the reader fills in (Philips' left-out background) are
		// stored empty, as missing ones are.
		built := source.BuiltTiles(context.Background(), lvl)
		buf := make([]byte, lvl.TileMaxSize())
		grid := lvl.Grid()
		// Read in the file's tile order, so the finalize reads the spool back
		// sequentially; for a source stored in that order this is also its
		// file order (wsitools#86).
		order := w.Order()
		// An archive reads a batch of tiles, recompresses them together,
		// then writes them in order; empty tiles stay empty.
		var batch []archiveTile
		write := func(t archiveTile) error {
			var err error
			if t.skip {
				err = h.WriteEmptyTile(t.x, t.y)
			} else {
				err = h.WriteTile(t.x, t.y, t.data)
			}
			if err != nil {
				return fmt.Errorf("write tile L%d(%d,%d): %w", lvl.Index(), t.x, t.y, err)
			}
			return bar.Tick()
		}
		flush := func() error {
			if len(batch) == 0 {
				return nil
			}
			if err := la.archiveBatch(batch, arch.workers); err != nil {
				return reversibleError(lvl.Index(), err)
			}
			for _, t := range batch {
				if err := write(t); err != nil {
					return err
				}
			}
			batch = batch[:0]
			return nil
		}
		for i := 0; i < grid.X*grid.Y; i++ {
			x, y := order.IndexToXY(uint32(i), uint32(grid.X), uint32(grid.Y))
			tx, ty := int(x), int(y)
			n, err := 0, error(nil)
			empty := drops.dropped(lvl.Index(), tx, ty) || built[image.Pt(tx, ty)]
			if !empty {
				n, err = lvl.TileInto(tx, ty, buf)
			}
			t := archiveTile{x: x, y: y}
			switch {
			case empty, errors.Is(err, wsireader.ErrSparseTile):
				t.skip = true
			case err != nil:
				return fmt.Errorf("read tile L%d(%d,%d): %w", lvl.Index(), tx, ty, err)
			case la != nil:
				t.data = append([]byte(nil), buf[:n]...)
			default:
				t.data = buf[:n]
			}
			if la == nil {
				if err := write(t); err != nil {
					return err
				}
				continue
			}
			batch = append(batch, t)
			if len(batch) >= arch.batchSize() {
				if err := flush(); err != nil {
					return err
				}
			}
		}
		if err := flush(); err != nil {
			return err
		}
	}

	if extra != nil {
		if err := extra(w); err != nil {
			return err
		}
	}
	return writeCOGWSIAssociated(w, src, plan)
}

// writeCOGWSIAssociated writes src's associated images into w per plan. It does
// NOT Abort/Close w — the caller owns the writer lifecycle. Split out of
// addCOGWSIAssociatedOrSkip adds a faithfully-copied SOURCE associated image to
// the cog-wsi writer, treating cog-wsi's unsupported-type rejection
// (ErrInvalidAssocType — cog-wsi accepts only label|macro|thumbnail|overview, so
// a source's probability/map image is not representable) as a NON-FATAL
// skip-with-warning rather than aborting the whole conversion. Returns nil on
// success or skip; a non-nil error only for genuinely fatal failures.
//
// Every faithful-copy loop over source associateds (plain convert, --factor/
// downsample, crop) MUST route through this so they degrade uniformly — the
// transform paths previously aborted where plain convert skipped (wsitools#36).
// It is deliberately NOT used for adding a known-valid type (a --replace target
// or a regenerated thumbnail): there, a rejection is a real error to surface.
func addCOGWSIAssociatedOrSkip(w *cogwsiwriter.Writer, spec cogwsiwriter.AssociatedSpec, typ string) error {
	if err := w.AddAssociated(spec); err != nil {
		if errors.Is(err, cogwsiwriter.ErrInvalidAssocType) {
			slog.Warn("skipping associated image with unsupported type", "type", typ, "reason", err)
			return nil
		}
		return fmt.Errorf("add associated %s: %w", typ, err)
	}
	return nil
}

// writeCOGWSI so the retile-engine path (which builds the pyramid itself) can
// reuse the verbatim associated-image copy.
func writeCOGWSIAssociated(w *cogwsiwriter.Writer, src source.Source, plan assocEditPlan) error {
	if plan.dropAll {
		return nil
	}

	replaced := false
	for _, a := range src.Associated() {
		if plan.remove != "" && a.Type() == plan.remove {
			continue
		}
		if plan.replace != "" && a.Type() == plan.replace {
			if err := w.AddAssociated(*plan.spec); err != nil {
				return fmt.Errorf("add replacement %s: %w", plan.replace, err)
			}
			replaced = true
			continue
		}
		spec, err := faithfulCOGWSISpec(a)
		if err != nil {
			if errors.Is(err, errSkipAssociated) {
				slog.Warn("skipping associated", "type", a.Type(), "reason", err)
				continue
			}
			return err
		}
		if err := addCOGWSIAssociatedOrSkip(w, spec, a.Type()); err != nil {
			return err
		}
	}
	// Upsert: replace of an absent type appends the new image.
	if plan.replace != "" && !replaced {
		if err := w.AddAssociated(*plan.spec); err != nil {
			return fmt.Errorf("add new %s: %w", plan.replace, err)
		}
	}
	return nil
}

// rebuildCOGWSI re-finalizes src as a COG-WSI at outPath with plan applied. It
// writes to a sibling temp file then atomically renames over outPath, so both
// -o and --in-place (outPath == input) are crash-safe.
func rebuildCOGWSI(src source.Source, outPath string, plan assocEditPlan, fsync bool) error {
	if len(src.Levels()) == 0 {
		return fmt.Errorf("source has no pyramid levels")
	}
	md := src.Metadata()
	tmp := osutil.TempPath(outPath, ".tmp")
	opts := cogwsiwriter.Options{
		BigTIFF:         cogwsiwriter.BigTIFFAuto,
		ToolsVersion:    Version,
		EmptyTileNoData: cogwsiEmptyNoData,
		Metadata: cogwsiwriter.Metadata{
			MPPX:                md.MPPX,
			MPPY:                md.MPPY,
			Magnification:       md.Magnification,
			ICCProfile:          md.ICCProfile,
			Make:                md.Make,
			Model:               md.Model,
			Software:            md.Software,
			AcquisitionDateTime: md.AcquisitionDateTime,
			SourceFormat:        src.Format(),
			SourceImageDesc:     fmt.Sprintf("wsitools/%s %s source=%s", Version, "associated-edit", src.Format()),
		},
		// Keep the source's tile order (wsitools#86).
		DefaultOrder: sourceTileOrder(src),
	}
	// A copy of an archive keeps its provenance (wsitools#216).
	if prov := reversibleProvenanceOf(src, ""); prov != "" {
		opts.Metadata.SourceImageDesc += " " + prov
	}
	w, err := createCOG(tmp, opts)
	if err != nil {
		return fmt.Errorf("create output: %w", err)
	}
	if err := writeCOGWSI(w, src, 0, plan, nil, nil, nil); err != nil {
		w.Abort()
		os.Remove(tmp)
		return err
	}
	if err := closeCOGWSI(w); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("finalize output: %w", err)
	}
	// src is no longer read; close it so the rename can replace the input
	// (--in-place) on Windows.
	return commitTemp(tmp, outPath, fsync, src.Close)
}

// runAssociatedRemoveForCOGWSI removes the typ associated image from a COG-WSI.
func runAssociatedRemoveForCOGWSI(typ, input, outPath string, fl removeFlags) error {
	src, err := source.Open(input)
	if err != nil {
		return err
	}
	defer src.Close()
	// Confirm the type is present (contract: removing an absent image is an error).
	found := false
	for _, a := range src.Associated() {
		if a.Type() == typ {
			found = true
		}
	}
	if !found {
		return fmt.Errorf("no %s image in slide", typ)
	}
	if err := rebuildCOGWSI(src, outPath, assocEditPlan{remove: typ}, fl.fsync); err != nil {
		return err
	}
	if !flagQuiet {
		fmt.Printf("wsitools: removed %s: %s -> %s\n", typ, input, outPath)
	}
	return nil
}

// runAssociatedReplaceForCOGWSI replaces (or adds) the typ associated image on a
// COG-WSI: decode the user's image, resize/encode it into an AssociatedSpec, and
// re-finalize the slide with that spec substituted/appended.
func runAssociatedReplaceForCOGWSI(typ, input, outPath string, fl replaceFlags) error {
	src, err := source.Open(input)
	if err != nil {
		return err
	}
	defer src.Close()

	var existing source.AssociatedImage
	for _, a := range src.Associated() {
		if a.Type() == typ {
			existing = a
		}
	}
	var img image.Image
	var tw, th int
	if fl.preImg != nil {
		img = decoderRGBToImage(fl.preImg)
		tw, th = fl.preImg.Width, fl.preImg.Height
	} else {
		img, err = decodeReplacementImage(fl.image)
		if err != nil {
			return err
		}
		tw, th, err = resolveTargetDims(typ, img, existing, existing != nil, fl.labelDims)
		if err != nil {
			return err
		}
	}
	bg, err := parseHexColor(fl.bgHex)
	if err != nil {
		return err
	}
	resize := fl.resize
	if resize == "" {
		resize = "fit"
	}
	spec, err := buildReplacementAssocSpec(img, replaceOpts{
		typ:         typ,
		compression: fl.compression,
		resize:      resize,
		bg:          bg,
		targetW:     tw,
		targetH:     th,
		force:       fl.force,
	})
	if err != nil {
		return err
	}
	if err := rebuildCOGWSI(src, outPath, assocEditPlan{replace: typ, spec: spec}, fl.fsync); err != nil {
		return err
	}
	if !flagQuiet {
		verb := "replaced"
		if existing == nil {
			verb = "added"
		}
		fmt.Printf("wsitools: %s %s: %s -> %s\n", verb, typ, input, outPath)
	}
	return nil
}
