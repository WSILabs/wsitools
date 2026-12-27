package main

import (
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/wsilabs/wsitools/internal/cliout"
	"github.com/wsilabs/wsitools/internal/source"
	"github.com/wsilabs/wsitools/internal/tiff"

	"github.com/wsilabs/wsireader"
	otdecoder "github.com/wsilabs/wsireader/decoder"
)

// errValidationFailed is the sentinel returned by `validate` when the report
// crosses the failure threshold. main.go maps it to exit code 2 (the report has
// already been printed to stdout), keeping it distinct from an operational
// error (exit 1).
var errValidationFailed = errors.New("validation failed")

// validateFinding is the JSON-facing shape of one wsireader.Finding. Pyramid and
// Level are pointers so a not-applicable (-1) locus serializes as JSON null.
type validateFinding struct {
	Severity string `json:"severity"`
	Code     string `json:"code"`
	Message  string `json:"message"`
	Pyramid  *int   `json:"pyramid"`
	Level    *int   `json:"level"`
	Count    int    `json:"count"`
}

// validateResult is the JSON-facing shape of one validated file.
type validateResult struct {
	Path   string `json:"path"`
	Format string `json:"format"`
	OK     bool   `json:"ok"`
	Worst  string `json:"worst"`
	// Planes is the number of planes (pyramid, channel, focal plane) whose
	// first L0 tile decoded; 0 when the decode probe didn't run.
	Planes   int               `json:"planes,omitempty"`
	Findings []validateFinding `json:"findings"`
}

// reportFails reports whether a report crosses the failure threshold: any Error
// finding always fails; under strict, any Warning also fails. Info never fails.
func reportFails(r *wsireader.Report, strict bool) bool {
	if !r.OK() {
		return true
	}
	if strict && r.Worst() >= wsireader.Warning {
		return true
	}
	return false
}

// locusPtr maps a coarse locus value to a pointer: -1 (not applicable) -> nil.
func locusPtr(v int) *int {
	if v < 0 {
		return nil
	}
	return &v
}

// formatName renders a detected format, mapping the unknown (empty) format to
// "unknown" so output never shows a blank field.
func formatName(f wsireader.Format) string {
	if f == wsireader.FormatUnknown {
		return "unknown"
	}
	return string(f)
}

// buildValidateResult maps an wsireader.Report to the JSON-facing struct. The
// Findings slice is always non-nil so it renders as [] (not null) for a clean file.
func buildValidateResult(path string, r *wsireader.Report) validateResult {
	res := validateResult{
		Path:     path,
		Format:   formatName(r.Format),
		OK:       r.OK(),
		Worst:    r.Worst().String(),
		Findings: make([]validateFinding, 0, len(r.Findings)),
	}
	for _, f := range r.Findings {
		res.Findings = append(res.Findings, validateFinding{
			Severity: f.Severity.String(),
			Code:     string(f.Code),
			Message:  f.Message,
			Pyramid:  locusPtr(f.Pyramid),
			Level:    locusPtr(f.Level),
			Count:    f.Count,
		})
	}
	return res
}

// formatLocus renders the coarse locus + rolled-up count as a compact token,
// e.g. "P0/L3 ×200", "P0", "×4", or "" (whole-file, count 1). A count suffix is
// appended only when count > 1.
func formatLocus(pyramid, level *int, count int) string {
	var loc string
	switch {
	case pyramid != nil && level != nil:
		loc = fmt.Sprintf("P%d/L%d", *pyramid, *level)
	case pyramid != nil:
		loc = fmt.Sprintf("P%d", *pyramid)
	}
	if count > 1 {
		if loc != "" {
			loc += " "
		}
		loc += fmt.Sprintf("×%d", count)
	}
	return loc
}

