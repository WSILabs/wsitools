package main

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"

	"github.com/wsilabs/wsitools/internal/source"
)

// Package-level flag globals (cobra binds Var/IntVar/StringVar into
// these). Reset at test entry where mutation matters.
var (
	regionLevel   int
	regionRect    string
	regionX       int
	regionY       int
	regionW       int
	regionH       int
	regionPyramid int
	regionZ       int
	regionFormat  string
	regionOutput  string
	regionForce   bool
	regionMaxSize int
	regionICC     string
)

// resolveRect resolves the region rectangle from the region command's flags.
func resolveRect(cmd *cobra.Command) (x, y, w, h int, err error) {
	return resolveRectValues(cmd, regionRect, regionX, regionY, regionW, regionH)
}

var regionCmd = &cobra.Command{
	Use:   "region [flags] <slide>",
	Short: "Extract a rectangular pixel region from a slide as PNG",
	Long: `region extracts a rectangle of decoded pixels at a chosen
pyramid level and writes it as a PNG file.

Out-of-bounds regions are auto-clipped against the slide's level
dimensions; pixels outside the slide are white-filled.

--max-size N instead writes an image no larger than N pixels on its long
side, for any slide, whether or not it embeds a thumbnail: the region
(level-0 coordinates; the whole slide when no rectangle is given) is read
from the coarsest level that still has the detail and scaled down, never
up. It replaces --level.

  wsitools region --max-size 512 -o preview.png slide.svs`,
	Args: cobra.ExactArgs(1),
	RunE: runRegion,
}

func init() {
	regionCmd.Flags().IntVar(&regionLevel, "level", 0, "Pyramid level index")
	regionCmd.Flags().StringVar(&regionRect, "rect", "", "Region rectangle as X,Y,W,H (level coords)")
	regionCmd.Flags().IntVar(&regionX, "x", 0, "Region X (level coords)")
	regionCmd.Flags().IntVar(&regionY, "y", 0, "Region Y (level coords)")
	regionCmd.Flags().IntVar(&regionW, "w", 0, "Region width (level pixels)")
	regionCmd.Flags().IntVar(&regionH, "h", 0, "Region height (level pixels)")
	addPlaneFlags(regionCmd, &regionPyramid, &regionZ)
	// --image is the old name of --pyramid.
	regionCmd.Flags().IntVar(&regionPyramid, "image", 0, "Pyramid to read")
	_ = regionCmd.Flags().MarkDeprecated("image", "use --pyramid")
	regionCmd.Flags().StringVar(&regionFormat, "format", "rgb", "Output pixel format: rgb|rgba")
	regionCmd.Flags().StringVarP(&regionOutput, "output", "o", "", "Output PNG path")
	regionCmd.Flags().BoolVarP(&regionForce, "force", "f", false, "Overwrite existing output file")
	regionCmd.Flags().IntVar(&regionMaxSize, "max-size", 0,
		"write the region (level-0 coords; default the whole slide) scaled to at most N pixels on its long side, instead of a --level")
	addICCFlag(regionCmd, &regionICC)
	_ = regionCmd.MarkFlagRequired("output")
	rootCmd.AddCommand(regionCmd)
}

