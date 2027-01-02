package main

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"

	"github.com/spf13/cobra"
	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/source"
)

// --icc embed|apply|ignore (wsitools#134): what a command does with the
// source's ICC profile, as ImageScope's Extract Region offers.
const iccUsage = "the source's ICC profile: embed (keep the pixels and write the profile), " +
	"apply (convert the pyramid's pixels to sRGB and write no profile; re-encodes), " +
	"or ignore (keep the pixels and write no profile)"

// addICCFlag registers --icc on cmd.
func addICCFlag(cmd *cobra.Command, p *string) {
	cmd.Flags().StringVar(p, "icc", "embed", iccUsage)
}

// addICCCopyFlag registers --icc on cmd, a command that copies level 0's
// tiles as stored (pyramidize, sparsify): apply is refused there, by
// refuseICCApply.
func addICCCopyFlag(cmd *cobra.Command, p *string) {
	cmd.Flags().StringVar(p, "icc", "embed", "the source's ICC profile: embed (write it) or ignore (write none); "+
		"apply is refused, since level 0's tiles are copied as stored")
}

// parseICC parses an --icc value.
func parseICC(s string) (source.ColorChoice, error) {
	switch s {
	case "", "embed":
		return source.ColorEmbed, nil
	case "apply":
		return source.ColorSRGB, nil
	case "ignore":
		return source.ColorIgnore, nil
	}
	return 0, withCode(codeUsage, "", fmt.Errorf("--icc: want embed, apply or ignore, got %q", s))
}

// iccNote is the note --icc apply made on a source with no profile, for
// the dry run's JSON; "" otherwise.
var iccNote string

// resolveICC is the choice that applies to slide. apply on a slide with no
// profile has nothing to convert: its pixels are taken as sRGB, so it is
// embed (which writes no profile either, and lets tiles be copied), with a
// note. apply fails when the profile can't be applied: a build without
// color management, or a profile lcms2 can't use.
func resolveICC(slide *wsireader.Slide, c source.ColorChoice, w io.Writer) (source.ColorChoice, string, error) {
	if c != source.ColorSRGB {
		return c, "", nil
	}
	if len(slide.ICCProfile()) == 0 {
		note := "--icc apply: the source has no ICC profile, so its pixels are taken as sRGB and kept as they are"
		fmt.Fprintln(w, "note:", note)
		return source.ColorEmbed, note, nil
	}
	if err := slide.CheckSRGB(); err != nil {
		if errors.Is(err, wsireader.ErrColorManagementUnavailable) {
			return 0, "", unsupportedOp(fmt.Errorf("--icc apply: this build has no color management (built with -tags nolcms2): %w", err))
		}
		return 0, "", unsupportedOp(fmt.Errorf("--icc apply: the source's ICC profile can't be applied: %w", err))
	}
	return c, "", nil
}

// applyICC sets the write commands' ICC choice (--icc) for input, for the
// rest of the command. The returned reset restores the default.
func applyICC(input, flag string) (reset func(), err error) {
	c, err := parseICC(flag)
	if err != nil {
		return func() {}, err
	}
	iccNote = ""
	if c == source.ColorSRGB {
		s, err := wsireader.OpenFile(input)
		if err != nil {
			return func() {}, source.OpenFailed(input, err)
		}
		c, iccNote, err = resolveICC(s, c, os.Stderr)
		s.Close()
		if err != nil {
			return func() {}, err
		}
	}
	source.SelectColor(c)
	return func() { source.SelectColor(source.ColorEmbed); iccNote = "" }, nil
}

// refuseICCApply fails --icc apply where the output's tiles must be copied
// as stored (what names that path), since converting the pixels re-encodes
// them.
func refuseICCApply(what string) error {
	if !source.WriteSRGB() {
		return nil
	}
	return withCode(codeUsage, "", fmt.Errorf("--icc apply converts the pixels, so it re-encodes the tiles; %s copies them as stored", what))
}

// pngWithICC is a PNG with profile in an iCCP chunk, inserted after IHDR
// (PNG 1.2, section 4.2.2.4: before PLTE and IDAT). pngData is an encoded
// PNG without one.
func pngWithICC(pngData, profile []byte) ([]byte, error) {
	const sigLen, ihdrLen = 8, 8 + 13 + 4 // signature; IHDR's length, type, data, CRC
	if len(pngData) < sigLen+ihdrLen || string(pngData[12:16]) != "IHDR" {
		return nil, errors.New("iCCP: not a PNG")
	}
	data, err := pngICCPData(profile)
	if err != nil {
		return nil, err
	}
	chunk := make([]byte, 0, 12+len(data))
	chunk = binary.BigEndian.AppendUint32(chunk, uint32(len(data)))
	chunk = append(chunk, "iCCP"...)
	chunk = append(chunk, data...)
	chunk = binary.BigEndian.AppendUint32(chunk, crc32.ChecksumIEEE(chunk[4:]))

	at := sigLen + ihdrLen
	out := make([]byte, 0, len(pngData)+len(chunk))
	out = append(out, pngData[:at]...)
	out = append(out, chunk...)
	return append(out, pngData[at:]...), nil
}

// pngICCPData is an iCCP chunk's data for profile: the profile name, NUL,
// compression method 0 (zlib), the compressed profile.
func pngICCPData(profile []byte) ([]byte, error) {
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	if _, err := zw.Write(profile); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return append([]byte("ICC Profile\x00\x00"), z.Bytes()...), nil
}

// checkICCApplyConvert refuses --icc apply on the converts that only copy
// tiles: --reversible, --lossless, and a BIF without --factor or
// --target-mag (BIF re-encodes only through them or --codec jpeg).
func checkICCApplyConvert() error {
	switch {
	case cvArchive != nil:
		return refuseICCApply("--reversible")
	case cvLossless:
		return refuseICCApply("--lossless")
	case cvTo == "bif" && cvFactor == 1 && cvTargetMag == 0 && cvCodec == "":
		return refuseICCApply("--to bif without --codec jpeg, --factor or --target-mag")
	}
	return nil
}

// iccApplyKnobs is, when --icc apply turns a convert's tile copy into a
// re-encode in the source's codec (no --codec), the knobs that keep a
// lossless JPEG 2000 source lossless (keptSourceCodecOf, wsitools#218).
// A lossless HTJ2K source is refused, as wsitools' HTJ2K encoder is lossy
// only. nil otherwise.
func iccApplyKnobs(input string, c source.Compression, target string) (map[string]string, error) {
	if !source.WriteSRGB() || cvCodec != "" || (c != source.CompressionJPEG2000 && c != source.CompressionHTJ2K) {
		return nil, nil
	}
	_, extra, err := keptSourceCodecOf(input, c, target)
	return extra, err
}