// renderValidateText writes the human report: a header line whose verb reflects
// the failure-threshold decision (so it never contradicts the exit code), then
// one line per finding. failed is the precomputed reportFails result.
func renderValidateText(w io.Writer, r *validateResult, failed bool) error {
	verb := "valid"
	if len(r.Findings) > 0 {
		if failed {
			verb = fmt.Sprintf("INVALID (%d findings)", len(r.Findings))
		} else {
			verb = fmt.Sprintf("OK (%d findings)", len(r.Findings))
		}
	}
	if r.Planes > 1 {
		verb += fmt.Sprintf(" · %d planes decoded", r.Planes)
	}
	if _, err := fmt.Fprintf(w, "%s · %s · %s\n", r.Path, r.Format, verb); err != nil {
		return err
	}
	for _, f := range r.Findings {
		loc := formatLocus(f.Pyramid, f.Level, f.Count)
		var err error
		if loc != "" {
			_, err = fmt.Fprintf(w, "  [%s] %s  %s  %s\n", f.Severity, f.Code, loc, f.Message)
		} else {
			_, err = fmt.Fprintf(w, "  [%s] %s  %s\n", f.Severity, f.Code, f.Message)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

var (
	validateJSON   *bool
	validateStrict bool
)

var validateCmd = &cobra.Command{
	Use:   "validate <file>",
	Short: "Check a slide's structural conformance (wsireader reader)",
	Long: `Validate the structure of a whole-slide image against wsireader's
reader: pyramid level geometry, tile-grid math, monotone downsampling, and
per-format structural checks. Reports findings (info / warning / error) in
human-readable text or, with --json, machine-readable JSON.

Exit codes:
  0  valid       no error findings (and, with --strict, no warnings)
  2  invalid     findings crossed the failure threshold (file is malformed)
  1  error       could not attempt validation (path missing / unreadable)`,
	Args: cobra.ExactArgs(1),
	RunE: runValidate,
}

func init() {
	validateJSON = cliout.RegisterJSONFlag(validateCmd)
	validateCmd.Flags().BoolVar(&validateStrict, "strict", false,
		"treat warning findings as failures (affects exit code only)")
	rootCmd.AddCommand(validateCmd)
}

// probeUndecodableL0 opens the slide and decodes the first stored L0 tile of every
// plane (each pyramid, channel and focal plane) as a readability probe. One
// small tile per plane is cheap and is the definitive "readable by this tool"
// signal (#43); probing every plane catches a Z-stack or multi-image file
// whose other planes are unreadable. It returns the number of planes that
// decoded, and one error finding per pyramid with planes that didn't (Count
// the number of such planes): unopenable, no levels, or a tile codec this
// reader doesn't support (opentile "codec not registered … tag N").
func probeUndecodableL0(path string) (int, []validateFinding) {
	// OpenAnyWithSlide, and a decode in the plane's native format: a
	// fluorescence slide (gray channels) is valid even though wsitools'
	// writers refuse it.
	src, slide, err := source.OpenAnyWithSlide(path)
	if err != nil {
		return 0, []validateFinding{undecodable(nil, fmt.Sprintf("structurally valid but not openable for decode: %v", err), 1)}
	}
	defer src.Close()
	decoded := 0
	var findings []validateFinding
	for _, p := range slide.Pyramids() {
		var first string
		bad := 0
		for i := range p.Planes {
			pl := &p.Planes[i]
			var msg string
			if len(pl.Levels) == 0 {
				msg = "no pyramid levels to decode"
			} else if isReversibleLevel(&pl.Levels[0]) {
				// A reversible JPEG XL archive's level: probeReversible
				// rebuilds every tile's JPEG instead.
				decoded++
				continue
			} else if x, y, err := probeFirstTile(&pl.Levels[0]); err != nil {
				msg = fmt.Sprintf("L0 tile (%d,%d) is not decodable (unsupported/unregistered tile codec?): %v", x, y, err)
			} else {
				decoded++
				continue
			}
			if len(p.Planes) > 1 {
				msg = fmt.Sprintf("channel %d, focal plane %d: %s", pl.C, pl.Z, msg)
			}
			if bad == 0 {
				first = msg
			}
			bad++
		}
		if len(p.Planes) == 0 {
			first, bad = "no planes to decode", 1
		}
		if bad > 0 {
			if bad > 1 {
				first = fmt.Sprintf("%d of %d planes fail; first: %s", bad, len(p.Planes), first)
			}
			findings = append(findings, undecodable(locusPtr(p.Index), first, bad))
		}
	}
	if decoded == 0 && len(findings) == 0 {
		findings = append(findings, undecodable(nil, "no pyramid levels to decode", 1))
	}
	return decoded, findings
}

// probeFirstTile decodes level l's first tile in row-major order that holds
// data: a sparse slide (MRXS, a sparsified DICOM or IFE) can leave out tile
// (0,0). It returns the tile it decoded, or the one that failed. A level of
// only empty tiles fails at (0,0).
func probeFirstTile(l *wsireader.Level) (x, y int, err error) {
	for y := range l.Grid.H {
		for x := range l.Grid.W {
			_, err := l.DecodedTile(x, y)
			if !errors.Is(err, wsireader.ErrSparseTile) {
				return x, y, err
			}
		}
	}
	return 0, 0, errors.New("every tile is empty")
}

// undecodable is an undecodable-tile error finding at pyramid (nil for the
// whole file), L0 when the pyramid is known.
func undecodable(pyramid *int, msg string, count int) validateFinding {
	f := validateFinding{Severity: wsireader.Error.String(), Code: "undecodable-tile", Message: msg, Pyramid: pyramid, Count: count}
	if pyramid != nil {
		f.Level = locusPtr(0)
	}
	return f
}

// probeColorspaceMismatchL0 checks, for a JPEG 2000 L0 tagged with an Aperio
// color code (33003 YCbCr / 33005 RGB), whether that code matches the
// codestream's DECODED colorspace. A mismatch is the wsitools#44 class of bug:
// RGB tiles tagged 33003 make Aperio-family readers (OpenSlide/QuPath) apply a
// wrong YCbCr→RGB conversion. Returns (message, true) only on a CLEAR mismatch;
// any error, a non-Aperio-coded tile, or an ambiguous codestream (no colorspace
// box) yields ("", false) — no false positives. The MCT transform is inverted on
// decode, so an ICT/RCT codestream decodes to RGB.
func probeColorspaceMismatchL0(path string) (string, bool) {
	recs, err := source.WalkIFDs(path)
	if err != nil || len(recs) == 0 {
		return "", false
	}
	tag := uint16(recs[0].Compression)
	if tag != tiff.CompressionJPEG2000 && tag != tiff.CompressionJPEG2000RGB {
		return "", false // only the Aperio YCbCr/RGB codes assert a colorspace
	}
	src, err := source.Open(path)
	if err != nil {
		return "", false
	}
	defer src.Close()
	levels := src.Levels()
	if len(levels) == 0 {
		return "", false
	}
	buf := make([]byte, levels[0].TileMaxSize())
	n, err := levels[0].TileInto(0, 0, buf)
	if err != nil || n == 0 {
		return "", false
	}
	fac, ok := otdecoder.Get("jpeg2000")
	if !ok {
		return "", false
	}
	insp, ok := fac.(otdecoder.CodestreamInspector)
	if !ok {
		return "", false
	}
	info, err := insp.Inspect(buf[:n])
	if err != nil {
		return "", false
	}
	// Only RGB vs YCbCr are decisive for the Aperio color-code check; grayscale /
	// unknown / ambiguous (blank) codestreams don't assert a mismatch. It goes by
	// the colorspace the codestream decodes to, not its stored encoding: a
	// 33003 codestream stores YCbCr samples with no transform, which the stored
	// encoding calls RGB.
	decoded := ""
	switch info.DecodedColorSpace {
	case otdecoder.ColorRGB:
		decoded = "RGB"
	case otdecoder.ColorYCbCr:
		decoded = "YCbCr"
	}
	switch decoded {
	case "RGB":
		if tag == tiff.CompressionJPEG2000 {
			return "L0 tiles are tagged JPEG 2000 33003 (Aperio YCbCr) but the codestream decodes to RGB — " +
				"Aperio-family readers will apply a wrong YCbCr→RGB conversion; the RGB code is 33005", true
		}
	case "YCbCr":
		if tag == tiff.CompressionJPEG2000RGB {
			return "L0 tiles are tagged JPEG 2000 33005 (Aperio RGB) but the codestream decodes to YCbCr — the YCbCr code is 33003", true
		}
	}
	return "", false
}

// effectiveColorspace maps a codec-domain ColorEncoding to the EFFECTIVE
// (decoded) colorspace a reader sees: "RGB", "YCbCr", "grayscale", or "" when
// it can't be determined. A JPEG 2000 MCT (ICT/RCT) codestream reports "RGB"
// because the decorrelating transform is inverted on decode. Shared by
// validate's #44 colorspace-mismatch check and info's per-level quality block.
func effectiveColorspace(ce otdecoder.ColorEncoding) string {
	switch ce {
	case otdecoder.ColorRGB, otdecoder.ColorYBRICT, otdecoder.ColorYBRRCT:
		return "RGB"
	case otdecoder.ColorYCbCr:
		return "YCbCr"
	case otdecoder.ColorGrayscale:
		return "grayscale"
	default:
		return ""
	}
}

func runValidate(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	// Cobra's "Error: ..." print is silenced at the root (main owns error output).
	// The exit-2 validation-failure path returns the errValidationFailed sentinel,
	// which main.go maps to exit 2 without printing an "error:" line.
	path := args[0]

	// ValidateFile bypasses internal/source on purpose: an open/parse failure
	// becomes a CheckUnopenable finding in the report, not a hard error. Only a
	// genuinely missing/unreadable path returns an operational error here.
	report, err := wsireader.ValidateFile(path)
	if err != nil {
		return err
	}

	failed := reportFails(report, validateStrict)
	result := buildValidateResult(path, report)

	// Structural validity is necessary but not sufficient: a file can have
	// well-formed TIFF offsets/tags yet carry tiles in a codec this reader can't
	// decode (e.g. htj2k tiles written into an SVS), so region/hash fail while
	// validate would report "valid" — false assurance. When the structural report
	// passed, probe-decode an L0 tile of every plane; if one can't be decoded,
	// add an error finding so "valid" implies "readable by this tool". (#43)
	if !failed {
		decoded, bad := probeUndecodableL0(path)
		result.Planes = decoded
		if len(bad) > 0 {
			result.Findings = append(result.Findings, bad...)
			result.OK = false
			result.Worst = wsireader.Error.String()
			failed = true
		} else if msg, bad := probeColorspaceMismatchL0(path); bad {
			// Warning, not error: the file decodes fine here, but its declared
			// colorspace code is wrong, so Aperio-family readers render wrong
			// colors (wsitools#44 class). Fails only under --strict.
			result.Findings = append(result.Findings, validateFinding{
				Severity: wsireader.Warning.String(),
				Code:     "colorspace-mismatch",
				Message:  msg,
				Count:    1,
			})
			result.Worst = wsireader.Warning.String()
			if validateStrict {
				failed = true
			}
		}
	}
	// A reversible JPEG XL archive: every archived tile must rebuild its
	// JPEG (the design's §5).
	if !failed {
		if levels, tiles, bad := probeReversible(path); len(bad) > 0 {
			result.Findings = append(result.Findings, bad...)
			result.OK = false
			result.Worst = wsireader.Error.String()
			failed = true
		} else if levels > 0 {
			f := reversibleArchiveFinding(result.Format, levels, tiles)
			result.Findings = append(result.Findings, f)
			if f.Severity == wsireader.Warning.String() {
				result.Worst = wsireader.Warning.String()
				failed = failed || validateStrict
			} else if result.Worst == "" {
				result.Worst = f.Severity
			}
		}
	}
	// A COG-WSI whose BLOCK_ORDER disagrees with its stored tile order
	// (wsitools#86). A warning: the file reads correctly, but GDAL's COG
	// validator rejects it. Fails only under --strict.
	if !failed && result.Format == string(wsireader.FormatCOGWSI) {
		if fs := probeBlockOrder(cmd.Context(), path); len(fs) > 0 {
			result.Findings = append(result.Findings, fs...)
			result.Worst = wsireader.Warning.String()
			if validateStrict {
				failed = true
			}
		}
	}

	if rErr := cliout.Render(*validateJSON, cmd.OutOrStdout(),
		func(w io.Writer) error { return renderValidateText(w, &result, failed) },
		result); rErr != nil {
		return rErr
	}

	if failed {
		return errValidationFailed
	}
	return nil
}
