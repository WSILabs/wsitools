// Command tile-verify checks a tile-copied slide against its source with
// internal/tileverify: every slot must hold the source tile, one blank tile
// or no tile, and replaced source tiles with content are listed.
//
//	go run ./scripts/qa/tile-verify SOURCE OUTPUT
//
// It exits 1 when a slot holds anything else.
package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/wsilabs/wsireader"
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"

	"github.com/wsilabs/wsitools/internal/tileverify"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: tile-verify SOURCE OUTPUT")
		os.Exit(2)
	}
	src, err := wsireader.OpenFile(os.Args[1])
	check(err)
	defer src.Close()
	out, err := wsireader.OpenFile(os.Args[2])
	check(err)
	defer out.Close()
	r, err := tileverify.Verify(context.Background(), src, out, tileverify.Options{})
	check(err)
	fmt.Printf("background %v\n", r.Background)
	for _, l := range r.Levels {
		var parts []string
		for k := tileverify.Copied; k <= tileverify.Failed; k++ {
			if n := l.Counts[k]; n > 0 {
				parts = append(parts, fmt.Sprintf("%s %d", k, n))
			}
		}
		fmt.Printf("level %d: %s", l.Index, strings.Join(parts, ", "))
		if len(l.Colors) > 0 {
			fmt.Printf("; blank colors %v", l.Colors)
		}
		if l.Counts[tileverify.Blank]+l.Counts[tileverify.Empty] > 0 {
			fmt.Printf("; most content replaced %.1f%%", 100*l.MaxContent)
		}
		fmt.Println()
		for _, s := range l.Problems {
			fmt.Printf("  %s at %d,%d: %s\n", s.Kind, s.X, s.Y, s.Detail)
		}
		if l.DroppedN > 0 {
			fmt.Printf("  %d replaced tiles had content, e.g.", l.DroppedN)
			for _, s := range l.Dropped[:min(5, len(l.Dropped))] {
				fmt.Printf(" %d,%d (%.0f%%)", s.X, s.Y, 100*s.Content)
			}
			fmt.Println()
		}
	}
	if !r.OK() {
		os.Exit(1)
	}
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
