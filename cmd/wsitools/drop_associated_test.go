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

// TestCapabilitiesDropAssociated: every target takes every kind, but an
// SVS keeps its thumbnail (wsitools#197), so it doesn't list it
// (wsitools#264).
func TestCapabilitiesDropAssociated(t *testing.T) {
	doc := buildCapabilities(rootCmd)
	for _, target := range convertTargets {
		want := associatedKinds
		if target == "svs" {
			want = []string{"label", "overview", "macro", "map", "probability"}
		}
		if got := doc.Containers[target].DropAssociated; !slices.Equal(got, want) {
			t.Errorf("%s: drop_associated %v, want %v", target, got, want)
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
