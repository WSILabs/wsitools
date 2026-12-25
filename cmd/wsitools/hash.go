package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"io"
	"os"

	"github.com/spf13/cobra"
	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"

	"github.com/wsilabs/wsitools/internal/cliout"
	"github.com/wsilabs/wsitools/internal/source"
)

// stitchedLevel is the optional de-overlapped display-tile surface (wsireader
// ≥ v0.50.0, exposed by the opentile-backed source level). For an overlapping
// (stitched BIF) level it yields the canonical ceil(Size/TileSize) partition;
// for every other level it equals Grid/DecodedTile.
type stitchedLevel interface {
	StitchedGrid() image.Point
	StitchedTile(x, y int) (*decoder.Image, error)
}

var (
	hashMode    string
	hashJSON    *bool
	hashPyramid int
	hashZ       int
)

var hashCmd = &cobra.Command{
	Use:   "hash <file>",
	Short: "Content hash (file or pixel mode) — openslide-quickhash1 analog",
	Long: `Compute a SHA-256 hash of a slide file.

--mode file (default): SHA-256 of the file bytes — equivalent to
sha256sum. Cheap and works for every format.

--mode pixel: SHA-256 of the L0 image decoded to RGB, as tight rows from
top to bottom (the visible image only: no edge-tile padding, independent of
tile size or order). Two slides with the same L0 pixels hash the same, so a
lossless conversion keeps its hash. Errors cleanly if the L0 compression
isn't decodable. NOT byte-for-byte compatible with openslide's quickhash1
algorithm.

A slide with more than one plane (a Z-stack's focal planes, the pyramids
of a multi-image OME-TIFF or of a DICOM Z-stack beside its
extended-depth-of-field image) hashes every plane: sha256-pixel-v3 is the
SHA-256 of one line per plane, "p<pyramid> z<focal plane> <v2 hex>\n", in
pyramid then focal-plane order (--json lists each plane's v2 digest).
--pyramid and --z hash a single plane, as sha256-pixel-v2, so the digest
equals that of a convert of that plane.

The output prefix names the algorithm: sha256: (file), sha256-pixel-v2:
(pixel, one plane), sha256-pixel-v3: (pixel, every plane). wsitools before
0.28.1 printed sha256-pixel:, which hashed whole tiles in tile order
(padding included); those digests are not comparable. Before 0.37.0 a
multi-plane slide hashed only its default plane, as sha256-pixel-v2.`,
	Args: cobra.ExactArgs(1),
	RunE: runHash,
}

func init() {
	hashCmd.Flags().StringVar(&hashMode, "mode", "file", "hash mode: file|pixel")
	hashCmd.Flags().IntVar(&hashPyramid, "pyramid", 0,
		"With --mode pixel, hash one plane: the pyramid (see `info`); default every plane")
	hashCmd.Flags().IntVar(&hashZ, "z", source.NominalZ,
		"With --mode pixel, hash one plane: the focal plane, 0-based (see `info`); default the pyramid's nominal plane")
	hashJSON = cliout.RegisterJSONFlag(hashCmd)
	rootCmd.AddCommand(hashCmd)
}

type hashResult struct {
	// Prefix is the printed digest prefix (sha256 / sha256-pixel-v2): it names
	// the algorithm version, so JSON consumers can tell pixel schemes apart.
	Prefix    string `json:"prefix"`
	Algorithm string `json:"algorithm"`
	Mode      string `json:"mode"`
	Hex       string `json:"hex"`
	Path      string `json:"path"`
	// Planes lists each plane's v2 digest for a v3 (every-plane) hash.
	Planes []planeHash `json:"planes,omitempty"`
}

// planeHash is one plane's sha256-pixel-v2 digest in a v3 hash.
type planeHash struct {
	Pyramid       int     `json:"pyramid"`
	Z             int     `json:"z"`
	OffsetMicrons float64 `json:"offset_microns"`
	// FocalPlaneSpacingUnknown marks a plane of a Z-stack whose file gives
	// the planes' order but not their spacing; offset_microns is then 0.
	FocalPlaneSpacingUnknown bool `json:"focal_plane_spacing_unknown,omitempty"`
	// ExtendedDepthOfField marks a plane of an extended-depth-of-field
	// pyramid, an image composed from several focal planes.
	ExtendedDepthOfField bool   `json:"extended_depth_of_field,omitempty"`
	Hex                  string `json:"hex"`
}

func runHash(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	path := args[0]

	onePlane := cmd.Flags().Changed("pyramid") || cmd.Flags().Changed("z")
	if onePlane && hashMode != "pixel" {
		return fmt.Errorf("--pyramid and --z choose a plane to hash; they need --mode pixel")
	}

	switch hashMode {
	case "file":
		if fi, err := os.Stat(path); err == nil && fi.IsDir() {
			return fmt.Errorf("file-mode hash is undefined for a directory (e.g. a DICOM series); use --mode pixel for a content hash, or pass a single file")
		}
		h, err := hashFile(path)
		if err != nil {
			return err
		}
		return emitHash(cmd, hashResult{Prefix: "sha256", Algorithm: "sha256", Mode: "file", Hex: h, Path: path})
	case "pixel":
		var sel *source.PlaneSelection
		if onePlane {
			sel = &source.PlaneSelection{Pyramid: hashPyramid, Z: hashZ}
		}
		r, err := hashPixels(path, sel)
		if err != nil {
			return err
		}
		return emitHash(cmd, r)
	}
	return fmt.Errorf("--mode must be file or pixel, got %q", hashMode)
}

