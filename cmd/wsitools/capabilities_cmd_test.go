package main

import (
	"encoding/json"
	"testing"

	"github.com/wsilabs/wsireader/tileorder"

	"github.com/wsilabs/wsitools/internal/codec"
)

// TestConvertTargetsHaveRunners keeps convertTargets equal to the targets
// convert dispatches: a target added to convertRunner but not the list (or
// the other way round) fails here.
func TestConvertTargetsHaveRunners(t *testing.T) {
	listed := map[string]bool{}
	for _, tg := range convertTargets {
		listed[tg] = true
		if convertRunner(tg) == nil {
			t.Errorf("convert --to %s is listed but has no runner", tg)
		}
		if len(containerCapabilities(tg).conformant) == 0 {
			t.Errorf("convert --to %s has no codecs in containerCapabilities", tg)
		}
	}
	// Every name a target could plausibly have: the source formats, codec
	// names and spellings of the containers.
	candidates := []string{
		"svs", "ndpi", "philips-tiff", "ome-tiff", "ome", "bif", "ife", "iris", "generic-tiff", "tiff", "tif",
		"leica-scn", "scn", "szi", "cog-wsi", "cog", "dicom", "dcm", "dzi", "mrxs", "png", "jpeg", "zarr", "ome-zarr",
	}
	for _, c := range candidates {
		if convertRunner(c) != nil && !listed[c] {
			t.Errorf("convert --to %s runs but isn't in convertTargets", c)
		}
	}
}

// TestCapabilitiesMatchValidation checks every container's codec lists
// against validateCodec, the check convert runs, and its tile orders
// against checkTileOrderForTarget.
func TestCapabilitiesMatchValidation(t *testing.T) {
	doc := buildCapabilities(rootCmd)
	if doc.Schema != capabilitiesSchema || doc.Version != Version {
		t.Errorf("schema %d version %s", doc.Schema, doc.Version)
	}
	if len(doc.Containers) != len(convertTargets) {
		t.Errorf("%d containers, want %d (convertTargets)", len(doc.Containers), len(convertTargets))
	}
	for _, tg := range convertTargets {
		e, ok := doc.Containers[tg]
		if !ok {
			t.Errorf("container %s missing", tg)
			continue
		}
		in := map[string]bool{}
		for _, c := range e.Codecs.Conformant {
			in[c] = true
			if _, err := validateCodec(tg, c, false); err != nil {
				t.Errorf("%s: conformant %s refused: %v", tg, c, err)
			}
		}
		for _, c := range e.Codecs.Nonconformant {
			in[c] = true
			if _, err := validateCodec(tg, c, false); err == nil {
				t.Errorf("%s: nonconformant %s accepted without --allow-nonconformant", tg, c)
			}
			if warn, err := validateCodec(tg, c, true); err != nil || warn == "" {
				t.Errorf("%s: nonconformant %s with --allow-nonconformant: %q, %v", tg, c, warn, err)
			}
		}
		for c := range doc.Codecs {
			if !in[c] {
				if _, err := validateCodec(tg, c, true); err == nil {
					t.Errorf("%s: %s accepted but not listed", tg, c)
				}
			}
		}
		orders := map[string]bool{}
		for _, o := range e.TileOrders {
			orders[o] = true
		}
		for _, o := range tileorder.Known() {
			if (checkTileOrderForTarget(tg, o) == nil) != orders[o] {
				t.Errorf("%s: tile order %s listed=%v disagrees with checkTileOrderForTarget", tg, o, orders[o])
			}
		}
	}
	for _, n := range codec.List() {
		if !doc.Codecs[n].Encode {
			t.Errorf("registered encoder %s reported as unavailable", n)
		}
	}
	if _, err := json.Marshal(doc); err != nil {
		t.Fatal(err)
	}
}
