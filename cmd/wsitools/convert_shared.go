package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/wsilabs/wsireader"
	otdecoder "github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/tileorder"
	"github.com/wsilabs/wsitools/cmd/wsitools/quality"
	qualityjpeg "github.com/wsilabs/wsitools/cmd/wsitools/quality/jpeg"
	"github.com/wsilabs/wsitools/internal/codec"
	"github.com/wsilabs/wsitools/internal/source"
)

// assertRGB8Source rejects a source whose base image isn't 8-bit with 1
// (grayscale) or 3 (RGB) samples/pixel, so a transform errors clearly instead of
// silently mis-tagging it (every writer hardcodes 8-bit RGB, and the verbatim
// tile-copy path would emit the source's real >8-bit / multichannel tiles under
// an 8-bit-RGB header). A non-TIFF source (DICOM / IFE — no IFD to read, and
// opentile normalizes their decode to 8-bit RGB) or an unreadable IFD is skipped.
func assertRGB8Source(input string) error {
	recs, err := source.WalkIFDs(input)
	if err != nil || len(recs) == 0 {
		return nil
	}
	l0 := recs[0] // first top-level IFD = the base image for TIFF-family WSI
	if l0.BitsPerSample != 0 && l0.BitsPerSample != 8 {
		return fmt.Errorf("source is %d-bit (BitsPerSample=%d); wsitools transforms support only 8-bit sources — 16-bit / high-depth WSI is not yet supported", l0.BitsPerSample, l0.BitsPerSample)
	}
	if l0.SamplesPerPixel != 0 && l0.SamplesPerPixel != 1 && l0.SamplesPerPixel != 3 {
		return fmt.Errorf("source has %d samples/pixel; wsitools transforms support 1 (grayscale) or 3 (RGB) — %d-channel sources are not yet supported", l0.SamplesPerPixel, l0.SamplesPerPixel)
	}
	return nil
}

// engineYCbCrSubSampling returns the YCbCrSubSampling(530) tag value [h,v] that
// matches what the engine re-encode will produce for `slide`: the source's own
// subsampling for JPEG output (which buildEnginePyramid injects into the
// encoder). nil for non-JPEG output (RGB tiles carry no such tag). Lets the
// crop/downsample/--factor streamwriters emit a tag that agrees with the encoded
// tiles, instead of leaving it absent (defaulting to 4:2:0) so readers must
// auto-correct from the JPEG SOF and log a warning.
func engineYCbCrSubSampling(fac codec.EncoderFactory, knobs map[string]string, slide *wsireader.Slide) []uint16 {
	if fac.Name() != "jpeg" {
		return nil
	}
	if sub, ok := encoderChromaSubsampling(fac, withSourceSubsampling(knobs, fac.Name(), slide)); ok {
		return sub
	}
	return nil
}

// sourceQualityEstimate returns the estimated quality (0–100) of the source L0's
// tiles, or 0 if unknown (lossless source, no inspector, or unreadable). Used to
// let a re-encode honor a source whose quality exceeds our default.
func sourceQualityEstimate(slide *wsireader.Slide) int {
	lvls := source.WritePlane(slide).Levels
	if len(lvls) == 0 {
		return 0
	}
	l0 := lvls[0]
	insp, ok := quality.For(l0.Compression)
	if !ok {
		return 0
	}
	b, err := l0.Tile(0, 0)
	if err != nil {
		return 0
	}
	info, err := insp.Inspect(b)
	if err != nil {
		return 0
	}
	return info.QualityEstimate
}

// sourceQualityEstimateFor opens input just to estimate its L0 quality (for the
// downsample / --factor paths, which don't hold the slide when resolving knobs).
func sourceQualityEstimateFor(input string) int {
	sl, err := wsireader.OpenFile(input)
	if err != nil {
		return 0
	}
	defer sl.Close()
	return sourceQualityEstimate(sl)
}

// withSourceQualityFloor treats the resolved "q" knob as a FLOOR: if the source's
// own estimated quality is higher, raise "q" to it so re-encoding a high-quality
// slide doesn't needlessly degrade it. Never lowers "q". Caller gates this on the
// user NOT having set --quality explicitly.
func withSourceQualityFloor(knobs map[string]string, slide *wsireader.Slide) map[string]string {
	cur, err := strconv.Atoi(knobs["q"])
	if err != nil {
		return knobs
	}
	srcQ := sourceQualityEstimate(slide)
	if srcQ <= cur {
		return knobs
	}
	out := make(map[string]string, len(knobs))
	for k, v := range knobs {
		out[k] = v
	}
	out["q"] = strconv.Itoa(srcQ)
	return out
}

