// Command sparsify-plan runs sparsify's tile decisions (internal/sparsify) on
// slides and reports what would be dropped, without writing a slide. For each
// slide it also writes a review image: a thumbnail with the dropped level-0
// tiles tinted blue, the tiles the check rescued outlined in red and the holes
// filled outlined in green, to check by eye that no tissue is dropped.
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
	"image/draw"
	"image/png"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"

	"github.com/wsilabs/wsitools/internal/sparsify"
)

func main() {
	out := flag.String("out", "", "directory for the review images (none if empty)")
	check := flag.String("check", "all", "check mode: all, near or off")
	margin := flag.Int("margin", 0, "level-0 tiles kept around the mask")
	sheet := flag.Int("sheet", 0, "with -out, also write a sheet of the N dropped tiles closest to the cutoff and the N rescued tiles closest to it")
	workers := flag.Int("workers", 0, "decode workers (0: one per CPU)")
	threshold := flag.Float64("threshold", 0, "detector ΔE threshold (0: automatic)")
	noDetector := flag.Bool("no-detector", false, "use an empty mask: the check alone decides")
	minObject := flag.Float64("min-object", 0, "smallest stained object that keeps a tile, µm² (0: the default)")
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
	fmt.Println("| slide | background | threshold | level 0 dropped | all levels dropped | bytes saved | checked | rescued | filled | seconds |")
	fmt.Println("|---|---|---|---|---|---|---|---|---|---|")
	for _, p := range flag.Args() {
		fmt.Println(run(p, sparsify.Options{Margin: *margin, Check: c, Workers: *workers, Threshold: *threshold, MinObject: *minObject}, *noDetector, *out, *sheet))
	}
}

func name(p string) string {
	p = filepath.ToSlash(p)
	if i := strings.Index(p, "idc-compat/"); i >= 0 {
		return "IDC " + strings.SplitN(p[i+len("idc-compat/"):], "/", 2)[0]
	}
	return filepath.Base(p)
}

func run(p string, o sparsify.Options, noDetector bool, out string, sheetN int) string {
	n := name(p)
	s, err := wsireader.OpenFile(p)
	if err != nil {
		return fmt.Sprintf("| %s | error: %v |", n, err)
	}
	defer s.Close()
	pl := s.Default()
	if noDetector {
		o.Keep = sparsify.NewGrid(pl.Levels[0].Grid.W, pl.Levels[0].Grid.H)
	}
	t0 := time.Now()
	plan, err := sparsify.Make(context.Background(), pl, o)
	secs := time.Since(t0).Seconds()
	if err != nil {
		return fmt.Sprintf("| %s | error: %v | | | | | | | | %.0f |", n, err, secs)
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
		if plan.Fallback {
			thr += fmt.Sprintf(", fell back to %.1f", plan.FallbackThreshold)
		}
	}
	if out != "" {
		if err := review(pl, plan, filepath.Join(out, n+".png")); err != nil {
			log.Printf("%s: review image: %v", n, err)
		}
		if sheetN > 0 {
			if err := cutoffSheet(pl, plan, sheetN, filepath.Join(out, n+"-cutoff.png")); err != nil {
				log.Printf("%s: cutoff sheet: %v", n, err)
			}
		}
	}
	bg := plan.Background
	filled := 0
	if plan.Filled != nil {
		filled = plan.Filled.Count()
	}
	return fmt.Sprintf("| %s | %d,%d,%d | %s | %.1f%% (%d) | %.1f%% | %s | %d | %d | %d | %.0f |", n, bg[0], bg[1], bg[2], thr,
		100*float64(l0.DroppedN())/float64(len(l0.Dropped.Bits)), l0.DroppedN(),
		100*float64(dropped)/float64(total), bytes, plan.Checked, len(plan.Rescued), filled, secs)
}

func isSparse(err error) bool { return errors.Is(err, wsireader.ErrSparseTile) }

