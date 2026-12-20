package main

import (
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
dimensions; pixels outside the slide are white-filled.`,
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
	_ = regionCmd.MarkFlagRequired("level")
	_ = regionCmd.MarkFlagRequired("output")
	rootCmd.AddCommand(regionCmd)
}

func runRegion(cmd *cobra.Command, args []string) error {
	slidePath := args[0]

	// Early-fail validation (cheap; no file I/O).
	if !strings.HasSuffix(strings.ToLower(regionOutput), ".png") {
		return fmt.Errorf("--output: only PNG output is supported (got %q)", regionOutput)
	}
	if _, err := os.Stat(regionOutput); err == nil && !regionForce {
		return outputExists(regionOutput, "output exists; pass --force to overwrite (%q)", regionOutput)
	}

	if cmd.Flags().Changed("image") && cmd.Flags().Changed("pyramid") {
		return fmt.Errorf("--image is the old name of --pyramid; pass only --pyramid")
	}

	x, y, w, h, err := resolveRect(cmd)
	if err != nil {
		return err
	}

	// Open slide.
	slide, err := wsireader.OpenFile(slidePath)
	if err != nil {
		return fmt.Errorf("opening slide %q: %w", slidePath, err)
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
	if err := writeDecoderImagePNG(img, regionOutput); err != nil {
		return fmt.Errorf("writing PNG: %w", err)
	}

	fmt.Fprintf(os.Stderr, "wrote %s (%dx%d, %s)\n", regionOutput, img.Width, img.Height, regionFormat)
	return nil
}

// writeDecoderImagePNG converts a *decoder.Image to a stdlib image
// type and writes it as PNG at path.
func writeDecoderImagePNG(img *decoder.Image, path string) error {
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

	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, stdimg)
}
