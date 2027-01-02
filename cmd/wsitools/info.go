package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/wsilabs/wsitools/cmd/wsitools/quality"
	_ "github.com/wsilabs/wsitools/cmd/wsitools/quality/all"
	"github.com/wsilabs/wsitools/internal/cliout"
	"github.com/wsilabs/wsitools/internal/dicomedit"
	"github.com/wsilabs/wsitools/internal/source"

	"github.com/wsilabs/wsireader"
	otdecoder "github.com/wsilabs/wsireader/decoder"
)

var (
	infoJSON       *bool
	infoProperties bool
)

var infoCmd = &cobra.Command{
	Use:   "info <file>",
	Short: "Print slide summary (format, levels, metadata, associated images)",
	Long: `Print a summary of a whole-slide image: file size, format,
scanner metadata (make/model/serial/software/writer/datetime/MPP/
magnification/ICC-profile presence),
pyramids, channels and focal planes (shown when a slide has more than one
pyramid, channel or focal plane: fluorescence and Z-stacks), pyramid levels
(dimensions + tile size + compression + a per-level quality summary, incl.
the effective/decoded colorspace), and associated images
(label/macro/thumbnail/overview).

Use --json to emit machine-readable JSON instead of human-readable text.
Use --properties to list the reader's full vendor/provenance property bag
(aperio.*, wsi-tools.*, …) in text mode; --json always includes it.`,
	Args: cobra.ExactArgs(1),
	RunE: runInfo,
}

func init() {
	infoJSON = cliout.RegisterJSONFlag(infoCmd)
	infoCmd.Flags().BoolVar(&infoProperties, "properties", false,
		"list all vendor/provenance properties in text output (--json always includes them)")
	rootCmd.AddCommand(infoCmd)
}

type infoLevel struct {
	Index       int    `json:"index"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	TileWidth   int    `json:"tile_width"`
	TileHeight  int    `json:"tile_height"`
	Compression string `json:"compression"`
	// Reversible marks a reversible JPEG XL archive's level (--reversible):
	// its tiles rebuild the JPEGs they were recompressed from.
	Reversible bool          `json:"reversible,omitempty"`
	Quality    *quality.Info `json:"quality,omitempty"`
	// TileOrder is the order the level's tile data is stored in, measured
	// from the tile offsets (wsitools#86): a tileorder name, "unordered"
	// when no known order fits, or "" when the reader builds the tiles
	// (NDPI, one-frame OME-TIFF) so there are no stored tiles to order.
	TileOrder string `json:"tile_order,omitempty"`
	// Tiles is the level's grid cell count. StoredTiles and StoredBytes are
	// the distinct tiles the file stores for the level and their bytes (a
	// tile several cells share counts once), EmptyTiles the cells the file
	// stores no data for (left empty, or, as Philips does, left out for the
	// reader to fill with background); all read from the tile table,
	// without decoding. StoredTiles and StoredBytes are absent when the
	// reader builds every tile (NDPI, one-frame OME-TIFF), so there are no
	// stored tiles to count.
	Tiles       int    `json:"tiles"`
	StoredTiles *int   `json:"stored_tiles,omitempty"`
	StoredBytes *int64 `json:"stored_bytes,omitempty"`
	EmptyTiles  int    `json:"empty_tiles,omitempty"`
}

type infoAssoc struct {
	Type        string `json:"type"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	Compression string `json:"compression"`
}

type infoMetadata struct {
	Make            string            `json:"make"`
	Model           string            `json:"model"`
	SerialNumber    string            `json:"serial_number,omitempty"`
	Software        string            `json:"software"`
	Writer          string            `json:"writer,omitempty"`
	DateTime        string            `json:"datetime"`
	MPP             float64           `json:"mpp"`
	MPPX            float64           `json:"mpp_x"`
	MPPY            float64           `json:"mpp_y"`
	Magnification   float64           `json:"magnification"`
	ICCProfileBytes int               `json:"icc_profile_bytes,omitempty"`
	Properties      map[string]string `json:"properties,omitempty"`
	// Sparsified is the provenance `wsitools sparsify` recorded, when the
	// slide is its output.
	Sparsified string `json:"sparsified,omitempty"`
	// Depyramidized is the provenance `wsitools depyramidize` recorded:
	// the dropped levels' geometry, codec and quality.
	Depyramidized string `json:"depyramidized,omitempty"`
	// Pyramidized is the provenance `wsitools pyramidize` recorded: where
	// its rebuilt levels came from and their geometry, codec and quality.
	Pyramidized string `json:"pyramidized,omitempty"`
	// ReversibleArchive is the provenance a reversible JPEG XL archive
	// recorded (transcode --codec jpegxl --reversible).
	ReversibleArchive string `json:"reversible_archive,omitempty"`
}

