package main

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/wsilabs/wsireader"
	wsijxl "github.com/wsilabs/wsireader/decoder/jpegxl"

	"github.com/wsilabs/wsitools/cmd/wsitools/quality"
	"github.com/wsilabs/wsitools/internal/codec/jpegxl"
	"github.com/wsilabs/wsitools/internal/source"
	"github.com/wsilabs/wsitools/internal/tiff"
)

// How a reader tells a reversible JPEG XL archive (the design's §5): each
// tile's reconstruction data and digest, each level's tags 65088–65090, and
// the slide's provenance.

// reversibleMarker is the word a reversible archive's provenance carries.
const reversibleMarker = "reversible-jpegxl"

// reversibleProvenance is what an archive records about how it was made,
// where its format keeps provenance (an Aperio property, an OME-XML
// CommentAnnotation, the TIFF and COG-WSI provenance string).
func reversibleProvenance(effort int) string {
	return fmt.Sprintf("wsitools/%s transcode %s libjxl=%s lfs=0 effort=%d", Version, reversibleMarker, jpegxl.EncoderVersion(), effort)
}

// reversibleProvenanceOf is the archive provenance src, opened from path,
// records, or "".
func reversibleProvenanceOf(src source.Source, path string) string {
	if p := provenanceOf(src, path, "transcode"); strings.Contains(p, " "+reversibleMarker) {
		return p
	}
	return ""
}

var (
	aperioReversibleRE = regexp.MustCompile(`\|WSITools Transcode = wsitools/[^\s|]+ transcode ` + reversibleMarker + `[^|]*`)
	omeReversibleRE    = regexp.MustCompile(`<CommentAnnotation ID="Annotation:wsitools-transcode"[^>]*><Value>wsitools/[^<\s]+ transcode ` + reversibleMarker + `[^<]*</Value></CommentAnnotation>`)
)

// withoutReversibleProvenance is a restored slide's description: the
// archive's, without the provenance archiving added to it.
func withoutReversibleProvenance(desc string) string {
	desc = aperioReversibleRE.ReplaceAllString(desc, "")
	desc = omeReversibleRE.ReplaceAllString(desc, "")
	return strings.Replace(desc, "<StructuredAnnotations></StructuredAnnotations>", "", 1)
}

// isReversibleLevel reports whether l carries an archived level's tags:
// JPEG XL (compression 50002) with tag 65090.
func isReversibleLevel(l *wsireader.Level) bool {
	tags, ok := l.TIFFTags()
	if !ok {
		// A DICOM level: JPEG XL JPEG Recompression frames, which need no
		// tags to restore (wsitools#214).
		return l.Compression == wsireader.CompressionJPEGXL && firstTileRebuilds(l)
	}
	c, ok := tags.Tag(tiff.TagCompression)
	if !ok {
		return false
	}
	if v, ok := c.Uints(); !ok || len(v) != 1 || v[0] != uint64(tiff.CompressionJPEGXL) {
		return false
	}
	_, ok = tags.Tag(tiff.TagWSISourcePhotometric)
	return ok
}

// firstTileRebuilds reports whether l's first stored tile carries JPEG
// reconstruction data.
func firstTileRebuilds(l *wsireader.Level) bool {
	buf := make([]byte, l.TileBodyMaxSize())
	for y := range l.Grid.H {
		for x := range l.Grid.W {
			n, err := l.TileBodyInto(x, y, buf)
			if errors.Is(err, wsireader.ErrSparseTile) {
				continue
			}
			return err == nil && wsijxl.HasJPEGReconstruction(buf[:n])
		}
	}
	return false
}

// levelReversible reports whether l is a reversible archive's level: its
// tags, and its first stored tile carrying JPEG reconstruction data.
func levelReversible(l *wsireader.Level) bool {
	return isReversibleLevel(l) && firstTileRebuilds(l)
}

// probeReversible checks every tile of an archived level of the slide at
// path: each must carry JPEG reconstruction data and a digest, and rebuild
// to the JPEG the digest records. It returns the levels and tiles checked,
// and an error finding per level with tiles that fail.
func probeReversible(path string) (levels, tiles int, findings []validateFinding) {
	s, err := wsireader.OpenFile(path)
	if err != nil {
		return 0, 0, nil
	}
	defer s.Close()
	for i := range s.Default().Levels {
		l := &s.Default().Levels[i]
		if !isReversibleLevel(l) {
			continue
		}
		levels++
		buf := make([]byte, l.TileBodyMaxSize())
		bad, first := 0, ""
		for y := range l.Grid.H {
			for x := range l.Grid.W {
				n, err := l.TileBodyInto(x, y, buf)
				if errors.Is(err, wsireader.ErrSparseTile) {
					continue
				}
				tiles++
				switch {
				case err != nil:
				case !wsijxl.HasJPEGReconstruction(buf[:n]):
					err = errors.New("no JPEG reconstruction data")
				case !jpegxl.HasJPEGDigest(buf[:n]):
					err = errors.New("no JPEG digest")
				default:
					_, err = wsijxl.ReconstructJPEG(buf[:n], l.TileSize.W, l.TileSize.H)
				}
				if err != nil {
					if bad == 0 {
						first = fmt.Sprintf("tile (%d,%d): %v", x, y, err)
					}
					bad++
				}
			}
		}
		if bad > 0 {
			msg := "a reversible JPEG XL level's tile doesn't rebuild its JPEG; " + first
			if bad > 1 {
				msg = fmt.Sprintf("%d of the reversible JPEG XL level's tiles don't rebuild their JPEGs; first: %s", bad, first)
			}
			findings = append(findings, validateFinding{
				Severity: wsireader.Error.String(), Code: "irreversible-tile", Message: msg,
				Pyramid: locusPtr(0), Level: locusPtr(i), Count: bad,
			})
		}
	}
	return levels, tiles, findings
}

