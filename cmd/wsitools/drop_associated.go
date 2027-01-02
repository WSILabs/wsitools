package main

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/spf13/pflag"
	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/source"
)

// associatedKinds are the kinds --drop-associated takes: the names info
// lists under "Associated images". An Aperio macro is an overview there.
var associatedKinds = []string{
	string(wsireader.AssociatedLabel), string(wsireader.AssociatedOverview),
	string(wsireader.AssociatedMacro), string(wsireader.AssociatedThumbnail),
	string(wsireader.AssociatedMap), string(wsireader.AssociatedProbability),
}

func addDropAssociatedFlag(f *pflag.FlagSet, dst *[]string) {
	f.StringSliceVar(dst, "drop-associated", nil,
		"leave out these associated images, named as info lists them ("+strings.Join(associatedKinds, ", ")+
			"), e.g. --drop-associated label or label,overview")
}

// applyDropAssociated checks the --drop-associated kinds and has the write
// commands leave them out (source.DropAssociated) until the returned reset
// is called. noAll is --no-associated, which leaves them all out.
func applyDropAssociated(kinds []string, noAll bool) (reset func(), err error) {
	if len(kinds) > 0 && noAll {
		return nil, withCode(codeUsage, "", fmt.Errorf("--drop-associated and --no-associated can't be used together: --no-associated leaves out every associated image"))
	}
	for _, k := range kinds {
		if !slices.Contains(associatedKinds, k) {
			return nil, withCode(codeUsage, "", fmt.Errorf("--drop-associated: unknown associated image %q (want %s)", k, strings.Join(associatedKinds, ", ")))
		}
	}
	source.DropAssociated(kinds)
	noAssociated.Store(noAll)
	svsThumbnailNoted.Store(false)
	return func() {
		source.DropAssociated(nil)
		noAssociated.Store(false)
	}, nil
}

var (
	// noAssociated is --no-associated, for the rest of the command
	// (applyDropAssociated).
	noAssociated atomic.Bool
	// svsThumbnailNoted is set once noteSVSThumbnailKept has printed.
	svsThumbnailNoted atomic.Bool
)

// noteSVSThumbnailKept says, once per command, that an SVS being written
// keeps a thumbnail although --drop-associated thumbnail or --no-associated
// asked to leave it out. SVS readers (ImageScope, tifffile) take page 1 as
// the thumbnail whatever it is, so without one they read the label or the
// first reduced level as the thumbnail (wsitools#197, wsitools#264). The
// kept thumbnail is rendered from the written pyramid, not the source's.
// A writer calls it where it renders that thumbnail.
func noteSVSThumbnailKept() {
	if !source.AssociatedDropped(string(wsireader.AssociatedThumbnail)) && !noAssociated.Load() {
		return
	}
	if svsThumbnailNoted.Swap(true) {
		return
	}
	fmt.Fprintln(os.Stderr, "note: an SVS always has a thumbnail, rendered here from the written pyramid: "+
		"SVS readers take the image after level 0 as the thumbnail, so without one they misread the label or the first reduced level")
}

// droppableKinds are the kinds --drop-associated takes for target
// (capabilities --json): every kind, less an SVS's thumbnail, which is
// kept (noteSVSThumbnailKept).
func droppableKinds(target string) []string {
	if target == "svs" {
		return slices.DeleteFunc(slices.Clone(associatedKinds), func(k string) bool {
			return k == string(wsireader.AssociatedThumbnail)
		})
	}
	return append([]string{}, associatedKinds...)
}