type infoResult struct {
	Path      string `json:"path"`
	SizeBytes int64  `json:"size_bytes"`
	Format    string `json:"format"`
	// Stitched is whether the slide's tiles overlap (a Ventana BIF, an
	// MRXS, a Leica SCN of several regions): a stitched scan, composited
	// when read, so its tiles can't be copied verbatim (crop --lossless
	// refuses it; wsitools#279).
	Stitched bool         `json:"stitched,omitempty"`
	Metadata infoMetadata `json:"metadata"`
	Levels   []infoLevel  `json:"levels"`
	// Pyramids lists every pyramid with its channels and focal planes, for
	// every format. Levels describes the default plane: pyramid 0, channel
	// 0, at its nominal focal plane.
	Pyramids   []infoPyramid `json:"pyramids"`
	Associated []infoAssoc   `json:"associated_images"`
}

// slideSize is the bytes a slide takes on disk: for a DICOM series, its
// files', whether path names the series directory or one instance
// (wsitools#141); otherwise the file's size.
func slideSize(path, format string, stat os.FileInfo) int64 {
	if format == "dicom" {
		if files, err := dicomedit.SeriesFiles(path); err == nil && len(files) > 0 {
			var n int64
			for _, f := range files {
				if fi, err := os.Stat(f); err == nil {
					n += fi.Size()
				}
			}
			return n
		}
	}
	return stat.Size()
}

func runInfo(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	path := args[0]

	stat, err := os.Stat(path)
	if err != nil {
		return source.OpenFailed(path, err)
	}

	src, slide, err := source.OpenAnyWithSlide(path)
	if err != nil {
		return err
	}
	defer src.Close()

	md := src.Metadata()
	result := infoResult{
		Path:      path,
		SizeBytes: slideSize(path, src.Format(), stat),
		Format:    src.Format(),
		Metadata: infoMetadata{
			Make:              md.Make,
			Model:             md.Model,
			SerialNumber:      md.SerialNumber,
			Software:          md.Software,
			Writer:            md.Writer,
			MPP:               md.MPP,
			MPPX:              md.MPPX,
			MPPY:              md.MPPY,
			Magnification:     md.Magnification,
			ICCProfileBytes:   len(md.ICCProfile),
			Properties:        md.Properties,
			Sparsified:        sparsifiedOf(src, path),
			Depyramidized:     provenanceOf(src, path, "depyramidize"),
			Pyramidized:       provenanceOf(src, path, "pyramidize"),
			ReversibleArchive: reversibleProvenanceOf(src, path),
		},
	}
	if !md.AcquisitionDateTime.IsZero() {
		result.Metadata.DateTime = md.AcquisitionDateTime.Format(time.RFC3339)
	}
	slideLevels := slide.Default().Levels
	for i, lvl := range src.Levels() {
		order := ""
		st := levelStorage{tiles: lvl.Grid().X * lvl.Grid().Y}
		compression, reversible := lvl.Compression().String(), false
		var qual *quality.Info
		if i < len(slideLevels) {
			order = measuredTileOrder(cmd.Context(), &slideLevels[i])
			st = measureLevelStorage(cmd.Context(), &slideLevels[i])
			if levelReversible(&slideLevels[i]) {
				// Named so even where the format's reader has no JPEG XL.
				compression, reversible = source.CompressionJPEGXL.String(), true
				qual = inspectReversibleLevel(&slideLevels[i])
			}
		}
		if !reversible {
			qual = inspectLevel(lvl)
		}
		if lvl.Overlapping() {
			result.Stitched = true
		}
		result.Levels = append(result.Levels, infoLevel{
			Index:       lvl.Index(),
			Width:       lvl.Size().X,
			Height:      lvl.Size().Y,
			TileWidth:   lvl.TileSize().X,
			TileHeight:  lvl.TileSize().Y,
			Compression: compression,
			Reversible:  reversible,
			Quality:     qual,
			TileOrder:   order,
			Tiles:       st.tiles,
			StoredTiles: st.stored,
			StoredBytes: st.bytes,
			EmptyTiles:  st.empty,
		})
	}
	result.Pyramids = infoPyramids(slide)
	for _, a := range src.Associated() {
		result.Associated = append(result.Associated, infoAssoc{
			Type:        a.Type(),
			Width:       a.Size().X,
			Height:      a.Size().Y,
			Compression: a.Compression().String(),
		})
	}

	return cliout.Render(*infoJSON, cmd.OutOrStdout(),
		func(w io.Writer) error { return renderInfoText(w, &result) },
		result)
}