// reversibleArchiveFinding is validate's note on a whole archive,
// information. For an SVS or OME-TIFF, whose other readers have no JPEG
// XL, it says how to restore it; wsireader's nonstandard-compression
// warning flags those levels.
func reversibleArchiveFinding(format string, levels, tiles int) validateFinding {
	msg := fmt.Sprintf("a reversible JPEG XL archive: %s, %s rebuild their JPEGs", plural(levels, "level"), plural(tiles, "tile"))
	if format == string(wsireader.FormatSVS) || format == string(wsireader.FormatOMETIFF) {
		msg += fmt.Sprintf("; restore it (transcode --codec jpeg --reversible) to view it in other %s readers", strings.ToUpper(format))
	}
	return validateFinding{Severity: wsireader.Info.String(), Code: "reversible-jpegxl", Message: msg, Count: 1}
}

// inspectReversibleLevel is the quality of the JPEGs a reversible archive's
// level l rebuilds, read from its first stored tile's; nil when it can't be
// rebuilt.
func inspectReversibleLevel(l *wsireader.Level) *quality.Info {
	insp, ok := quality.For(wsireader.CompressionJPEG)
	if !ok {
		return nil
	}
	buf := make([]byte, l.TileBodyMaxSize())
	for y := range l.Grid.H {
		for x := range l.Grid.W {
			n, err := l.TileBodyInto(x, y, buf)
			if errors.Is(err, wsireader.ErrSparseTile) {
				continue
			}
			if err != nil {
				return nil
			}
			jpg, err := wsijxl.ReconstructJPEG(buf[:n], l.TileSize.W, l.TileSize.H)
			if err != nil {
				return nil
			}
			info, err := insp.Inspect(jpg)
			if err != nil {
				return nil
			}
			enrichFromCodestream(&info, wsireader.CompressionJPEG, jpg)
			return &info
		}
	}
	return nil
}

// Copies of an archive (wsitools#216). A verbatim tile copy of an archived
// level keeps its tags 65088–65090, so the copy restores as the archive
// does; a step that can't keep the archive restorable refuses it.

// archivedLevelTags are lvl's tags 65088–65090 when it is an archived level
// (JPEG XL with tag 65090), for a verbatim copy to keep; nil otherwise.
func archivedLevelTags(lvl source.Level) []tiff.RawTag {
	if c, _ := source.StoredShort(lvl, tiff.TagCompression); c != tiff.CompressionJPEGXL {
		return nil
	}
	photometric, ok := source.StoredShort(lvl, tiff.TagWSISourcePhotometric)
	if !ok {
		return nil
	}
	var tags []tiff.RawTag
	for _, tag := range []uint16{tiff.TagWSISourceJPEGTables, tiff.TagWSISourceTilePrefix} {
		if t, ok := source.StoredTag(lvl, tag); ok {
			tags = append(tags, tiff.RawTag{Tag: tag, Type: tiff.TypeUNDEFINED, Value: append([]byte(nil), t.Raw...)})
		}
	}
	return append(tags, tiff.RawTag{Tag: tiff.TagWSISourcePhotometric, Type: tiff.TypeSHORT, Value: []uint16{photometric}})
}

// sourceIsArchive reports whether a level of src is an archived level.
func sourceIsArchive(src source.Source) bool {
	for _, l := range src.Levels() {
		if archivedLevelTags(l) != nil {
			return true
		}
	}
	return false
}

// dicomSourceIsArchive reports whether src is a DICOM slide with a level of
// JPEG XL JPEG Recompression frames, judged by its first frame.
func dicomSourceIsArchive(src source.Source) bool {
	if src.Format() != string(wsireader.FormatDICOM) {
		return false
	}
	a := &reversibleArchive{restore: true}
	for _, l := range src.Levels() {
		if l.Compression() == source.CompressionJPEGXL && a.checkDICOMLevel(l) == nil {
			return true
		}
	}
	return false
}

// slideIsArchive reports whether a level of s is an archived level.
func slideIsArchive(s *wsireader.Slide) bool {
	for i := range s.Default().Levels {
		if isReversibleLevel(&s.Default().Levels[i]) {
			return true
		}
	}
	return false
}

// errArchive is the refusal of a step that can't keep a reversible JPEG XL
// archive restorable.
func errArchive(step string) error {
	return unsupportedOp(fmt.Errorf("%s: the slide is a reversible JPEG XL archive, and %s can't keep it restorable; "+
		"restore it first (transcode --codec jpeg --reversible), or do this before archiving", step, step))
}

// checkArchiveCopy refuses a verbatim copy of an archive src into target
// unless target is the archive's own format: a level's tags hold the
// tables and prefix its format's reader splices, so only a copy into the
// same format restores.
func checkArchiveCopy(src source.Source, target string) error {
	if dicomSourceIsArchive(src) && target != "dicom" {
		// Its frames restore only as DICOM: a TIFF-family restore needs
		// tags a DICOM archive doesn't have (wsitools#214).
		return errArchive("a copy into " + target)
	}
	if !sourceIsArchive(src) {
		return nil
	}
	if want, ok := reversibleSourceTargets[wsireader.Format(src.Format())]; !ok || want != target {
		return errArchive("a copy into " + target)
	}
	return nil
}
