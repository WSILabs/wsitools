// Command sparsify-plan runs sparsify's tile decisions (internal/sparsify) on
// slides and reports what would be dropped, without writing a slide. For each
// slide it also writes a review image: a thumbnail with the dropped level-0
// tiles tinted blue and the tiles the check rescued outlined in red, to check
// by eye that no tissue is dropped.
//
//	go run ./scripts/qa/sparsify-plan -out review/ slide1.svs dicom-dir/ ...
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"

	"github.com/wsilabs/wsitools/internal/sparsify"
)

func main() {
	out := flag.String("out", "", "directory for the review images (none if empty)")
	check := flag.String("check", "all", "check mode: all, near or off")
	margin := flag.Int("margin", 1, "level-0 tiles kept around the mask")
	workers := flag.Int("workers", 0, "decode workers (0: one per CPU)")
	flag.Parse()
	c, err := sparsify.ParseCheck(*check)
	if err != nil {
		log.Fatal(err)
	}
	if *out != "" {
		if err := os.MkdirAll(*out, 0o755); err != nil {
			log.Fatal(err)
		}
	}
	fmt.Println("| slide | background | threshold | level 0 dropped | all levels dropped | bytes saved | checked | rescued | seconds |")
	fmt.Println("|---|---|---|---|---|---|---|---|---|")
	for _, p := range flag.Args() {
		fmt.Println(run(p, sparsify.Options{Margin: *margin, Check: c, Workers: *workers}, *out))
	}
}

func name(p string) string {
	p = filepath.ToSlash(p)
	if i := strings.Index(p, "idc-compat/"); i >= 0 {
		return "IDC " + strings.SplitN(p[i+len("idc-compat/"):], "/", 2)[0]
	}
	return filepath.Base(p)
}

func run(p string, o sparsify.Options, out string) string {
	n := name(p)
	s, err := wsireader.OpenFile(p)
	if err != nil {
		return fmt.Sprintf("| %s | error: %v |", n, err)
	}
	defer s.Close()
	pl := s.Default()
	t0 := time.Now()
	plan, err := sparsify.Make(context.Background(), pl, o)
	secs := time.Since(t0).Seconds()
	if err != nil {
		return fmt.Sprintf("| %s | error: %v | | | | | | | %.0f |", n, err, secs)
	}
	var dropped, total int
	var saved, stored int64
	known := true
	for i, lp := range plan.Levels {
		l := &pl.Levels[i]
		dropped += lp.DroppedN()
		total += len(lp.Dropped.Bits)
		var lvSaved, one int64
		for y := range l.Grid.H {
			for x := range l.Grid.W {
				loc, err := l.TileLocation(x, y)
				if err != nil {
					if !isSparse(err) {
						known = false
					}
					continue
				}
				stored += loc.Length
				if lp.Dropped.At(x, y) {
					lvSaved += loc.Length
					one = loc.Length
				}
			}
		}
		saved += max(0, lvSaved-one) // the shared tile stays
	}
	l0 := plan.Levels[0]
	bytes := "?"
	if known && stored > 0 {
		bytes = fmt.Sprintf("%.1f%% (%.0f of %.0f MB)", 100*float64(saved)/float64(stored), float64(saved)/1e6, float64(stored)/1e6)
	}
	thr := "mask"
	if plan.Detected {
		thr = fmt.Sprintf("%.1f on %dx%d", plan.Threshold, plan.DetectorW, plan.DetectorH)
	}
	if out != "" {
		if err := review(pl, plan, filepath.Join(out, n+".png")); err != nil {
			log.Printf("%s: review image: %v", n, err)
		}
	}
	bg := plan.Background
	return fmt.Sprintf("| %s | %d,%d,%d | %s | %.1f%% (%d) | %.1f%% | %s | %d | %d | %.0f |", n, bg[0], bg[1], bg[2], thr,
		100*float64(l0.DroppedN())/float64(len(l0.Dropped.Bits)), l0.DroppedN(),
		100*float64(dropped)/float64(total), bytes, plan.Checked, len(plan.Rescued), secs)
}

func isSparse(err error) bool { return errors.Is(err, wsireader.ErrSparseTile) }

// review writes a thumbnail with dropped level-0 tiles tinted blue and rescued
// tiles outlined in red.
func review(pl *wsireader.Plane, plan *sparsify.Plan, path string) error {
	img, err := pl.RenderThumbnail(wsireader.Size{W: 2048, H: 2048}, wsireader.WithFormat(decoder.RGB8))
	if err != nil {
		return err
	}
	w, h := img.Width, img.Height
	l0 := &pl.Levels[0]
	sx, sy := float64(w)/float64(l0.Size.W), float64(h)/float64(l0.Size.H)
	rgba := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			o := y*img.Stride + 3*x
			rgba.Set(x, y, color.RGBA{img.Pix[o], img.Pix[o+1], img.Pix[o+2], 255})
		}
	}
	rect := func(tx, ty int) (int, int, int, int) {
		x0 := int(float64(tx*l0.TileSize.W) * sx)
		y0 := int(float64(ty*l0.TileSize.H) * sy)
		x1 := int(float64(min((tx+1)*l0.TileSize.W, l0.Size.W))*sx + 0.999)
		y1 := int(float64(min((ty+1)*l0.TileSize.H, l0.Size.H))*sy + 0.999)
		return x0, y0, min(x1, w), min(y1, h)
	}
	d := plan.Levels[0].Dropped
	for ty := range d.H {
		for tx := range d.W {
			if !d.At(tx, ty) {
				continue
			}
			x0, y0, x1, y1 := rect(tx, ty)
			for y := y0; y < y1; y++ {
				for x := x0; x < x1; x++ {
					c := rgba.RGBAAt(x, y)
					rgba.SetRGBA(x, y, color.RGBA{c.R / 2, c.G / 2, uint8((int(c.B) + 255) / 2), 255})
				}
			}
		}
	}
	red := color.RGBA{255, 0, 0, 255}
	for _, r := range plan.Rescued {
		x0, y0, x1, y1 := rect(r.X, r.Y)
		x1, y1 = max(x1-1, x0), max(y1-1, y0)
		for x := x0; x <= x1; x++ {
			rgba.SetRGBA(x, y0, red)
			rgba.SetRGBA(x, y1, red)
		}
		for y := y0; y <= y1; y++ {
			rgba.SetRGBA(x0, y, red)
			rgba.SetRGBA(x1, y, red)
		}
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := png.Encode(f, rgba); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