func renderInfoText(w io.Writer, r *infoResult) error {
	fmt.Fprintf(w, "File:    %s (%s)\n", r.Path, formatBytes(r.SizeBytes))
	fmt.Fprintf(w, "Format:  %s\n", r.Format)
	if r.Metadata.Make != "" {
		fmt.Fprintf(w, "Make:    %s\n", r.Metadata.Make)
	}
	if r.Metadata.Model != "" {
		fmt.Fprintf(w, "Model:   %s\n", r.Metadata.Model)
	}
	if r.Metadata.SerialNumber != "" {
		fmt.Fprintf(w, "Serial:  %s\n", r.Metadata.SerialNumber)
	}
	if r.Metadata.Software != "" {
		fmt.Fprintf(w, "Software: %s\n", r.Metadata.Software)
	}
	// Writer (who wrote this file) is shown only when it differs from Software
	// (the scanner/acquisition software) — i.e. for transcoded/wsitools output,
	// where Software is preserved from the source but the file was rewritten.
	if r.Metadata.Writer != "" && r.Metadata.Writer != r.Metadata.Software {
		fmt.Fprintf(w, "Writer:  %s\n", r.Metadata.Writer)
	}
	if r.Metadata.DateTime != "" {
		fmt.Fprintf(w, "DateTime: %s\n", r.Metadata.DateTime)
	}
	if r.Metadata.Sparsified != "" {
		fmt.Fprintf(w, "Sparsified: %s\n", r.Metadata.Sparsified)
	}
	if r.Metadata.Depyramidized != "" {
		fmt.Fprintf(w, "Depyramidized: %s\n", r.Metadata.Depyramidized)
	}
	if r.Metadata.Pyramidized != "" {
		fmt.Fprintf(w, "Pyramidized: %s\n", r.Metadata.Pyramidized)
	}
	if r.Metadata.ReversibleArchive != "" {
		fmt.Fprintf(w, "Reversible archive: %s\n", r.Metadata.ReversibleArchive)
	}
	// MPP/Magnification == 0 means "unknown/unset" per source.Metadata; omit
	// from human text. JSON always serializes the raw value for scripting.
	if r.Metadata.MPPX > 0 && r.Metadata.MPPX == r.Metadata.MPPY {
		fmt.Fprintf(w, "MPP:     %g\n", r.Metadata.MPPX)
	} else if r.Metadata.MPPX > 0 || r.Metadata.MPPY > 0 {
		fmt.Fprintf(w, "MPP:     %g × %g (x,y)\n", r.Metadata.MPPX, r.Metadata.MPPY)
	}
	if r.Metadata.Magnification > 0 {
		fmt.Fprintf(w, "Magnification: %gx\n", r.Metadata.Magnification)
	}
	if r.Metadata.ICCProfileBytes > 0 {
		fmt.Fprintf(w, "ICC:     present (%s)\n", formatBytes(int64(r.Metadata.ICCProfileBytes)))
	}
	// Properties: a count by default (keeps the summary compact), the full sorted
	// list under --properties. --json always carries the map.
	if n := len(r.Metadata.Properties); n > 0 {
		if infoProperties {
			fmt.Fprintf(w, "Properties (%d):\n", n)
			keys := make([]string, 0, n)
			for k := range r.Metadata.Properties {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				fmt.Fprintf(w, "  %s = %s\n", k, r.Metadata.Properties[k])
			}
		} else {
			fmt.Fprintf(w, "Properties: %d (use --properties to list)\n", n)
		}
	}

	if r.Stitched {
		fmt.Fprintln(w, "Stitched: yes (its tiles overlap, so they're composited when read and can't be copied verbatim)")
	}

	renderInfoPyramids(w, r.Pyramids)
	if len(r.Levels) > 0 {
		fmt.Fprintln(w)
		if len(r.Pyramids) > 0 && !plainBrightfield(r.Pyramids) {
			fmt.Fprintf(w, "Levels (P0 C0 Z%d):\n", r.Pyramids[0].NominalFocalPlane)
		} else {
			fmt.Fprintln(w, "Levels:")
		}
		for _, lvl := range r.Levels {
			comp := lvl.Compression
			if lvl.Reversible {
				comp += " (reversible)"
			}
			fmt.Fprintf(w, "  L%d  %d × %d   tile %d×%d   %s",
				lvl.Index, lvl.Width, lvl.Height,
				lvl.TileWidth, lvl.TileHeight, comp)
			if lvl.Quality != nil {
				fmt.Fprintf(w, "  %s", formatQuality(lvl.Quality))
			}
			if lvl.TileOrder != "" {
				fmt.Fprintf(w, "  order %s", lvl.TileOrder)
			}
			if lvl.StoredBytes != nil && lvl.StoredTiles != nil {
				fmt.Fprintf(w, "  %s in %s", formatBytes(*lvl.StoredBytes), plural(*lvl.StoredTiles, "tile"))
				var notes []string
				if lvl.EmptyTiles > 0 {
					notes = append(notes, fmt.Sprintf("%d empty", lvl.EmptyTiles))
				}
				if extra := lvl.Tiles - lvl.EmptyTiles - *lvl.StoredTiles; extra > 0 {
					notes = append(notes, fmt.Sprintf("%d cells reuse a stored tile", extra))
				}
				if len(notes) > 0 {
					fmt.Fprintf(w, " (%s)", strings.Join(notes, ", "))
				}
			}
			fmt.Fprintln(w)
		}
	}
	if len(r.Associated) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "Associated images:")
		for _, a := range r.Associated {
			fmt.Fprintf(w, "  %-10s %d × %d    %s\n",
				a.Type, a.Width, a.Height, a.Compression)
		}
	}
	return nil
}

