package source

import (
	"errors"
	"sync/atomic"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
)

// ColorChoice is what the write commands do with the source's ICC profile
// (--icc; wsitools#134).
type ColorChoice int32

const (
	// ColorEmbed keeps the pixels and writes the source's profile: the
	// default.
	ColorEmbed ColorChoice = iota
	// ColorIgnore keeps the pixels and writes no profile.
	ColorIgnore
	// ColorSRGB converts the pyramid's pixels from the source's profile to
	// sRGB and writes no profile. The associated images the profile
	// describes (wsireader's ColorSourceSlide: an Aperio thumbnail) are
	// converted too; the others are copied.
	ColorSRGB
)

func (c ColorChoice) String() string {
	switch c {
	case ColorIgnore:
		return "ignore"
	case ColorSRGB:
		return "apply"
	}
	return "embed"
}

var colorChoice atomic.Int32

// SelectColor sets the write commands' ICC choice for the rest of the
// command. Commands set it at their entry and reset it to ColorEmbed when
// they finish, as with SelectPlane.
func SelectColor(c ColorChoice) { colorChoice.Store(int32(c)) }

// WriteColor is the ICC choice in force.
func WriteColor() ColorChoice { return ColorChoice(colorChoice.Load()) }

// WriteSRGB reports whether the write commands convert pyramid pixels to
// sRGB (--icc apply on a source with a profile).
func WriteSRGB() bool { return WriteColor() == ColorSRGB }

// WriteICC is the profile a write command stores for pixels described by
// profile: profile itself with ColorEmbed, nil otherwise (ignored, or the
// pixels were converted to sRGB).
func WriteICC(profile []byte) []byte {
	if WriteColor() != ColorEmbed {
		return nil
	}
	return profile
}

// OwnICCProfiler is implemented by an associated image read from a slide:
// OwnICC is the ICC profile the source stores on that image itself (a DICOM
// associated instance's ICC Profile, a TIFF associated IFD's tag 34675), or
// nil when it stores none. The slide's profile doesn't count: it describes
// the pyramid. Images wsitools builds itself don't implement it.
type OwnICCProfiler interface {
	OwnICC() []byte
}

// WriteAssociated is the slide's associated images that the write commands
// carry: KeptAssociated, with the ones the slide's profile describes
// converted to sRGB under ColorSRGB.
func WriteAssociated(s *wsireader.Slide) []wsireader.AssociatedImage {
	as := KeptAssociated(s.AssociatedImages())
	if !WriteSRGB() {
		return as
	}
	out := make([]wsireader.AssociatedImage, len(as))
	for i, a := range as {
		out[i] = srgbAssociated(s, a)
	}
	return out
}

// srgbAssociated is a, decoded to sRGB, when the slide's profile describes
// it; else a.
func srgbAssociated(s *wsireader.Slide, a wsireader.AssociatedImage) wsireader.AssociatedImage {
	if c, _ := s.AssociatedColor(a); c != wsireader.ColorSourceSlide {
		return a
	}
	return &srgbAssoc{AssociatedImage: a, slide: s}
}

// errConverted refuses a verbatim copy of an associated image converted to
// sRGB: its stored bytes hold the unconverted pixels.
var errConverted = errors.New("converted to sRGB: no stored bytes to copy")

// srgbAssoc is an associated image that the slide's profile describes,
// converted to sRGB. Writers copy an associated image's stored bytes when
// they can; this one offers none, so they decode it instead.
type srgbAssoc struct {
	wsireader.AssociatedImage
	slide *wsireader.Slide
}

func (a *srgbAssoc) Bytes() ([]byte, error) { return nil, errConverted }

func (a *srgbAssoc) Encoding() (wsireader.AssociatedEncoding, bool) {
	return wsireader.AssociatedEncoding{}, false
}

func (a *srgbAssoc) IFDOffset() (int64, bool) { return 0, false }

// Decode decodes the image and converts it with the slide's profile, which
// AssociatedColor says describes it.
func (a *srgbAssoc) Decode(opts decoder.DecodeOptions) (*decoder.Image, error) {
	img, err := a.AssociatedImage.Decode(opts)
	if err != nil {
		return nil, err
	}
	a.slide.ToSRGB(img)
	return img, nil
}
