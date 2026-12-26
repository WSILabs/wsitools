package source

import (
	"log/slog"
	"sort"
	"strings"
	"sync/atomic"

	"github.com/wsilabs/wsireader"
)

var (
	dropped atomic.Pointer[map[string]bool]
	// noted is set once the kinds the slide doesn't have are logged.
	noted atomic.Bool
)

// DropAssociated sets the associated image kinds (as AssociatedImage.Type
// names them: label, overview, thumbnail, ...) the write commands leave out,
// for the rest of the command (--drop-associated). A source's Associated
// then omits them, and so does KeptAssociated. Commands set it at their
// entry and reset it with DropAssociated(nil) when they finish, as with
// SelectPlane. A read-only source (OpenAnyWithSlide) lists every kind.
func DropAssociated(kinds []string) {
	noted.Store(false)
	if len(kinds) == 0 {
		dropped.Store(nil)
		return
	}
	m := make(map[string]bool, len(kinds))
	for _, k := range kinds {
		m[k] = true
	}
	dropped.Store(&m)
}

// AssociatedDropped reports whether the write commands leave out associated
// images of kind (DropAssociated).
func AssociatedDropped(kind string) bool {
	if p := dropped.Load(); p != nil {
		return (*p)[kind]
	}
	return false
}

// KeptAssociated is as, less the kinds the write commands leave out
// (DropAssociated), for a writer that reads a slide's associated images
// directly rather than through a Source.
func KeptAssociated(as []wsireader.AssociatedImage) []wsireader.AssociatedImage {
	p := dropped.Load()
	if p == nil {
		return as
	}
	out := make([]wsireader.AssociatedImage, 0, len(as))
	has := map[string]bool{}
	for _, a := range as {
		has[string(a.Type())] = true
		if !AssociatedDropped(string(a.Type())) {
			out = append(out, a)
		}
	}
	if !noted.Swap(true) {
		var absent, held []string
		for k := range *p {
			if !has[k] {
				absent = append(absent, k)
			}
		}
		for k := range has {
			held = append(held, k)
		}
		if len(absent) > 0 {
			sort.Strings(absent)
			sort.Strings(held)
			slog.Info("--drop-associated: the slide has no associated image of these kinds", "kinds", strings.Join(absent, ","), "slide_has", strings.Join(held, ","))
		}
	}
	return out
}
