package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"runtime"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/tileorder"

	"github.com/wsilabs/wsitools/internal/codec"
	"github.com/wsilabs/wsitools/internal/source"
)

// capabilitiesSchema is the version of the capabilities --json document; see
// docs/machine-interface.md for the stability policy.
const capabilitiesSchema = 1

// capabilitiesDoc is what `capabilities --json` prints. Every field is
// computed from the tables and checks the commands themselves use:
// convertTargets, containerCapabilities, checkTileOrderForTarget,
// checkLosslessTarget / losslessDZIConfig, and the codec registries.
type capabilitiesDoc struct {
	Schema     int                       `json:"schema"`
	Version    string                    `json:"version"`
	Go         string                    `json:"go"`
	OS         string                    `json:"os"`
	Arch       string                    `json:"arch"`
	Commands   []string                  `json:"commands"`
	Formats    []formatEntry             `json:"formats"`
	Codecs     map[string]codecCaps      `json:"codecs"`
	Containers map[string]containerEntry `json:"containers"`
	// ICCApply is whether --icc apply can convert pixels to sRGB in this
	// build: it needs color management (lcms2; not -tags nolcms2).
	ICCApply bool `json:"icc_apply"`
}

// formatEntry is a source format this build reads: the name `info` and
// Slide.Format report, whether it opens only from a path (a DICOM folder, a
// MIRAX .mrxs beside its data folder), and whether it is the catch-all tried
// after every other format declines (generic TIFF). From wsireader.Formats,
// the registry OpenFile itself consults, in the order it tries them.
type formatEntry struct {
	Name     string `json:"name"`
	PathOnly bool   `json:"path_only,omitempty"`
	Fallback bool   `json:"fallback,omitempty"`
}

// codecCaps says whether this build can write (encode) and read (decode)
// tiles in a codec.
type codecCaps struct {
	Encode bool `json:"encode"`
	Decode bool `json:"decode"`
}

// containerEntry is one `convert --to` target.
type containerEntry struct {
	// Codecs: conformant ones are written and read back as this container;
	// nonconformant ones are writable only with --allow-nonconformant. A
	// codec listed here can still be missing from this build: see the
	// top-level codecs' encode.
	Codecs struct {
		Conformant    []string `json:"conformant"`
		Nonconformant []string `json:"nonconformant"`
	} `json:"codecs"`
	TileOrders []string `json:"tile_orders"`
	// TileSizes are the only tile edges --tile-size takes for this target,
	// when it has fixed ones (IFE: 256); absent when it takes any (a
	// multiple of 16 for the TIFF-based containers; wsitools#276).
	TileSizes    []int        `json:"tile_sizes,omitempty"`
	LosslessCrop losslessCrop `json:"lossless_crop"`
	// DropAssociated are the kinds --drop-associated leaves out of this
	// target (an SVS keeps its thumbnail: noteSVSThumbnailKept).
	DropAssociated []string `json:"drop_associated"`
	// Description is whether --description can write to this target.
	Description bool `json:"description"`
	// Reversible is whether --reversible archives a slide of this format
	// as reversible JPEG XL, and restores it, in this build (it needs
	// libjxl's encoder).
	Reversible bool `json:"reversible"`
}

// fixedTileSizes are the targets that take only certain tile edges
// (capabilities --json tile_sizes; wsitools#276).
var fixedTileSizes = map[string][]int{"ife": {ifeTileSize}}

// losslessCrop says which sources a --rect --lossless crop into the
// container accepts: the source's level-0 codec, and whether its tiles must
// be 256 pixels (IFE).
type losslessCrop struct {
	SourceCodecs []string `json:"source_codecs"`
	TileSize     int      `json:"tile_size,omitempty"` // 0: any
}

var capabilitiesJSON bool

var capabilitiesCmd = &cobra.Command{
	Use:   "capabilities",
	Short: "Report what this build can write: containers, codecs, tile orders",
	Long: `capabilities reports what this wsitools binary supports, so a front end
or script can build its choices from the binary it runs: the commands, the
codecs this build can encode and decode, and for each convert --to target
its conformant and non-conformant codecs, the tile orders it accepts and
the sources a lossless crop into it can copy.

--json prints a versioned document (see docs/machine-interface.md).`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		cmd.SilenceUsage = true
		doc := buildCapabilities(cmd.Root())
		if capabilitiesJSON {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(doc)
		}
		renderCapabilities(os.Stdout, doc)
		return nil
	},
}

func init() {
	capabilitiesCmd.Flags().BoolVar(&capabilitiesJSON, "json", false, "print JSON")
	rootCmd.AddCommand(capabilitiesCmd)
}

