package streamwriter

import (
	"fmt"

	"github.com/wsilabs/wsitools/internal/tiff"
)

// Image is what Options.Describe sees of an image whose IFD is being
// written: its ImageDescription so far (from Options.ImageDescription on L0,
// or an ImageDescription in its ExtraTags), and L0's, with both sizes.
type Image struct {
	L0       bool   // the first image (L0)
	Type     string // its WSIImageType: "pyramid", "thumbnail", "label", ...
	Desc     string // its ImageDescription, "" for none
	L0Desc   string // L0's ImageDescription
	W, H     uint32 // its size
	L0W, L0H uint32 // L0's size
}

// description returns e's ImageDescription before Describe: an
// ImageDescription in its ExtraTags, else Options.ImageDescription on L0.
func (w *Writer) description(e *imageEntry, isL0 bool) string {
	for _, t := range e.extraTags() {
		if t.Tag == tiff.TagImageDescription {
			if s, ok := t.Value.(string); ok {
				return s
			}
		}
	}
	if isL0 {
		return w.imageDescription
	}
	return ""
}

func (e *imageEntry) extraTags() []tiff.RawTag {
	if e.levelSpec != nil {
		return e.levelSpec.ExtraTags
	}
	return e.strippedSpec.ExtraTags
}

func (e *imageEntry) size() (uint32, uint32) {
	if e.levelSpec != nil {
		return e.levelSpec.ImageWidth, e.levelSpec.ImageHeight
	}
	return e.strippedSpec.Width, e.strippedSpec.Height
}

func (e *imageEntry) imageType() string {
	if e.levelSpec != nil {
		return e.levelSpec.WSIImageType
	}
	return e.strippedSpec.WSIImageType
}

// addDescriptionAndExtras adds e's ImageDescription, passed through
// Options.Describe when set, then its other ExtraTags (and, on L0, the L0
// metadata besides the description).
func (w *Writer) addDescriptionAndExtras(b *tiff.EntryBuilder, e *imageEntry, isL0 bool) error {
	desc := w.description(e, isL0)
	if w.describe != nil && len(w.imgs) > 0 {
		l0 := w.imgs[0]
		im := Image{L0: isL0, Type: e.imageType(), Desc: desc, L0Desc: w.description(l0, true)}
		im.W, im.H = e.size()
		im.L0W, im.L0H = l0.size()
		desc = w.describe(im)
	}
	if desc != "" {
		b.AddASCII(tiff.TagImageDescription, desc)
	}
	if isL0 {
		w.addL0Metadata(b)
	}
	for _, et := range e.extraTags() {
		if et.Tag == tiff.TagImageDescription {
			continue
		}
		if err := b.AddRaw(et); err != nil {
			return fmt.Errorf("extra tag %d: %w", et.Tag, err)
		}
	}
	return nil
}
