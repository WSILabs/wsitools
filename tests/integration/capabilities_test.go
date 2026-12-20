//go:build integration

package integration

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

type capabilitiesDoc struct {
	Schema int `json:"schema"`
	Codecs map[string]struct {
		Encode bool `json:"encode"`
		Decode bool `json:"decode"`
	} `json:"codecs"`
	Containers map[string]struct {
		Codecs struct {
			Conformant    []string `json:"conformant"`
			Nonconformant []string `json:"nonconformant"`
		} `json:"codecs"`
		TileOrders   []string `json:"tile_orders"`
		LosslessCrop struct {
			SourceCodecs []string `json:"source_codecs"`
			TileSize     int      `json:"tile_size"`
		} `json:"lossless_crop"`
	} `json:"containers"`
}

func listHas(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// TestCapabilitiesAgreeWithConvert runs convert as capabilities --json says
// it can and can't: every encodable conformant codec of every container
// converts, an unlisted codec and an unlisted tile order are refused, and a
// lossless crop of a JPEG source with 240px tiles succeeds exactly where
// capabilities allows it.
func TestCapabilitiesAgreeWithConvert(t *testing.T) {
	bin := buildOnce(t)
	src := filepath.Join(testdir(t), "svs", "CMU-1-Small-Region.svs") // JPEG, 240px tiles
	out, err := exec.Command(bin, "capabilities", "--json").Output()
	if err != nil {
		t.Fatal(err)
	}
	var doc capabilitiesDoc
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Schema != 1 || len(doc.Containers) == 0 {
		t.Fatalf("schema %d, %d containers", doc.Schema, len(doc.Containers))
	}
	dir := t.TempDir()
	n := 0
	run := func(args ...string) error {
		n++
		sub := filepath.Join(dir, fmt.Sprintf("o%d", n)) // DZI writes a sidecar per directory
		if err := os.Mkdir(sub, 0o755); err != nil {
			return err
		}
		args = append(args, "-o", filepath.Join(sub, "out"), src)
		b, err := exec.Command(bin, args...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("%v: %s", err, b)
		}
		return nil
	}
	for name, c := range doc.Containers {
		name, c := name, c
		t.Run(name, func(t *testing.T) {
			for _, codec := range c.Codecs.Conformant {
				if !doc.Codecs[codec].Encode {
					continue // not in this build
				}
				if err := run("convert", "--to", name, "--codec", codec); err != nil {
					t.Errorf("--codec %s, listed as conformant: %v", codec, err)
				}
			}
			for codec := range doc.Codecs {
				if !listHas(c.Codecs.Conformant, codec) && !listHas(c.Codecs.Nonconformant, codec) {
					if run("convert", "--to", name, "--codec", codec, "--allow-nonconformant") == nil {
						t.Errorf("--codec %s, not listed, was accepted", codec)
					}
				}
			}
			for _, o := range []string{"row-major", "column-major", "hilbert", "morton"} {
				if !listHas(c.TileOrders, o) && run("convert", "--to", name, "--tile-order", o) == nil {
					t.Errorf("--tile-order %s, not listed, was accepted", o)
				}
			}
			want := listHas(c.LosslessCrop.SourceCodecs, "jpeg") && (c.LosslessCrop.TileSize == 0 || c.LosslessCrop.TileSize == 240)
			err := run("convert", "--to", name, "--rect", "0,0,960,960", "--lossless")
			if want && err != nil {
				t.Errorf("lossless crop of a JPEG source, listed as possible: %v", err)
			}
			if !want && err == nil {
				t.Error("lossless crop of a 240px JPEG source accepted, but capabilities says no")
			}
		})
	}
}