// preservedSourceCodec returns the source's own codec name when it has a
// wsitools encoder, so a single-axis transform (downsample / --factor / crop,
// which don't expose --codec) keeps the source codec instead of forcing JPEG.
// A lossless source keeps a lossless codec (keptSourceCodec), and is refused
// where the target has none. Falls back to "jpeg" for source codecs with no
// encoder. Opening errors also fall back to "jpeg" (the caller re-opens and
// surfaces a real error).
func preservedSourceCodec(input, target string) (string, error) {
	src, err := source.Open(input)
	if err != nil {
		return "jpeg", nil
	}
	defer src.Close()
	if len(src.Levels()) == 0 {
		return "jpeg", nil
	}
	return keptSourceCodec(src.Levels()[0].Compression(), target)
}

// preservedSourceCodecOf is preservedSourceCodec with the knobs that keep a
// lossless JPEG 2000 source lossless (keptSourceCodecOf, wsitools#218).
func preservedSourceCodecOf(input, target string) (string, map[string]string, error) {
	src, err := source.Open(input)
	if err != nil {
		return "jpeg", nil, nil
	}
	c := source.CompressionUnknown
	if len(src.Levels()) > 0 {
		c = src.Levels()[0].Compression()
	}
	src.Close()
	if c == source.CompressionUnknown {
		return "jpeg", nil, nil
	}
	return keptSourceCodecOf(input, c, target)
}

// keptSourceCodec is the codec a transform that keeps the source's codec
// re-encodes a source of compression c in, for target: c itself where
// wsitools encodes it; for a lossless source (LZW, uncompressed, Deflate),
// c in the TIFF, OME-TIFF and COG-WSI writers, and LZW, SVS's lossless
// codec, in SVS (wsitools#218). A lossless source into a target with no
// lossless codec (DICOM, IFE, BIF) is refused rather than made lossy.
// "jpeg" for a codec wsitools doesn't encode.
func keptSourceCodec(c source.Compression, target string) (string, error) {
	name, err := reencodeCodecFor(c, "")
	if err != nil {
		return "jpeg", nil
	}
	if !isLosslessTIFFCodec(name) {
		return name, nil
	}
	switch target {
	case "tiff", "ome-tiff", "cog-wsi":
		return name, nil
	case "svs":
		return "lzw", nil
	}
	return "", unsupportedOp(fmt.Errorf("the source is lossless (%s), and %s has no lossless codec wsitools writes; "+
		"re-encode it with convert --codec (e.g. --codec jpeg) instead", name, target))
}

// isLosslessTIFFCodec reports whether c is one of the lossless TIFF tile codecs
// (wsitools#18).
func isLosslessTIFFCodec(c string) bool {
	return c == "lzw" || c == "deflate" || c == "none"
}

// sourceJPEGSubsampling returns the chroma-subsampling knob ("444"/"422"/"440"/
// "420") matching the source L0's JPEG tiles, or "" if the source isn't JPEG or
// can't be sampled. Lets a JPEG re-encode honor the source subsampling instead
// of forcing 4:2:0.
func sourceJPEGSubsampling(slide *wsireader.Slide) string {
	lvls := source.WritePlane(slide).Levels
	if len(lvls) == 0 {
		return ""
	}
	b, err := lvls[0].Tile(0, 0)
	if err != nil {
		return ""
	}
	h, v, ok := qualityjpeg.LumaSampling(b)
	if !ok {
		return ""
	}
	switch {
	case h == 1 && v == 1:
		return "444"
	case h == 2 && v == 1:
		return "422"
	case h == 1 && v == 2:
		return "440"
	case h == 2 && v == 2:
		return "420"
	}
	return ""
}

