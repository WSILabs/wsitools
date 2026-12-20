package main

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/spf13/cobra"
	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/tileorder"

	"github.com/wsilabs/wsitools/internal/derivedsource"
	"github.com/wsilabs/wsitools/internal/dicomwriter"
	"github.com/wsilabs/wsitools/internal/osutil"
	"github.com/wsilabs/wsitools/internal/source"
)

var cvDICOMLevel int

func init() {
	convertCmd.Flags().IntVar(&cvDICOMLevel, "level", 0, "emit only this pyramid level (--to dicom; omit for the full pyramid)")
}

// runConvertDICOM emits DICOM WSM VOLUME instance(s) from a DICOM or non-DICOM
// JPEG-baseline source. Without --level it emits the full pyramid (one instance
// per level) into the -o directory as level-<n>.dcm; with --level it emits one
// instance to the -o file.
func runConvertDICOM(cmd *cobra.Command, input string, start time.Time) error {
	if cvOutput == "" {
		return fmt.Errorf("-o/--output is required")
	}
	if _, err := os.Stat(input); err != nil {
		return fmt.Errorf("input %s: %w", input, err)
	}
	if !cvForce {
		if _, err := os.Stat(cvOutput); err == nil {
			return fmt.Errorf("output %s already exists (use --force)", cvOutput)
		}
	}
	src, slide, err := source.OpenWithSlide(input)
	if err != nil {
		if errors.Is(err, source.ErrUnsupportedFormat) {
			return fmt.Errorf("source format unsupported: %w", err)
		}
		return fmt.Errorf("open source: %w", err)
	}
	defer src.Close()

	// Re-encode routing. Two triggers force a re-tile/re-encode through the engine
	// (which owns the jpeg2000/htj2k DICOM frame encoders and can change tile size):
	//   * --tile-size differs from the source tiling, or
	//   * --codec selects a non-JPEG DICOM transfer syntax (jpeg2000 / htj2k).
	// A plain --codec jpeg stays on the 1:1 derivedsource re-encode (preserves the
	// source tiling); absent --codec is a verbatim frame-copy. The capability gate
	// (validateCodec) has already rejected any codec outside {jpeg,jpeg2000,htj2k}.
	srcL0 := source.WritePlane(slide).Levels[0]
	retileForTileSize := cvTileSize > 0 && cvTileSize != srcL0.TileSize.W
	engineCodec := cvCodec == "jpeg2000" || cvCodec == "htj2k"
	if retileForTileSize || engineCodec {
		if cmd.Flags().Changed("level") {
			return fmt.Errorf("--to dicom with --codec jpeg2000|htj2k or a differing --tile-size emits the full pyramid via the engine; --level is not supported there — omit --level")
		}
		codecName := cvCodec
		if codecName == "" {
			codecName = "jpeg"
		}
		quality, qerr := dicomReencodeQuality()
		if qerr != nil {
			return qerr
		}
		workers := cvWorkers
		if workers == 0 {
			workers = runtime.NumCPU()
		}
		slog.Warn("re-encoding pyramid via engine (lossy) for --to dicom", "codec", codecName, "quality", quality, "tile", cvTileSize)
		md := src.Metadata()
		assoc := src.Associated()
		if cvNoAssociated {
			assoc = nil
		}
		srcRegion := wsireader.Region{Origin: wsireader.Point{X: 0, Y: 0}, Size: srcL0.Size}
		return runDICOMEngine(cmd.Context(), slide, srcRegion, wsireader.Size{W: srcL0.Size.W, H: srcL0.Size.H},
			codecName, quality, workers, src.Format(), md, assoc,
			dicomwriter.Options{Associated: !cvNoAssociated, L0ImageType: []string{"DERIVED", "PRIMARY", "VOLUME", "NONE"}, Identity: dicomIdentity(md, input), TileOrder: dicomTileOrder(cvTileOrder)},
			cvOutput, cvForce)
	}

	// --codec jpeg: 1:1 re-encode to JPEG-baseline preserving source tiling.
	// Absent --codec: verbatim frame-copy (a source whose tiles are not a DICOM
	// transfer syntax is rejected by the writer — no silent codec assumptions).
	emit := src
	if cvCodec == "jpeg" {
		quality, qerr := dicomReencodeQuality()
		if qerr != nil {
			return qerr
		}
		workers := cvWorkers
		if workers == 0 {
			workers = runtime.NumCPU()
		}
		slog.Warn("re-encoding pyramid to JPEG-baseline (lossy) for --to dicom --codec jpeg",
			"quality", quality)
		// Honor the source's JPEG chroma subsampling (no-op for a non-JPEG source).
		emit = derivedsource.TranscodeToJPEG(src, quality, workers, sourceJPEGSubsampling(slide))
	}

	opts := dicomwriter.Options{Identity: dicomIdentity(src.Metadata(), input), TileOrder: dicomTileOrder(cvTileOrder)}
	if cvPyramid == source.AllPyramids {
		// --pyramid all: every pyramid, each with every focal plane, in one
		// series.
		pyrs, err := dicomSeriesPyramids(src, slide)
		if err != nil {
			return err
		}
		opts.Associated = !cvNoAssociated
		return writeDICOMSeries(pyrs, opts, start)
	}
	if cvZ == source.AllZ {
		// --z all: every focal plane of the pyramid, as one Z-stack.
		planes, spacing, err := source.FocalPlaneViews(src, cvPyramid)
		if err != nil {
			return err
		}
		opts.FocalPlanes, opts.FocalPlaneSpacingMicrons = planes, spacing
	}
	if cmd.Flags().Changed("level") {
		return writeDICOMSingle(emit, opts, start)
	}
	opts.Associated = !cvNoAssociated
	return writeDICOMPyramid(emit, opts, start)
}

