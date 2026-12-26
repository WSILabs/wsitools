package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/wsilabs/wsitools/internal/source"
)

func TestApplyDropAssociated(t *testing.T) {
	reset, err := applyDropAssociated(nil, true)
	if err != nil {
		t.Fatalf("no kinds with --no-associated: %v", err)
	}
	reset()
	if _, err := applyDropAssociated([]string{"label"}, true); err == nil || !strings.Contains(err.Error(), "can't be used together") {
		t.Errorf("with --no-associated: %v", err)
	}
	if _, err := applyDropAssociated([]string{"label", "barcode"}, false); err == nil || !strings.Contains(err.Error(), `"barcode"`) {
		t.Errorf("unknown kind: %v", err)
	}
	if source.AssociatedDropped("label") {
		t.Fatal("a refused --drop-associated left label dropped")
	}

	reset, err = applyDropAssociated([]string{"label", "overview"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !source.AssociatedDropped("label") || !source.AssociatedDropped("overview") || source.AssociatedDropped("thumbnail") {
		t.Error("dropped kinds aren't label and overview")
	}
	reset()
	if source.AssociatedDropped("label") {
		t.Error("reset left label dropped")
	}

}

// TestCapabilitiesDropAssociated: every target takes every kind; an SVS
// whose thumbnail is dropped gets one rendered from the pyramid
// (wsitools#197).
func TestCapabilitiesDropAssociated(t *testing.T) {
	doc := buildCapabilities(rootCmd)
	for _, target := range convertTargets {
		if got := doc.Containers[target].DropAssociated; !slices.Equal(got, associatedKinds) {
			t.Errorf("%s: drop_associated %v, want %v", target, got, associatedKinds)
		}
	}
}

func TestDropAssociatedFlags(t *testing.T) {
	for _, c := range []string{"convert", "transcode", "crop", "downsample", "sparsify", "depyramidize"} {
		cmd, _, err := rootCmd.Find([]string{c})
		if err != nil || cmd.Flags().Lookup("drop-associated") == nil {
			t.Errorf("%s has no --drop-associated", c)
		}
	}
}