// sourceJP2KSubsampling returns the chroma-subsampling knob ("444"/"422"/"440"/
// "420") matching the source L0's JPEG 2000 tiles, or "" if the source isn't
// JPEG 2000 or can't be inspected. It reads the codestream's SIZ component
// subsampling via wsireader's CodestreamInspector — the same signal `info`
// reports — so a JP2K re-encode (e.g. a lossless crop's reduced levels) can match
// the source's subsampling instead of defaulting to 4:4:4. 4:4:4 (or unknown)
// returns "" so the default RGB+MCT path is used.
func sourceJP2KSubsampling(slide *wsireader.Slide) string {
	lvls := source.WritePlane(slide).Levels
	if len(lvls) == 0 {
		return ""
	}
	b, err := lvls[0].Tile(0, 0)
	if err != nil {
		return ""
	}
	fac, ok := otdecoder.Get("jpeg2000")
	if !ok {
		return ""
	}
	insp, ok := fac.(otdecoder.CodestreamInspector)
	if !ok {
		return ""
	}
	ci, err := insp.Inspect(b)
	if err != nil {
		return ""
	}
	switch ci.ChromaSubsampling {
	case otdecoder.Subsampling422:
		return "422"
	case otdecoder.Subsampling420:
		return "420"
	case otdecoder.Subsampling440:
		return "440"
	}
	return "" // 4:4:4 / none / unknown → default RGB+MCT (33005)
}

// withSourceSubsampling returns knobs (a copy) with the "subsampling" knob set
// from the source L0 when the output codec is JPEG and the user hasn't set it —
// so a re-encode matches the source's chroma subsampling. A no-op for non-JPEG
// output or a non-JPEG / unsampleable source.
func withSourceSubsampling(knobs map[string]string, facName string, slide *wsireader.Slide) map[string]string {
	if facName != "jpeg" || knobs["subsampling"] != "" {
		return knobs
	}
	ss := sourceJPEGSubsampling(slide)
	if ss == "" {
		return knobs
	}
	out := make(map[string]string, len(knobs)+1)
	for k, v := range knobs {
		out[k] = v
	}
	out["subsampling"] = ss
	return out
}

// resolveTileSize returns the output tile edge: the user's --tile-size when >0,
// else the source's level-0 tile edge (w×h) when it's square and a multiple
// of 16, as TIFF 6.0 requires of TileWidth and TileLength, else 256. A
// source tile it can't use is noted (wsitools#278): an MRXS reads as
// 340×256 tiles, which were written as 340×340.
func resolveTileSize(w, h, flag int) int {
	if flag > 0 {
		return flag
	}
	if w > 0 && w == h && w%16 == 0 {
		return w
	}
	if w > 0 && !tileSizeNoted.Swap(true) {
		fmt.Fprintf(os.Stderr, "note: the source's %d×%d tiles aren't square and a multiple of 16, so the output's are %d×%d; pass --tile-size to choose\n", w, h, defaultTileSize, defaultTileSize)
	}
	return defaultTileSize
}

// defaultTileSize is the output tile edge when neither --tile-size nor the
// source gives one.
const defaultTileSize = 256

// tileSizeNoted is set once resolveTileSize has noted a source tile it
// can't use, so a command that resolves the size more than once notes it
// once.
var tileSizeNoted atomic.Bool

// tiffTileTargets are the containers whose tiles are TIFF tiles, so whose
// tile edge must be a multiple of 16 (TIFF 6.0, TileWidth and TileLength).
var tiffTileTargets = map[string]bool{"svs": true, "tiff": true, "ome-tiff": true, "cog-wsi": true, "bif": true}

// checkTileSizeForTarget refuses a --tile-size a TIFF-based target can't
// hold: one that isn't a multiple of 16 (wsitools#278). DZI, SZI and DICOM
// take any size; IFE's fixed 256 is checked by its writer.
func checkTileSizeForTarget(target string, size int) error {
	if size > 0 && size%16 != 0 && tiffTileTargets[target] {
		near := fmt.Sprintf("%d", (size/16+1)*16)
		if size > 16 {
			near = fmt.Sprintf("%d or %s", size/16*16, near)
		}
		return withCode(codeUsage, "", fmt.Errorf("--tile-size %d: --to %s writes TIFF tiles, whose edge must be a multiple of 16 pixels (TIFF 6.0); e.g. %s", size, target, near))
	}
	return nil
}

