package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"io"
	"os"

	"github.com/spf13/cobra"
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
	hashMode string
	hashJSON *bool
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

The output prefix names the algorithm: sha256: (file), sha256-pixel-v2:
(pixel). wsitools before 0.28.1 printed sha256-pixel:, which hashed whole
tiles in tile order (padding included); those digests are not comparable.`,
	Args: cobra.ExactArgs(1),
	RunE: runHash,
}

func init() {
	hashCmd.Flags().StringVar(&hashMode, "mode", "file", "hash mode: file|pixel")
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
}

func runHash(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	path := args[0]

	switch hashMode {
	case "file":
		if fi, err := os.Stat(path); err == nil && fi.IsDir() {
			return fmt.Errorf("file-mode hash is undefined for a directory (e.g. a DICOM series); use --mode pixel for a content hash, or pass a single file")
		}
		h, err := hashFile(path)
		if err != nil {
			return err
		}
		return emitHash(cmd, "sha256", "file", h, path)
	case "pixel":
		h, err := hashL0Pixels(path)
		if err != nil {
			return err
		}
		return emitHash(cmd, "sha256", "pixel", h, path)
	}
	return fmt.Errorf("--mode must be file or pixel, got %q", hashMode)
}

// pixelHashPrefix names the pixel-hash algorithm (see the command help).
const pixelHashPrefix = "sha256-pixel-v2"

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("hash file: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func hashL0Pixels(path string) (string, error) {
	src, err := source.Open(path)
	if err != nil {
		return "", err
	}
	defer src.Close()
	levels := src.Levels()
	if len(levels) == 0 {
		return "", fmt.Errorf("no levels in %s", path)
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

func emitHash(cmd *cobra.Command, algorithm, mode, hexStr, path string) error {
	prefix := "sha256"
	if mode == "pixel" {
		prefix = pixelHashPrefix
	}
	r := hashResult{Prefix: prefix, Algorithm: algorithm, Mode: mode, Hex: hexStr, Path: path}
	return cliout.Render(*hashJSON, cmd.OutOrStdout(),
		func(w io.Writer) error {
			fmt.Fprintf(w, "%s:%s %s\n", r.Prefix, hexStr, path)
			return nil
		}, r)
}