func runRegion(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	slidePath := args[0]

	// Early-fail validation (cheap; no file I/O).
	if !strings.HasSuffix(strings.ToLower(regionOutput), ".png") {
		return fmt.Errorf("--output: only PNG output is supported (got %q)", regionOutput)
	}
	if _, err := os.Stat(regionOutput); err == nil && !regionForce {
		return outputExists(regionOutput)
	}

	if cmd.Flags().Changed("image") && cmd.Flags().Changed("pyramid") {
		return fmt.Errorf("--image is the old name of --pyramid; pass only --pyramid")
	}

	iccChoice, err := parseICC(regionICC)
	if err != nil {
		return err
	}
	if regionMaxSize < 0 {
		return withCode(codeUsage, "", fmt.Errorf("--max-size must be positive"))
	}
	if regionMaxSize > 0 && cmd.Flags().Changed("level") {
		return withCode(codeUsage, "", fmt.Errorf("--max-size and --level are mutually exclusive (--max-size picks the level)"))
	}
	if regionMaxSize == 0 && !cmd.Flags().Changed("level") {
		return withCode(codeUsage, "", fmt.Errorf(`required flag(s) "level" not set (or give --max-size)`))
	}
	var x, y, w, h int
	if regionMaxSize == 0 || rectFlagsSet(cmd) {
		var err error
		if x, y, w, h, err = resolveRect(cmd); err != nil {
			return err
		}
	}

	// Open slide.
	slide, err := wsireader.OpenFile(slidePath)
	if err != nil {
		return source.OpenFailed(slidePath, err)
	}
	defer slide.Close()

	// Validate --pyramid, --z and --level against the opened slide.
	if err := refuseAll("region", regionPyramid, regionZ); err != nil {
		return err
	}
	plane, err := source.ResolvePlane(slide, source.PlaneSelection{Pyramid: regionPyramid, Z: regionZ})
	if err != nil {
		return err
	}
	if iccChoice, _, err = resolveICC(slide, iccChoice, os.Stderr); err != nil {
		return err
	}
	color := regionColor{slide: slide, choice: iccChoice}
	if regionMaxSize > 0 {
		return writeRegionMaxSize(plane, color, x, y, w, h, rectFlagsSet(cmd))
	}
	levels := plane.Levels
	if regionLevel < 0 || regionLevel >= len(levels) {
		return fmt.Errorf("--level %d out of range [0, %d)", regionLevel, len(levels))
	}

	// Decode options.
	var opts []wsireader.DecodeOption
	switch regionFormat {
	case "rgb":
		opts = append(opts, wsireader.WithFormat(decoder.RGB8))
	case "rgba":
		opts = append(opts, wsireader.WithFormat(decoder.RGBA8))
	default:
		return fmt.Errorf("--format: expected \"rgb\" or \"rgba\", got %q", regionFormat)
	}
	if color.choice == source.ColorSRGB {
		opts = append(opts, wsireader.WithSRGB())
	}

	// Read the region.
	lv, err := plane.Level(regionLevel)
	if err != nil {
		return fmt.Errorf("pyramid %d, focal plane %d, level %d: %w", plane.Pyramid().Index, plane.Z, regionLevel, err)
	}
	img, err := lv.ReadRegion(wsireader.Region{Origin: wsireader.Point{X: x, Y: y}, Size: wsireader.Size{W: w, H: h}}, opts...)
	if err != nil {
		return fmt.Errorf("reading region: %w", err)
	}

	// Encode + write.
	if err := writeDecoderImagePNG(img, regionOutput, color.profile()); err != nil {
		return fmt.Errorf("writing PNG: %w", err)
	}

	fmt.Fprintf(os.Stderr, "wrote %s (%dx%d, %s)\n", regionOutput, img.Width, img.Height, regionFormat)
	return nil
}

// regionColor is region's --icc choice for slide.
type regionColor struct {
	slide  *wsireader.Slide
	choice source.ColorChoice
}

// profile is the ICC profile the PNG embeds: the slide's under embed.
func (c regionColor) profile() []byte {
	if c.choice != source.ColorEmbed {
		return nil
	}
	return c.slide.ICCProfile()
}

// srgb is the slide that converts read pixels to sRGB under apply, else nil.
func (c regionColor) srgb() *wsireader.Slide {
	if c.choice != source.ColorSRGB {
		return nil
	}
	return c.slide
}

