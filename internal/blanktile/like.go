package blanktile

import (
	"fmt"

	"github.com/wsilabs/wsireader/decoder"

	"github.com/wsilabs/wsitools/internal/codec"
)

// likeKnobs are the encoder settings Like starts from, per codec: lossless
// where the encoder has it, so the tile decodes to exactly its color.
var likeKnobs = map[string]map[string]string{
	"jpeg2000": {"reversible": "1"},
	"htj2k":    {"q": "100"},
	"webp":     {"lossless": "true"},
	"avif":     {"q": "100"},
	"jpegxl":   {"q": "100"},
}

// likeTolerance is how far a decoded sample of a Like tile may be from its
// color: the YCbCr round trip of JPEG 2000's Aperio-33003 framing, and
// AVIF's 4:2:0 at its best quality, are a level or two off.
const likeTolerance = 3

// Like returns a w×h tile of color c for a level whose tiles are copied
// verbatim and stored with codec name (jpeg2000, htj2k, webp, avif or
// jpegxl), made to decode as sample, one of the level's own tiles, does.
//
// It is encoded by wsitools' encoder for the codec. A JPEG 2000 sample that
// decodes as YCbCr (no MCT: the Aperio-33003 convention, which readers that
// go by the TIFF compression code also apply) gets a YCbCr tile with the
// sample's chroma subsampling; otherwise an RGB tile with the MCT. The other
// codecs carry their color in the codestream.
//
// The tile is then checked against sample: where the codec's decoder reads
// headers (JPEG 2000, HTJ2K, JPEG XL), its header must report the same
// components, bit depth and decoded colorspace (for JPEG 2000, the same
// chroma subsampling too); and it must decode to c. A tile that doesn't is
// ErrUnsupported, rather than a blank tile that reads as another color.
func Like(name string, w, h int, sample []byte, c RGB) ([]byte, error) {
	base, ok := likeKnobs[name]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnsupported, name)
	}
	fac, ok := decoder.Get(name)
	if !ok {
		return nil, fmt.Errorf("%w: no %s decoder in this build", ErrUnsupported, name)
	}
	// WebP and AVIF carry their color in the codestream, and their decoders
	// read no header without decoding: the decode check below is theirs.
	insp, hasHeader := fac.(decoder.CodestreamInspector)
	var want decoder.CodestreamInfo
	if hasHeader {
		var err error
		if want, err = insp.Inspect(sample); err != nil {
			return nil, fmt.Errorf("%w: %s sample tile: %v", ErrUnsupported, name, err)
		}
		if want.Components != 3 || want.BitDepth != 8 {
			return nil, fmt.Errorf("%w: %s tiles of %d components at %d bits (want 3 at 8)", ErrUnsupported, name, want.Components, want.BitDepth)
		}
	}

	knobs := make(map[string]string, len(base)+2)
	for k, v := range base {
		knobs[k] = v
	}
	if name == "jpeg2000" && want.DecodedColorSpace == decoder.ColorYCbCr {
		knobs["colorspace"] = "ycbcr"
		switch want.ChromaSubsampling {
		case decoder.Subsampling422:
			knobs["subsampling"] = "422"
		case decoder.Subsampling420:
			knobs["subsampling"] = "420"
		case decoder.Subsampling440:
			knobs["subsampling"] = "440"
		}
	}
	efac, err := codec.Lookup(name)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnsupported, err)
	}
	enc, err := efac.NewEncoder(codec.LevelGeometry{TileWidth: w, TileHeight: h, PixelFormat: codec.PixelFormatRGB8}, codec.Quality{Knobs: knobs})
	if err != nil {
		return nil, fmt.Errorf("%w: %s encoder: %v", ErrUnsupported, name, err)
	}
	defer enc.Close()
	tile, err := Encode(enc, w, h, c)
	if err != nil {
		return nil, err
	}

	if hasHeader {
		got, err := insp.Inspect(tile)
		if err != nil {
			return nil, fmt.Errorf("blanktile: %s blank tile: %w", name, err)
		}
		if got.Components != want.Components || got.BitDepth != want.BitDepth || got.DecodedColorSpace != want.DecodedColorSpace ||
			(name == "jpeg2000" && got.ChromaSubsampling != want.ChromaSubsampling) {
			return nil, fmt.Errorf("%w: can't frame a %s tile like the level's (%d components, %d bits, colorspace %v, subsampling %v; made %d, %d, %v, %v)",
				ErrUnsupported, name, want.Components, want.BitDepth, want.DecodedColorSpace, want.ChromaSubsampling,
				got.Components, got.BitDepth, got.DecodedColorSpace, got.ChromaSubsampling)
		}
	}
	if err := decodesTo(fac, tile, w, h, c); err != nil {
		return nil, fmt.Errorf("%w: %s blank tile %v", ErrUnsupported, name, err)
	}
	return tile, nil
}

// decodesTo checks that tile decodes to a w×h image of color c.
func decodesTo(fac decoder.Factory, tile []byte, w, h int, c RGB) error {
	d := fac.New()
	defer d.Close()
	img, err := d.Decode(tile, decoder.DecodeOptions{Format: decoder.RGB8})
	if err != nil {
		return fmt.Errorf("doesn't decode: %v", err)
	}
	if img.Width != w || img.Height != h {
		return fmt.Errorf("decodes %dx%d, want %dx%d", img.Width, img.Height, w, h)
	}
	for y := range h {
		row := img.Pix[y*img.Stride : y*img.Stride+w*3]
		for i, v := range row {
			if d := int(v) - int(c[i%3]); d > likeTolerance || d < -likeTolerance {
				return fmt.Errorf("decodes to %v at (%d,%d), want %v", row[i-i%3:i-i%3+3], i/3, y, c)
			}
		}
	}
	return nil
}