func buildCapabilities(root *cobra.Command) capabilitiesDoc {
	doc := capabilitiesDoc{
		Schema:     capabilitiesSchema,
		Version:    Version,
		Go:         runtime.Version(),
		OS:         runtime.GOOS,
		Arch:       runtime.GOARCH,
		Commands:   commandPaths(root),
		Formats:    []formatEntry{},
		Codecs:     map[string]codecCaps{},
		Containers: map[string]containerEntry{},
		ICCApply:   wsireader.ColorManagementAvailable(),
	}
	for _, f := range wsireader.Formats() {
		doc.Formats = append(doc.Formats, formatEntry{Name: string(f.Format), PathOnly: f.PathOnly, Fallback: f.Fallback})
	}
	encoders := map[string]bool{}
	for _, n := range codec.List() {
		encoders[n] = true
	}
	decoders := map[string]bool{}
	for _, n := range decoder.Registered() {
		decoders[n] = true
	}
	names := map[string]bool{}
	for n := range encoders {
		names[n] = true
	}
	for n := range decoders {
		names[n] = true
	}
	for _, t := range convertTargets {
		caps := containerCapabilities(t)
		var e containerEntry
		e.Codecs.Conformant = append([]string{}, caps.conformant...)
		e.Codecs.Nonconformant = append([]string{}, caps.nonconformant...)
		for _, c := range append(append([]string{}, caps.conformant...), caps.nonconformant...) {
			names[c] = true
		}
		e.TileOrders = []string{}
		for _, o := range tileorder.Known() {
			if checkTileOrderForTarget(t, o) == nil {
				e.TileOrders = append(e.TileOrders, o)
			}
		}
		e.TileSizes = fixedTileSizes[t]
		e.LosslessCrop = losslessCropCaps(t)
		e.DropAssociated = droppableKinds(t)
		e.Description = descriptionTargets[t]
		e.Reversible = reversibleTarget(t) && encoders["jpegxl"]
		doc.Containers[t] = e
	}
	for n := range names {
		doc.Codecs[n] = codecCaps{Encode: encoders[n], Decode: decoders[n]}
	}
	return doc
}

// commandPaths lists every runnable command, as "convert" or "label remove".
func commandPaths(root *cobra.Command) []string {
	var out []string
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		for _, sub := range c.Commands() {
			if sub.Hidden || sub.Name() == "help" || sub.Name() == "completion" {
				continue
			}
			if sub.Runnable() {
				out = append(out, strings.TrimPrefix(sub.CommandPath(), root.Name()+" "))
			}
			walk(sub)
		}
	}
	walk(root)
	sort.Strings(out)
	return out
}

// sourceCompressions is every tile compression wsireader can report, in
// its own order.
func sourceCompressions() []wsireader.Compression {
	var out []wsireader.Compression
	for c := wsireader.Compression(1); c < 64; c++ {
		if source.CompressionOf(c) != source.CompressionUnknown {
			out = append(out, c)
		}
	}
	return out
}

// losslessCropCaps asks the checks a lossless crop into target runs
// (checkLosslessTarget, or losslessDZIConfig for Deep Zoom, which goes its
// own way) which source codecs and tile sizes they accept.
func losslessCropCaps(target string) losslessCrop {
	saved := cvTileSize
	cvTileSize = 0 // checkLosslessTarget reads --tile-size; ask without one
	defer func() { cvTileSize = saved }()
	accepts := func(c wsireader.Compression, tile int) bool {
		if isDeepZoom(target) {
			_, err := losslessDZIConfig(losslessDZIInputs{
				isJPEG: source.CompressionOf(c) == source.CompressionJPEG, srcTileSize: tile, factor: 1, rectSet: true,
			})
			return err == nil
		}
		return checkLosslessTarget(target, &wsireader.Level{Compression: c, TileSize: wsireader.Size{W: tile, H: tile}}) == nil
	}
	lc := losslessCrop{SourceCodecs: []string{}}
	onlyStd := true
	for _, c := range sourceCompressions() {
		if accepts(c, 256) {
			lc.SourceCodecs = append(lc.SourceCodecs, source.CompressionOf(c).String())
			if accepts(c, 512) {
				onlyStd = false
			}
		}
	}
	if len(lc.SourceCodecs) > 0 && onlyStd {
		lc.TileSize = 256
	}
	return lc
}

// renderCapabilities prints the human-readable table.
func renderCapabilities(w io.Writer, d capabilitiesDoc) {
	fmt.Fprintf(w, "wsitools %s (%s %s/%s)\n\n", d.Version, d.Go, d.OS, d.Arch)
	var formats []string
	for _, f := range d.Formats {
		n := f.Name
		switch {
		case f.PathOnly:
			n += " (from a path)"
		case f.Fallback:
			n += " (fallback)"
		}
		formats = append(formats, n)
	}
	fmt.Fprintf(w, "Reads: %s\n\n", strings.Join(formats, ", "))
	var codecs []string
	for n := range d.Codecs {
		codecs = append(codecs, n)
	}
	sort.Strings(codecs)
	fmt.Fprintln(w, "Codecs (encode / decode in this build):")
	yn := func(b bool) string {
		if b {
			return "yes"
		}
		return "no"
	}
	for _, n := range codecs {
		c := d.Codecs[n]
		fmt.Fprintf(w, "  %-10s %-4s %s\n", n, yn(c.Encode), yn(c.Decode))
	}
	fmt.Fprintln(w, "\nconvert --to targets:")
	for _, t := range convertTargets {
		e := d.Containers[t]
		fmt.Fprintf(w, "  %s\n", t)
		fmt.Fprintf(w, "    codecs:        %s\n", strings.Join(e.Codecs.Conformant, ", "))
		if len(e.Codecs.Nonconformant) > 0 {
			fmt.Fprintf(w, "    nonconformant: %s (with --allow-nonconformant)\n", strings.Join(e.Codecs.Nonconformant, ", "))
		}
		fmt.Fprintf(w, "    tile orders:   %s\n", strings.Join(e.TileOrders, ", "))
		lossless := "no"
		if len(e.LosslessCrop.SourceCodecs) > 0 {
			lossless = "from " + strings.Join(e.LosslessCrop.SourceCodecs, ", ") + " sources"
			if e.LosslessCrop.TileSize > 0 {
				lossless += fmt.Sprintf(" with %dpx tiles", e.LosslessCrop.TileSize)
			}
		}
		fmt.Fprintf(w, "    lossless crop: %s\n", lossless)
	}
	fmt.Fprintf(w, "\n--icc apply (color management): %s\n", yn(d.ICCApply))
	fmt.Fprintf(w, "\nCommands: %s\n", strings.Join(d.Commands, ", "))
}