// writeDecoderImagePNG converts a *decoder.Image to a stdlib image
// type and writes it as PNG at path, with profile in an iCCP chunk when
// it isn't empty.
func writeDecoderImagePNG(img *decoder.Image, path string, profile []byte) error {
	var stdimg image.Image
	if img.Format == decoder.RGBA8 {
		// Zero-copy: NRGBA's pixel layout matches decoder.RGBA8
		// (R, G, B, A bytes per pixel).
		stdimg = &image.NRGBA{
			Pix:    img.Pix,
			Stride: img.Stride,
			Rect:   image.Rect(0, 0, img.Width, img.Height),
		}
	} else {
		// RGB → image.RGBA (which is 4 bytes/pixel; alpha=0xFF synthesized).
		rgba := image.NewRGBA(image.Rect(0, 0, img.Width, img.Height))
		for y := 0; y < img.Height; y++ {
			srcRow := img.Pix[y*img.Stride : y*img.Stride+img.Width*3]
			dstRow := rgba.Pix[y*rgba.Stride : y*rgba.Stride+img.Width*4]
			for x := 0; x < img.Width; x++ {
				dstRow[x*4+0] = srcRow[x*3+0]
				dstRow[x*4+1] = srcRow[x*3+1]
				dstRow[x*4+2] = srcRow[x*3+2]
				dstRow[x*4+3] = 0xFF
			}
		}
		stdimg = rgba
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, stdimg); err != nil {
		return err
	}
	data := buf.Bytes()
	if len(profile) > 0 {
		var err error
		if data, err = pngWithICC(data, profile); err != nil {
			return err
		}
	}
	return os.WriteFile(path, data, 0o644)
}

// writeRegionMaxSize writes the level-0 rectangle (the whole plane when
// !rectSet) scaled to fit regionMaxSize on its long side, never upscaled,
// read through readScaledRGB from the coarsest level with the detail
// (wsitools#124). The rectangle is clipped to the slide.
func writeRegionMaxSize(plane *wsireader.Plane, color regionColor, x, y, w, h int, rectSet bool) error {
	if regionFormat != "rgb" && regionFormat != "rgba" {
		return withCode(codeUsage, "", fmt.Errorf("--format: expected \"rgb\" or \"rgba\", got %q", regionFormat))
	}
	l0 := plane.Levels[0].Size
	if !rectSet {
		x, y, w, h = 0, 0, l0.W, l0.H
	}
	r := image.Rect(x, y, x+w, y+h).Intersect(image.Rect(0, 0, l0.W, l0.H))
	if r.Empty() {
		return withCode(codeUsage, "", fmt.Errorf("--rect %d,%d,%d,%d lies outside the %dx%d slide", x, y, w, h, l0.W, l0.H))
	}
	tw, th := thumbDims(r.Dx(), r.Dy(), regionMaxSize)
	rgb, err := readScaledRGB(plane, color.srgb(), wsireader.Region{Origin: wsireader.Point{X: r.Min.X, Y: r.Min.Y}, Size: wsireader.Size{W: r.Dx(), H: r.Dy()}}, tw, th, previewStripRows)
	if err != nil {
		return err
	}
	img := &decoder.Image{Width: tw, Height: th, Stride: tw * 3, Format: decoder.RGB8, Pix: rgb}
	if regionFormat == "rgba" {
		rgba := make([]byte, tw*th*4)
		for i := 0; i < tw*th; i++ {
			copy(rgba[i*4:i*4+3], rgb[i*3:i*3+3])
			rgba[i*4+3] = 0xFF
		}
		img = &decoder.Image{Width: tw, Height: th, Stride: tw * 4, Format: decoder.RGBA8, Pix: rgba}
	}
	if err := writeDecoderImagePNG(img, regionOutput, color.profile()); err != nil {
		return fmt.Errorf("writing PNG: %w", err)
	}
	level := 0
	if from := plane.BestLevelForDownsample(float64(r.Dx()) / float64(tw)); from != nil {
		level = from.Index
	}
	fmt.Fprintf(os.Stderr, "wrote %s (%dx%d, %s, from level %d of the %d,%d %dx%d region)\n",
		regionOutput, tw, th, regionFormat, level, r.Min.X, r.Min.Y, r.Dx(), r.Dy())
	return nil
}

// previewStripRows is the output rows region --max-size reads at a time:
// small, so a strip spans few source rows even at a large downscale and
// memory stays near one strip of the source level.
const previewStripRows = 16
