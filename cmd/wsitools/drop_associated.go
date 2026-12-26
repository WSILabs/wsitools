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

// dropRefused reports whether target can't leave out associated images of
// kind alone: an SVS keeps its thumbnail, since SVS readers take the image
// after level 0 as the thumbnail, and would read the label as one.
func dropRefused(target, kind string) bool {
	return target == "svs" && kind == string(wsireader.AssociatedThumbnail)
}

// droppableKinds are the kinds --drop-associated takes for target
// (capabilities --json).
func droppableKinds(target string) []string {
	out := []string{}
	for _, k := range associatedKinds {
		if !dropRefused(target, k) {
			out = append(out, k)
		}
	}
	return out
}

// checkDropForTarget refuses a --drop-associated kind target can't leave
// out alone (dropRefused).
func checkDropForTarget(target string) error {
	for _, k := range associatedKinds {
		if source.AssociatedDropped(k) && dropRefused(target, k) {
			return withCode(codeUsage, "", fmt.Errorf("--drop-associated %s: an SVS can't leave out its thumbnail and keep its other associated images, since SVS readers take the image after level 0 as the thumbnail; use --no-associated to leave them all out", k))
		}
	}
	return nil
}
