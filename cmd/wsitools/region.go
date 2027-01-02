package main

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"

	"github.com/spf13/cobra"
	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	otresample "github.com/wsilabs/wsireader/resample"

	"github.com/wsilabs/wsitools/internal/source"
)

// Package-level flag globals (cobra binds Var/IntVar/StringVar into
// these). Reset at test entry where mutation matters.
var (
	regionLevel    int
	regionRect     string
	regionX        int
	regionY        int
	regionW        int
	regionH        int
	regionPyramid  int
	regionZ        int
	regionFormat   string
	regionOutput   string
	regionForce    bool
	regionMaxSize  int
	regionScale    float64
	regionSize     string
	regionQuality  int
	regionResample string
	regionICC      string
)

// resolveRect resolves the region rectangle from the region command's flags.
func resolveRect(cmd *cobra.Command) (x, y, w, h int, err error) {
	return resolveRectValues(cmd, regionRect, regionX, regionY, regionW, regionH)
}

var regionCmd = &cobra.Command{
	Use:   "region [flags] <slide>",
	Short: "Extract a rectangular pixel region from a slide as PNG, JPEG or TIFF",
	Long: `region extracts a rectangle of decoded pixels and writes it as one flat
image: PNG, JPEG or TIFF, by the output's extension (.png, .jpg, .tif).

With --level N it reads the rectangle (in that level's coordinates) at
that level's own scale. Out-of-bounds regions are auto-clipped against
the slide's level dimensions; pixels outside the slide are white-filled.

--scale S, --size W[,H] and --max-size N instead take the rectangle in
level-0 coordinates (the whole slide when no rectangle is given) and
write it at any size, scaled down, never up: --scale by a factor
(0.3 = 30%), --size to a width (the height keeping the aspect) or a
width and height, --max-size to at most N pixels on the long side. They
read from the coarsest level that still has the detail. Without --resample,
a power-of-2 reduction of JPEG or JPEG 2000 tiles is the decoder's own
(faster, and close to an area average), and other scales an area average.
--resample chooses the filter, used at every scale: area (an exact area
average), lanczos, bilinear or nearest.

  wsitools region --max-size 512 -o preview.png slide.svs
  wsitools region --rect 10000,8000,4096,4096 --scale 0.3 -o roi.jpg slide.svs
  wsitools region --rect 10000,8000,4096,4096 --size 1000 -o roi.tif slide.svs`,
	Args: cobra.ExactArgs(1),
	RunE: runRegion,
}

func init() {
	regionCmd.Flags().IntVar(&regionLevel, "level", 0, "Pyramid level index")
	regionCmd.Flags().StringVar(&regionRect, "rect", "", "Region rectangle as X,Y,W,H (level coords; level 0 with --scale, --size or --max-size)")
	regionCmd.Flags().IntVar(&regionX, "x", 0, "Region X (level coords)")
	regionCmd.Flags().IntVar(&regionY, "y", 0, "Region Y (level coords)")
	regionCmd.Flags().IntVar(&regionW, "w", 0, "Region width (level pixels)")
	regionCmd.Flags().IntVar(&regionH, "h", 0, "Region height (level pixels)")
	addPlaneFlags(regionCmd, &regionPyramid, &regionZ)
	// --image is the old name of --pyramid.
	regionCmd.Flags().IntVar(&regionPyramid, "image", 0, "Pyramid to read")
	_ = regionCmd.Flags().MarkDeprecated("image", "use --pyramid")
	regionCmd.Flags().StringVar(&regionFormat, "format", "rgb", "Output pixel format: rgb|rgba (rgba: PNG and TIFF)")
	regionCmd.Flags().StringVarP(&regionOutput, "output", "o", "", "Output path: .png, .jpg (.jpeg) or .tif (.tiff)")
	regionCmd.Flags().BoolVarP(&regionForce, "force", "f", false, "Overwrite existing output file")
	regionCmd.Flags().IntVar(&regionMaxSize, "max-size", 0,
		"write the region (level-0 coords; default the whole slide) scaled to at most N pixels on its long side, instead of a --level")
	regionCmd.Flags().Float64Var(&regionScale, "scale", 0,
		"write the region (level-0 coords; default the whole slide) scaled by S, more than 0 and at most 1 (0.3 = 30%), instead of a --level")
	regionCmd.Flags().StringVar(&regionSize, "size", "",
		"write the region (level-0 coords; default the whole slide) at W pixels wide (the height keeping the aspect) or W,H, never larger than the region, instead of a --level")
	regionCmd.Flags().IntVar(&regionQuality, "quality", 90, "JPEG quality 1..100 (JPEG output only)")
	regionCmd.Flags().StringVar(&regionResample, "resample", "area",
		"filter for --scale, --size and --max-size: area (exact area average), lanczos (sharper, can ring at edges), bilinear or nearest;\n"+
			"given, it is used even where a power-of-2 reduction would otherwise be the JPEG/JPEG 2000 decoder's own")
	addICCFlag(regionCmd, &regionICC)
	_ = regionCmd.MarkFlagRequired("output")
	rootCmd.AddCommand(regionCmd)
}

