package main

import (
	"fmt"
	"slices"
	"strings"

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
	if len(kinds) == 0 {
		return func() {}, nil
	}
	if noAll {
		return nil, withCode(codeUsage, "", fmt.Errorf("--drop-associated and --no-associated can't be used together: --no-associated leaves out every associated image"))
	}
	for _, k := range kinds {
		if !slices.Contains(associatedKinds, k) {
			return nil, withCode(codeUsage, "", fmt.Errorf("--drop-associated: unknown associated image %q (want %s)", k, strings.Join(associatedKinds, ", ")))
		}
	}
	source.DropAssociated(kinds)
	return func() { source.DropAssociated(nil) }, nil
}

// droppableKinds are the kinds --drop-associated takes for target
// (capabilities --json): every kind. Leaving out an SVS's thumbnail gets it
// one rendered from the pyramid, since SVS readers take the image after
// level 0 as the thumbnail (wsitools#197).
func droppableKinds(target string) []string {
	return append([]string{}, associatedKinds...)
}