// reencodeCodecFor picks the codec for a forced re-encode (e.g. --tile-size
// differs from the source tiling). An explicit codecFlag always wins. Otherwise
// the source's own codec is preserved — source.Compression.String() yields the
// codec-registry name. If the source codec has no wsitools encoder
// (LZW/Deflate/None/…), it errors asking for an explicit --codec.
func reencodeCodecFor(src source.Compression, codecFlag string) (string, error) {
	if codecFlag != "" {
		return codecFlag, nil
	}
	name := src.String()
	if _, err := codec.Lookup(name); err != nil {
		return "", fmt.Errorf("re-encoding required (e.g. --tile-size differs from source) but no encoder for source codec %q; pass --codec", name)
	}
	return name, nil
}

// acceptedOrdersForFormat returns the per-format whitelist of tile-order names.
// nil = permissive (all registered strategies allowed).
func acceptedOrdersForFormat(format string) []string {
	if rowMajorOnlyTargets[format] != "" {
		return []string{tileorder.RowMajor.Name()}
	}
	return nil
}

// rowMajorOnlyTargets maps each output target whose tile order is fixed to
// why. cog-wsi, tiff, ome-tiff, ife and dicom accept every --tile-order
// (dicom writes TILED_SPARSE for an order other than row-major).
var rowMajorOnlyTargets = map[string]string{
	"svs": "Aperio SVS readers expect row-major tiles",
	"bif": "DP 200 BIF stores its tiles row-major",
	"dzi": "Deep Zoom tiles are separate files, so there is no tile order",
	"szi": "Deep Zoom tiles are separate archive entries addressed by name",
}

// sourceTileOrder is the order to lay out a rebuild of src that writes one
// order for the whole file (COG-WSI, IFE): the order src's level 0 is stored
// in, measured from its tile offsets (wsitools#86), or row-major when no known
// order fits. Level 0 decides: the smaller levels of a curve-ordered file can
// be too small to tell the orders apart.
func sourceTileOrder(src source.Source) tileorder.OrderStrategy {
	if lv := src.Levels(); len(lv) > 0 {
		if o := source.StoredOrder(context.Background(), lv[0]); o != nil {
			return o
		}
	}
	return tileorder.RowMajor
}

// checkTileOrderForTarget rejects a --tile-order the output target can't
// write, before any work starts (DICOM/BIF/DZI/SZI used to ignore it; SVS
// failed only once the first level was opened).
func checkTileOrderForTarget(target, name string) error {
	order, err := tileorder.ByName(name)
	if err != nil {
		return fmt.Errorf("--tile-order: %w", err)
	}
	if why := rowMajorOnlyTargets[target]; why != "" && order != tileorder.RowMajor {
		return unsupportedOp(fmt.Errorf("--tile-order %s: %s output supports only row-major (%s)", order.Name(), target, why))
	}
	return nil
}

// nativelyTiled returns true if the source format is natively tile-based
// (not strip-synthesized). Stripped formats: NDPI, OME-OneFrame. wsireader's
// readers synthesize tile geometry for stripped sources; tile-copy still
// works on synthesized tiles (the bytes are reproducible standalone
// JPEGs), but our "bit-exact" guarantee applies only to natively-tiled
// sources. Stripped sources take the re-encode path.
func nativelyTiled(format string) bool {
	switch format {
	case "ndpi", "ome-tiff-oneframe":
		return false
	}
	return true
}

// targetAcceptsCodec returns true iff the target container can hold
// tiles in the given source codec verbatim (i.e. tile-copy is
// representable in the target's TIFF tag set).
func targetAcceptsCodec(target string, c source.Compression) bool {
	switch target {
	case "cog-wsi", "tiff", "ome-tiff":
		switch c {
		case source.CompressionJPEG, source.CompressionWebP,
			source.CompressionJPEG2000, source.CompressionAVIF,
			source.CompressionJPEGXL, source.CompressionHTJ2K,
			// Lossless: the tiles copy verbatim with the source's Predictor
			// (tag 317) carried on each level (wsitools#67, wsireader#50).
			source.CompressionLZW, source.CompressionDeflate, source.CompressionNone:
			return true
		}
	case "svs":
		// JPEG, JPEG 2000 and LZW are Aperio's SVS tile codecs, so a source in
		// any of them is tile-copied verbatim into an SVS (no re-encode). The
		// others are non-conformant for SVS and are gated by the re-encode path.
		return c == source.CompressionJPEG || c == source.CompressionJPEG2000 || c == source.CompressionLZW
	}
	return false
}

