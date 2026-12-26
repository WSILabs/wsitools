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
	if err := checkDropForTarget("svs"); err != nil {
		t.Errorf("svs without the thumbnail dropped: %v", err)
	}
	reset()
	if source.AssociatedDropped("label") {
		t.Error("reset left label dropped")
	}

	reset, err = applyDropAssociated([]string{"thumbnail"}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer reset()
	if err := checkDropForTarget("svs"); err == nil || !strings.Contains(err.Error(), "--no-associated") {
		t.Errorf("svs, thumbnail dropped: %v", err)
	}
	if err := checkDropForTarget("tiff"); err != nil {
		t.Errorf("tiff, thumbnail dropped: %v", err)
	}
}

// TestCapabilitiesDropAssociated: capabilities lists, per target, the kinds
// --drop-associated takes there, from the check the commands run.
func TestCapabilitiesDropAssociated(t *testing.T) {
	doc := buildCapabilities(rootCmd)
	for _, target := range convertTargets {
		got := doc.Containers[target].DropAssociated
		for _, k := range associatedKinds {
			if slices.Contains(got, k) == dropRefused(target, k) {
				t.Errorf("%s: drop_associated %v disagrees with the check for %s", target, got, k)
			}
		}
	}
	if slices.Contains(doc.Containers["svs"].DropAssociated, "thumbnail") {
		t.Error("svs lists thumbnail")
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