// The pixel-hash algorithms (see the command help): v2 hashes one plane,
// v3 every plane of a multi-plane slide.
const (
	pixelHashPrefix       = "sha256-pixel-v2"
	pixelHashPrefixPlanes = "sha256-pixel-v3"
)

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", source.OpenFailed(path, err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("hash file: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// hashPixels hashes the plane sel chooses (v2), or with sel nil every
// plane of the slide: v2 when it has one, else v3.
func hashPixels(path string, sel *source.PlaneSelection) (hashResult, error) {
	r := hashResult{Prefix: pixelHashPrefix, Algorithm: "sha256", Mode: "pixel", Path: path}

	// The source reads the selected plane (the default one when sel is nil),
	// and refuses a selection out of range or one that isn't RGB brightfield.
	if sel != nil {
		defer source.SelectPlane(source.DefaultSelection)
		source.SelectPlane(*sel)
	}
	src, slide, err := source.OpenWithSlide(path)
	if err != nil {
		return r, err
	}
	defer src.Close()

	var planes source.PlaneSet
	if sel == nil {
		planes = source.AllPlanes(slide)
	}
	if len(planes) <= 1 {
		r.Hex, err = hashL0Pixels(src)
		return r, err
	}
	r.Prefix = pixelHashPrefixPlanes
	all := sha256.New()
	for _, pl := range planes {
		v, err := source.PlaneView(src, pl.PlaneSelection)
		if err != nil {
			return r, fmt.Errorf("pyramid %d: %w", pl.Pyramid, err)
		}
		h, err := hashL0Pixels(v)
		if err != nil {
			return r, fmt.Errorf("pyramid %d, focal plane %d: %w", pl.Pyramid, pl.Z, err)
		}
		fmt.Fprintf(all, "p%d z%d %s\n", pl.Pyramid, pl.Z, h)
		r.Planes = append(r.Planes, planeHash{Pyramid: pl.Pyramid, Z: pl.Z, OffsetMicrons: pl.OffsetMicrons,
			FocalPlaneSpacingUnknown: pl.SpacingUnknown, ExtendedDepthOfField: pl.ExtendedDepthOfField, Hex: h})
	}
	r.Hex = hex.EncodeToString(all.Sum(nil))
	return r, nil
}

// hashL0Pixels is the sha256-pixel-v2 digest of the plane src reads.
func hashL0Pixels(src source.Source) (string, error) {
	levels := src.Levels()
	if len(levels) == 0 {
		return "", fmt.Errorf("no levels")
	}
	l0 := levels[0]
	h := sha256.New()
	size, pitch := l0.Size(), l0.TileSize()

	// Hash the canonical (de-overlapped) display image. For a stitched/overlapping
	// source (a Ventana BIF) StitchedGrid/StitchedTile composite the logical image
	// over the ceil(Size/TileSize) partition, so the pixel digest reflects the real
	// slide rather than the raw overlapping tile set; for every other format these
	// equal Grid/DecodedTile, leaving the digest unchanged.
	grid := l0.Grid()
	decode := l0.DecodedTile
	if sl, ok := l0.(stitchedLevel); ok {
		grid = sl.StitchedGrid()
		decode = sl.StitchedTile
	}

	if pitch.X <= 0 || pitch.Y <= 0 {
		return "", fmt.Errorf("level 0 has no tile size")
	}
	// Hash the visible image as tight RGB rows, top to bottom (wsitools#68):
	// decode one row of tiles, then write each image row across it, each tile
	// cropped to the image bounds. The digest is then independent of tile size,
	// tile order and edge-tile padding (and equals a whole-L0 region decode's).
	row := make([]*decoder.Image, grid.X)
	for ty := 0; ty < grid.Y; ty++ {
		y0 := ty * pitch.Y
		rows := min(pitch.Y, size.Y-y0)
		if rows <= 0 {
			break
		}
		for tx := 0; tx < grid.X; tx++ {
			// decode routes through wsireader's level-decode, which handles every
			// source compression (JPEG / JPEG 2000 / LZW / uncompressed / Deflate /
			// …), not just the JPEG/JP2K a standalone codec covers.
			img, err := decode(tx, ty)
			if errors.Is(err, wsireader.ErrSparseTile) {
				// A tile the file doesn't store (a sparse DICOM or IFE) reads
				// as background, white for the RGB planes hashed here, as a
				// region decode reads it.
				img, err = whiteTile(pitch), nil
			}
			if err != nil {
				return "", fmt.Errorf("decode tile (%d,%d): %w", tx, ty, err)
			}
			cols := min(pitch.X, size.X-tx*pitch.X)
			if cols > 0 && (img.Width < cols || img.Height < rows) {
				return "", fmt.Errorf("tile (%d,%d) decoded %dx%d, want at least %dx%d", tx, ty, img.Width, img.Height, cols, rows)
			}
			row[tx] = img
		}
		for y := 0; y < rows; y++ {
			for tx, img := range row {
				cols := min(pitch.X, size.X-tx*pitch.X)
				if cols <= 0 {
					break
				}
				off := y * img.Stride
				h.Write(img.Pix[off : off+cols*3])
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// whiteTile is a white RGB tile of size ts.
func whiteTile(ts image.Point) *decoder.Image {
	return &decoder.Image{Width: ts.X, Height: ts.Y, Stride: ts.X * 3, Format: decoder.RGB8,
		Pix: bytes.Repeat([]byte{0xFF}, ts.X*ts.Y*3)}
}

func emitHash(cmd *cobra.Command, r hashResult) error {
	return cliout.Render(*hashJSON, cmd.OutOrStdout(),
		func(w io.Writer) error {
			fmt.Fprintf(w, "%s:%s %s\n", r.Prefix, r.Hex, r.Path)
			return nil
		}, r)
}