func runRegion(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	slidePath := args[0]

	// Early-fail validation (cheap; no file I/O).
	kind, err := regionOutputKind(regionOutput)
	if err != nil {
		return err
	}
	if _, err := os.Stat(regionOutput); err == nil && !regionForce {
		return outputExists(regionOutput)
	}

	if cmd.Flags().Changed("image") && cmd.Flags().Changed("pyramid") {
		return fmt.Errorf("--image is the old name of --pyramid; pass only --pyramid")
	}
	if regionFormat != "rgb" && regionFormat != "rgba" {
		return withCode(codeUsage, "", fmt.Errorf("--format: expected \"rgb\" or \"rgba\", got %q", regionFormat))
	}
	if regionFormat == "rgba" && kind == regionJPEG {
		return withCode(codeUsage, "", errors.New("--format rgba: JPEG has no alpha; write a .png or .tif"))
	}
	if cmd.Flags().Changed("quality") {
		if kind != regionJPEG {
			return withCode(codeUsage, "", errors.New("--quality applies to JPEG output (.jpg)"))
		}
		if regionQuality < 1 || regionQuality > 100 {
			return withCode(codeUsage, "", fmt.Errorf("--quality must be 1..100, got %d", regionQuality))
		}
	}

	iccChoice, err := parseICC(regionICC)
	if err != nil {
		return err
	}
	kernel, err := regionResampleKernel(regionResample)
	if err != nil {
		return err
	}
	if regionMaxSize < 0 {
		return withCode(codeUsage, "", fmt.Errorf("--max-size must be positive"))
	}
	var modes []string
	for _, f := range []string{"level", "max-size", "scale", "size"} {
		if cmd.Flags().Changed(f) {
			modes = append(modes, "--"+f)
		}
	}
	switch {
	case len(modes) == 0:
		return withCode(codeUsage, "", fmt.Errorf(`required flag(s) "level" not set (or give --scale, --size or --max-size)`))
	case len(modes) > 1:
		return withCode(codeUsage, "", fmt.Errorf("%s and %s are mutually exclusive (--scale, --size and --max-size pick the level)", modes[0], modes[1]))
	}
	scaled := modes[0] != "--level"
	if !scaled && cmd.Flags().Changed("resample") {
		return withCode(codeUsage, "", errors.New("--resample applies to --scale, --size and --max-size; --level reads the level as stored"))
	}
	var x, y, w, h int
	if !scaled || rectFlagsSet(cmd) {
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
	out := regionOut{kind: kind, color: regionColor{slide: slide, choice: iccChoice}, quality: regionQuality}
	if scaled {
		return writeRegionScaled(cmd, plane, out, kernel, x, y, w, h, rectFlagsSet(cmd))
	}
	levels := plane.Levels
	if regionLevel < 0 || regionLevel >= len(levels) {
		return fmt.Errorf("--level %d out of range [0, %d)", regionLevel, len(levels))
	}
	if err := checkRegionFits(kind, w, h, out.samples()); err != nil {
		return err
	}

	// Decode options.
	opts := []wsireader.DecodeOption{wsireader.WithFormat(decoder.RGB8)}
	if regionFormat == "rgba" {
		opts = []wsireader.DecodeOption{wsireader.WithFormat(decoder.RGBA8)}
	}
	if out.color.choice == source.ColorSRGB {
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
	if err := out.write(img); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "wrote %s (%dx%d, %s)\n", regionOutput, img.Width, img.Height, regionFormat)
	return nil
}

// regionOut is how region writes its image: the format, the --icc
// choice and JPEG's quality.
type regionOut struct {
	kind    regionKind
	color   regionColor
	quality int
}

// samples is the output's samples per pixel (--format).
func (o regionOut) samples() int {
	if regionFormat == "rgba" {
		return 4
	}
	return 3
}

func (o regionOut) write(img *decoder.Image) error {
	if err := writeRegionImage(img, o.kind, regionOutput, o.color.profile(), o.quality); err != nil {
		return fmt.Errorf("writing %s: %w", o.kind, err)
	}
	return nil
}

// regionColor is region's --icc choice for slide.
type regionColor struct {
	slide  *wsireader.Slide
	choice source.ColorChoice
}

// profile is the ICC profile the image embeds: the slide's under embed.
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

// writeRegionScaled writes the level-0 rectangle (the whole plane when
// !rectSet), clipped to the slide, scaled down to the size --scale, --size
// or --max-size gives, never up (wsitools#124, #137). It reads through
// readScaledRGB from the coarsest level with the detail, filtering with
// kernel (--resample).
func writeRegionScaled(cmd *cobra.Command, plane *wsireader.Plane, out regionOut, kernel otresample.Kernel, x, y, w, h int, rectSet bool) error {
	l0 := plane.Levels[0].Size
	if !rectSet {
		x, y, w, h = 0, 0, l0.W, l0.H
	}
	r := image.Rect(x, y, x+w, y+h).Intersect(image.Rect(0, 0, l0.W, l0.H))
	if r.Empty() {
		return withCode(codeUsage, "", fmt.Errorf("--rect %d,%d,%d,%d lies outside the %dx%d slide", x, y, w, h, l0.W, l0.H))
	}
	var tw, th int
	var err error
	switch {
	case cmd.Flags().Changed("scale"):
		tw, th, err = regionScaledSize(regionScale, r.Dx(), r.Dy())
	case cmd.Flags().Changed("size"):
		tw, th, err = regionSizeOf(regionSize, r.Dx(), r.Dy())
	default:
		tw, th = thumbDims(r.Dx(), r.Dy(), regionMaxSize)
	}
	if err != nil {
		return err
	}
	if err := checkRegionFits(out.kind, tw, th, out.samples()); err != nil {
		return err
	}
	// With no --resample, a power-of-2 reduction of JPEG or JPEG 2000 tiles
	// is the decoder's own (IDCT scaling), which is fast and close to an
	// area average. An explicit --resample turns it off, so the filter it
	// names is the one used (wsitools#265).
	var opts []wsireader.StripOption
	if cmd.Flags().Changed("resample") {
		opts = append(opts, wsireader.WithStripIDCTScale(1))
	}
	rgb, err := readScaledRGB(plane, out.color.srgb(), kernel, wsireader.Region{Origin: wsireader.Point{X: r.Min.X, Y: r.Min.Y}, Size: wsireader.Size{W: r.Dx(), H: r.Dy()}}, tw, th, previewStripRows, opts...)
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
	if err := out.write(img); err != nil {
		return err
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