// tileCopyEligible returns true iff the convert request can use the
// bit-exact tile-copy fast path. dzi/szi targets always re-encode
// (overlap + extra pyramid levels make tile-copy impossible).
func tileCopyEligible(target, codecFlag string, src source.Compression, srcNativelyTiled bool, tileSize, srcL0TileW int) bool {
	// A verbatim tile-copy cannot change tile size; a --tile-size that differs
	// from the source forces a re-encode, so disqualify the copy.
	if tileSize > 0 && tileSize != srcL0TileW {
		return false
	}
	if target == "dzi" || target == "szi" {
		return false
	}
	if codecFlag != "" {
		return false
	}
	if !srcNativelyTiled {
		return false
	}
	return targetAcceptsCodec(target, src)
}

// keptSourceCodecOf is keptSourceCodec for the slide at input, with the
// knobs that keep a lossless JPEG 2000 source lossless (reversible=true;
// wsitools#218), judged by its level 0's first stored tile. A lossless
// HTJ2K source is refused: wsitools' HTJ2K encoder is lossy only. extra is
// nil when nothing needs adding.
func keptSourceCodecOf(input string, c source.Compression, target string) (name string, extra map[string]string, err error) {
	name, err = keptSourceCodec(c, target)
	if err != nil || (c != source.CompressionJPEG2000 && c != source.CompressionHTJ2K) {
		return name, nil, err
	}
	if !sourceL0Lossless(input) {
		return name, nil, nil
	}
	if c == source.CompressionHTJ2K {
		return "", nil, unsupportedOp(errors.New("the source is lossless HTJ2K, and wsitools' HTJ2K encoder is lossy only; " +
			"use convert --codec jpeg2000 --quality reversible=true to keep it lossless, or convert --codec htj2k to re-encode it lossy"))
	}
	return name, map[string]string{"reversible": "true"}, nil
}

// sourceL0Lossless reports whether the slide at input stores level 0
// losslessly, by its first stored tile's codestream (JPEG 2000 and HTJ2K
// report it from their wavelet transform). False when it can't tell.
func sourceL0Lossless(input string) bool {
	src, err := source.Open(input)
	if err != nil {
		return false
	}
	defer src.Close()
	if len(src.Levels()) == 0 {
		return false
	}
	l0 := src.Levels()[0]
	name := map[source.Compression]string{source.CompressionJPEG2000: "jpeg2000", source.CompressionHTJ2K: "htj2k"}[l0.Compression()]
	f, ok := otdecoder.Get(name)
	if !ok {
		return false
	}
	insp, ok := f.(otdecoder.CodestreamInspector)
	if !ok {
		return false
	}
	buf := make([]byte, l0.TileMaxSize())
	g := l0.Grid()
	for y := range g.Y {
		for x := range g.X {
			n, err := l0.TileInto(x, y, buf)
			if err != nil || n == 0 {
				continue
			}
			info, err := insp.Inspect(buf[:n])
			return err == nil && info.Lossless == otdecoder.LosslessYes
		}
	}
	return false
}

// withKnobs is knobs with extra added (a new map).
func withKnobs(knobs, extra map[string]string) map[string]string {
	if len(extra) == 0 {
		return knobs
	}
	out := make(map[string]string, len(knobs)+len(extra))
	for k, v := range knobs {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

// qualityWithKnobs is a --quality string with extra's knobs added, in the
// k=v form parseQualityKnobs reads (a bare integer becomes q=N).
func qualityWithKnobs(quality string, extra map[string]string) string {
	if len(extra) == 0 {
		return quality
	}
	parts := []string{}
	if q := strings.TrimSpace(quality); q != "" {
		if !strings.Contains(q, "=") {
			q = "q=" + q
		}
		parts = append(parts, q)
	}
	for k, v := range extra {
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, ",")
}

// knobReversible reports whether a --quality string asks for reversible
// (lossless) JPEG 2000.
func knobReversible(quality string) bool {
	if !strings.Contains(quality, "=") {
		return false
	}
	knobs, err := parseQualityKnobs(quality)
	return err == nil && (truthyKnob(knobs["reversible"]) || truthyKnob(knobs["lossless"]))
}

func truthyKnob(v string) bool { return v == "true" || v == "1" || v == "yes" }