// measuredTileOrder names the order lvl's tile data is stored in (see
// infoLevel.TileOrder). Errors yield "": info still reports the level.
// levelStorage is what a level's tile table says it stores (infoLevel).
type levelStorage struct {
	tiles  int
	stored *int
	bytes  *int64
	empty  int
}

// measureLevelStorage counts lvl's cells, its distinct stored tiles and
// their bytes, and its empty cells, from wsireader's tile locations. A cell
// wsireader reports as not stored counts as empty when the level stores
// other tiles (Philips leaves background tiles out); stored and bytes are
// nil when the level stores none (the reader builds every tile) or a tile
// can't be located.
func measureLevelStorage(ctx context.Context, lvl *wsireader.Level) levelStorage {
	st := levelStorage{tiles: lvl.Grid.W * lvl.Grid.H}
	seen := map[wsireader.TileLocation]struct{}{}
	var bytes int64
	empty := 0
	for _, r := range lvl.TileLocations(ctx) {
		switch {
		case errors.Is(r.Err, wsireader.ErrSparseTile), errors.Is(r.Err, wsireader.ErrTileNotStored):
			empty++
		case r.Err != nil:
			return st
		default:
			if _, ok := seen[r.Location]; !ok {
				seen[r.Location] = struct{}{}
				bytes += r.Location.Length
			}
		}
	}
	n := len(seen)
	if n == 0 {
		return st
	}
	st.stored, st.bytes, st.empty = &n, &bytes, empty
	return st
}

func measuredTileOrder(ctx context.Context, lvl *wsireader.Level) string {
	o, err := lvl.TileOrder(ctx)
	switch {
	case err != nil || o.Stored == 0:
		return ""
	case o.Strategy == nil:
		return "unordered"
	}
	return o.Strategy.Name()
}

// sourceToOpentileCompression maps source.Compression to the equivalent
// wsireader.Compression used as the registry key in the quality package.
func sourceToOpentileCompression(c source.Compression) wsireader.Compression {
	switch c {
	case source.CompressionJPEG:
		return wsireader.CompressionJPEG
	case source.CompressionJPEG2000:
		return wsireader.CompressionJP2K
	case source.CompressionLZW:
		return wsireader.CompressionLZW
	case source.CompressionDeflate:
		return wsireader.CompressionDeflate
	case source.CompressionNone:
		return wsireader.CompressionNone
	case source.CompressionAVIF:
		return wsireader.CompressionAVIF
	case source.CompressionWebP:
		return wsireader.CompressionWebP
	case source.CompressionJPEGXL:
		return wsireader.CompressionJPEGXL
	case source.CompressionHTJ2K:
		return wsireader.CompressionHTJ2K
	}
	return wsireader.CompressionUnknown
}

// inspectLevel reads a representative tile from the given level and
// runs the registered quality inspector for the level's codec.
// Returns a fallback Info (codec name + lossless flag) if no inspector
// is registered, or nil if the tile read or inspection fails in an
// unexpected way.
func inspectLevel(lvl source.Level) *quality.Info {
	oc := sourceToOpentileCompression(lvl.Compression())
	insp, ok := quality.For(oc)
	if !ok {
		// Fallback: codec name + lossless flag for known-lossless codecs.
		fallback := quality.Info{
			Codec:    lvl.Compression().String(),
			Lossless: isLosslessCompression(lvl.Compression()),
		}
		return &fallback
	}
	maxSize := lvl.TileMaxSize()
	if maxSize <= 0 {
		return nil
	}
	buf := make([]byte, maxSize)
	n, err := lvl.TileInto(0, 0, buf)
	if err != nil || n == 0 {
		return nil
	}
	info, err := insp.Inspect(buf[:n])
	if err != nil {
		return nil
	}
	enrichFromCodestream(&info, oc, buf[:n])
	return &info
}