// checkAllZ refuses --z all and --pyramid all where convert can't write
// them: any target but DICOM, and, for DICOM, any route but a verbatim
// frame copy (a re-encode, a resize or crop, a tile order other than
// row-major, which TILED_SPARSE would need). --pyramid all writes every
// focal plane, so it takes no --z but all, and no --level.
func checkAllZ(cmd *cobra.Command) error {
	flag := ""
	switch {
	case cvPyramid == source.AllPyramids:
		flag = "--pyramid all"
		if cmd.Flags().Changed("z") && cvZ != source.AllZ {
			return fmt.Errorf("--pyramid all writes every focal plane of every pyramid; drop --z %d", cvZ)
		}
		if cmd.Flags().Changed("level") {
			return fmt.Errorf("--pyramid all writes every pyramid's full pyramid; drop --level")
		}
	case cvZ == source.AllZ:
		flag = "--z all"
	default:
		return nil
	}
	if cvTo != "dicom" {
		return fmt.Errorf("%s: only --to dicom writes several planes; --to %s holds one", flag, cvTo)
	}
	for _, f := range []string{"codec", "quality", "tile-size", "factor", "target-mag", "lossless"} {
		if cmd.Flags().Changed(f) {
			return fmt.Errorf("%s copies every plane's frames verbatim; it can't be combined with --%s yet", flag, f)
		}
	}
	if rectFlagsSet(cmd) {
		return fmt.Errorf("%s copies every plane's frames verbatim; it can't be combined with --rect yet", flag)
	}
	if o := dicomTileOrder(cvTileOrder); o != nil && o != tileorder.RowMajor {
		return fmt.Errorf("%s: a DICOM Z-stack is TILED_FULL, whose frames are row-major; drop --tile-order %s", flag, cvTileOrder)
	}
	return nil
}

// dicomSeriesPyramids opens every pyramid of slide, each with every focal
// plane, for --pyramid all. A DICOM series holds at most two pyramids, an
// extended-depth-of-field image and one other of the same size (the way
// 3DHISTECH stores a Z-stack, and the way readers tell them apart), so a
// slide with more, or two that a reader couldn't separate, is refused.
func dicomSeriesPyramids(src source.Source, slide *wsireader.Slide) ([]dicomwriter.Pyramid, error) {
	ps := slide.Pyramids()
	if len(ps) > 2 {
		return nil, fmt.Errorf("--pyramid all: the slide has %d pyramids; a DICOM series holds at most two (an extended-depth-of-field image and a Z-stack), so write them one --pyramid at a time", len(ps))
	}
	if len(ps) == 2 {
		if ps[0].ExtendedDepthOfField == ps[1].ExtendedDepthOfField || ps[0].Size() != ps[1].Size() {
			return nil, fmt.Errorf("--pyramid all: a DICOM series holds two pyramids only as an extended-depth-of-field image and a Z-stack of the same size; write them one --pyramid at a time")
		}
	}
	var out []dicomwriter.Pyramid
	for _, p := range ps {
		planes, spacing, err := source.FocalPlaneViews(src, p.Index)
		if err != nil {
			return nil, err
		}
		pyr := dicomwriter.Pyramid{Src: planes[p.NominalFocalPlane]}
		if len(planes) > 1 {
			pyr.FocalPlanes, pyr.FocalPlaneSpacingMicrons = planes, spacing
		}
		out = append(out, pyr)
	}
	return out, nil
}

// writeDICOMSeries writes pyrs into cvOutput (a directory) as one series.
func writeDICOMSeries(pyrs []dicomwriter.Pyramid, opts dicomwriter.Options, start time.Time) error {
	if err := emitDICOMDir(cvOutput, cvForce, func(newWriter func(string) (io.WriteCloser, error)) error {
		if err := dicomwriter.WriteSeries(pyrs, opts, newWriter); err != nil {
			return fmt.Errorf("write DICOM series: %w", err)
		}
		return nil
	}); err != nil {
		return err
	}
	reportDICOMDir(start)
	return nil
}