// review writes a thumbnail with dropped level-0 tiles tinted blue, rescued
// tiles outlined in red and filled holes outlined in green.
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
	outline := func(tx, ty int, c color.RGBA) {
		x0, y0, x1, y1 := rect(tx, ty)
		x1, y1 = max(x1-1, x0), max(y1-1, y0)
		for x := x0; x <= x1; x++ {
			rgba.SetRGBA(x, y0, c)
			rgba.SetRGBA(x, y1, c)
		}
		for y := y0; y <= y1; y++ {
			rgba.SetRGBA(x0, y, c)
			rgba.SetRGBA(x1, y, c)
		}
	}
	for _, r := range plan.Rescued {
		outline(r.X, r.Y, color.RGBA{255, 0, 0, 255})
	}
	if f := plan.Filled; f != nil {
		for ty := range f.H {
			for tx := range f.W {
				if f.At(tx, ty) {
					outline(tx, ty, color.RGBA{0, 170, 0, 255})
				}
			}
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

// cutoffSheet writes the n dropped tiles with the most content (the closest to
// being kept) on a blue band, then the n rescued tiles with the least (the
// closest to being dropped) on a red band, at full resolution, each labeled
// with its column, row and content.
func cutoffSheet(pl *wsireader.Plane, plan *sparsify.Plan, n int, path string) error {
	passed := append([]sparsify.TileCheck(nil), plan.Passed...)
	sort.Slice(passed, func(i, j int) bool { return closer(passed[i], passed[j]) })
	rescued := append([]sparsify.TileCheck(nil), plan.Rescued...)
	sort.Slice(rescued, func(i, j int) bool { return closer(rescued[j], rescued[i]) })
	passed, rescued = passed[:min(n, len(passed))], rescued[:min(n, len(rescued))]

	l0 := &pl.Levels[0]
	const cols, label, gap = 6, 16, 4
	cw, ch := min(l0.TileSize.W, 512), min(l0.TileSize.H, 512)
	rowsOf := func(k int) int { return (k + cols - 1) / cols }
	bandH := func(k int) int { return rowsOf(k)*(ch+label+gap) + gap }
	W := cols*(cw+gap) + gap
	H := label + bandH(len(passed)) + label + bandH(len(rescued))
	img := image.NewRGBA(image.Rect(0, 0, W, H))
	draw.Draw(img, img.Bounds(), &image.Uniform{color.RGBA{40, 40, 40, 255}}, image.Point{}, draw.Src)
	text := func(x, y int, s string) {
		d := &font.Drawer{Dst: img, Src: image.White, Face: basicfont.Face7x13, Dot: fixed.P(x, y)}
		d.DrawString(s)
	}
	band := func(y0 int, title string, c color.RGBA, tiles []sparsify.TileCheck) (int, error) {
		draw.Draw(img, image.Rect(0, y0, W, y0+label), &image.Uniform{c}, image.Point{}, draw.Src)
		text(gap, y0+12, title)
		y0 += label
		for i, t := range tiles {
			x := gap + (i%cols)*(cw+gap)
			y := y0 + gap + (i/cols)*(ch+label+gap)
			tile, err := l0.DecodedTile(t.X, t.Y, wsireader.WithFormat(decoder.RGB8))
			if err != nil {
				return 0, err
			}
			for yy := range min(ch, tile.Height) {
				for xx := range min(cw, tile.Width) {
					o := yy*tile.Stride + 3*xx
					img.SetRGBA(x+xx, y+yy, color.RGBA{tile.Pix[o], tile.Pix[o+1], tile.Pix[o+2], 255})
				}
			}
			text(x, y+ch+12, fmt.Sprintf("%d,%d  obj %d px  %.2f%%", t.X, t.Y, t.Largest, 100*t.Stained))
		}
		return y0 + bandH(len(tiles)), nil
	}
	y, err := band(0, fmt.Sprintf("dropped: the %d closest to being kept (largest object, px; stained share). Kept at %d px (%.0f um2) or %.0f%% stained",
		len(passed), plan.MinObjectPx, plan.MinObject, 100*sparsify.MaxStained), color.RGBA{60, 60, 200, 255}, passed)
	if err != nil {
		return err
	}
	if _, err := band(y, fmt.Sprintf("rescued: the %d closest to being dropped", len(rescued)), color.RGBA{200, 40, 40, 255}, rescued); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// closer reports whether a is closer to being kept than b: a larger object,
// then a larger stained share.
func closer(a, b sparsify.TileCheck) bool {
	if a.Largest != b.Largest {
		return a.Largest > b.Largest
	}
	return a.Stained > b.Stained
}