// decoderNameFor maps a codec to the opentile decoder-registry name for the
// codecs that expose a CodestreamInspector (jpeg, jpeg2000, htj2k, jpegxl).
// Returns "" for codecs with no header-only colorspace signal.
func decoderNameFor(oc wsireader.Compression) string {
	switch oc {
	case wsireader.CompressionJPEG:
		return "jpeg"
	case wsireader.CompressionJP2K:
		return "jpeg2000"
	case wsireader.CompressionHTJ2K:
		return "htj2k"
	case wsireader.CompressionJPEGXL:
		return "jpegxl"
	}
	return ""
}

// enrichFromCodestream inspects the tile's codestream header (for codecs that
// expose one — jpeg / jpeg2000 / htj2k / jpegxl) and fills in header-only facts
// about what the tile actually contains: the effective (decoded) colorspace, the
// bit depth, and — only when the per-codec inspector didn't already set it —
// the chroma subsampling. The effective colorspace reports "RGB" for an MCT
// (ICT/RCT) JPEG 2000 codestream (the transform is inverted on decode), via the
// shared effectiveColorspace helper that validate's #44 check uses. No-op when
// the codec has no CodestreamInspector or the header can't be parsed.
func enrichFromCodestream(info *quality.Info, oc wsireader.Compression, tileBytes []byte) {
	name := decoderNameFor(oc)
	if name == "" {
		return
	}
	fac, ok := otdecoder.Get(name)
	if !ok {
		return
	}
	insp, ok := fac.(otdecoder.CodestreamInspector)
	if !ok {
		return
	}
	ci, err := insp.Inspect(tileBytes)
	if err != nil {
		return
	}
	info.Colorspace = effectiveColorspace(ci.ColorEncoding)
	if ci.BitDepth > 0 {
		info.BitDepth = ci.BitDepth
	}
	// The JPEG inspector derives chroma from the SOF/DQT path already; only
	// gap-fill for the codestream codecs (JP2K / HTJ2K / JXL) whose per-codec
	// inspectors don't, reading it from the SIZ.
	if info.ChromaSubsampling == "" {
		info.ChromaSubsampling = chromaString(ci.ChromaSubsampling)
	}
}

// chromaString renders a codec-domain chroma subsampling as the conventional
// J:a:b notation, or "" for grayscale (no chroma) / unknown — so info shows a
// subsampling ratio only when there's a meaningful one.
func chromaString(cs otdecoder.ChromaSubsampling) string {
	switch cs {
	case otdecoder.Subsampling444, otdecoder.Subsampling422, otdecoder.Subsampling420,
		otdecoder.Subsampling440, otdecoder.Subsampling411:
		return cs.String()
	}
	return ""
}

func isLosslessCompression(c source.Compression) bool {
	switch c {
	case source.CompressionNone, source.CompressionLZW, source.CompressionDeflate:
		return true
	}
	return false
}

func formatQuality(q *quality.Info) string {
	var body string
	switch {
	case q.Lossless && q.LayerCount > 0:
		body = fmt.Sprintf("lossless, %d layers", q.LayerCount)
	case q.Lossless:
		body = "lossless"
	case q.LayerCount > 0:
		body = fmt.Sprintf("lossy, %d layers", q.LayerCount)
	case q.QualityEstimate > 0:
		body = fmt.Sprintf("Q≈%d", q.QualityEstimate)
	default:
		body = q.Codec
	}
	// Group the header-only codestream facts (effective colorspace, bit depth,
	// chroma subsampling) as a prefix, separated from the quality/layer body by
	// a double space: e.g. "RGB 8-bit 4:2:0  Q≈93" or "RGB 8-bit  lossy, 1 layers".
	var facts []string
	if q.Colorspace != "" {
		facts = append(facts, q.Colorspace)
	}
	if q.BitDepth > 0 {
		facts = append(facts, fmt.Sprintf("%d-bit", q.BitDepth))
	}
	if q.ChromaSubsampling != "" {
		facts = append(facts, q.ChromaSubsampling)
	}
	if len(facts) > 0 {
		return strings.Join(facts, " ") + "  " + body
	}
	return body
}