// dicomReencodeQuality parses the --quality flag (default 90) for the
// --to dicom --codec jpeg re-encode path.
func dicomReencodeQuality() (int, error) {
	quality := 90
	if cvQuality != "" {
		if _, err := fmt.Sscanf(cvQuality, "%d", &quality); err != nil {
			return 0, fmt.Errorf("--quality %q: must be an integer 1..100", cvQuality)
		}
	}
	if quality < 1 || quality > 100 {
		return 0, fmt.Errorf("--quality must be 1..100")
	}
	return quality, nil
}

// writeDICOMSingle emits one WSM instance for cvDICOMLevel to the cvOutput file.
func writeDICOMSingle(src source.Source, opts dicomwriter.Options, start time.Time) error {
	f, err := os.Create(cvOutput)
	if err != nil {
		return fmt.Errorf("create %s: %w", cvOutput, err)
	}
	if err := dicomwriter.WriteVolumeInstance(f, src, cvDICOMLevel, opts); err != nil {
		f.Close()
		_ = os.Remove(cvOutput)
		return fmt.Errorf("write DICOM instance: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", cvOutput, err)
	}
	if stat, _ := os.Stat(cvOutput); stat != nil {
		slog.Info("convert complete",
			"output", cvOutput, "size", formatBytes(stat.Size()),
			"level", cvDICOMLevel, "elapsed", time.Since(start).Round(time.Millisecond))
		infof("wrote %s (%s, %s)\n", cvOutput, formatBytes(stat.Size()), time.Since(start).Round(time.Millisecond))
	}
	return nil
}

// dicomTileOrder resolves a --tile-order name for the DICOM writer, which
// writes TILED_SPARSE for any order but row-major (wsitools#93). The name was
// validated by checkTileOrderForTarget; an unknown one gives nil (row-major).
func dicomTileOrder(name string) tileorder.OrderStrategy {
	o, err := tileorder.ByName(name)
	if err != nil {
		return nil
	}
	return o
}

// emitDICOM writes a full DICOM-WSM pyramid for src into outDir (one
// level-<n>.dcm per instance, plus associated images). It writes into a temp
// sibling dir and renames into place so a failed run never leaves a partial
// pyramid. Shared by writeDICOMPyramid (convert --to dicom) and the
// downsample/crop DICOM emitters.
func emitDICOM(src source.Source, opts dicomwriter.Options, outDir string, force bool) error {
	return emitDICOMDir(outDir, force, func(newWriter func(string) (io.WriteCloser, error)) error {
		if err := dicomwriter.WritePyramid(src, opts, newWriter); err != nil {
			return fmt.Errorf("write DICOM pyramid: %w", err)
		}
		return nil
	})
}

// emitDICOMDir runs write with a writer factory that creates <name>.dcm in
// a temp sibling of outDir, then renames the temp dir into place, so a
// failed run never leaves a partial output.
func emitDICOMDir(outDir string, force bool, write func(newWriter func(string) (io.WriteCloser, error)) error) error {
	parent := filepath.Dir(outDir)
	tmp, err := os.MkdirTemp(parent, ".wsitools-dcm-*")
	if err != nil {
		return fmt.Errorf("create temp dir: %w", err)
	}
	factory := func(name string) (io.WriteCloser, error) {
		return os.Create(filepath.Join(tmp, name+".dcm"))
	}
	if err := write(factory); err != nil {
		_ = os.RemoveAll(tmp)
		return err
	}
	if force {
		if err := os.RemoveAll(outDir); err != nil {
			_ = os.RemoveAll(tmp)
			return fmt.Errorf("remove existing %s: %w", outDir, err)
		}
	}
	if err := osutil.Rename(tmp, outDir); err != nil {
		_ = os.RemoveAll(tmp)
		return fmt.Errorf("finalize %s: %w", outDir, err)
	}
	return nil
}

// writeDICOMPyramid emits the full pyramid into cvOutput (a directory) as
// level-<n>.dcm. It writes into a temp sibling dir and renames into place so a
// failed run never leaves a partial pyramid.
func writeDICOMPyramid(src source.Source, opts dicomwriter.Options, start time.Time) error {
	if err := emitDICOM(src, opts, cvOutput, cvForce); err != nil {
		return err
	}
	reportDICOMDir(start)
	return nil
}

// reportDICOMDir logs and prints what convert wrote into cvOutput.
func reportDICOMDir(start time.Time) {
	entries, _ := os.ReadDir(cvOutput)
	n := 0
	var total int64
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".dcm" {
			n++
			if info, err := e.Info(); err == nil {
				total += info.Size()
			}
		}
	}
	slog.Info("convert complete",
		"output", cvOutput, "instances", n, "size", formatBytes(total),
		"elapsed", time.Since(start).Round(time.Millisecond))
	infof("wrote %s (%d instances, %s, %s)\n", cvOutput, n, formatBytes(total), time.Since(start).Round(time.Millisecond))
}
