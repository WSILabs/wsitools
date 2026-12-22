// Command sparse-survey measures how much of a slide's stored bytes sit in
// background tiles: the upper bound on what sharing one blank tile (or
// leaving background tiles out) could save. It is a measurement for
// WSILabs/wsitools#144, not a design: the blank tests below are a few
// simple, fixed criteria, reported side by side, not a tissue detector.
//
//	go run ./scripts/qa/sparse-survey -out survey.jsonl slide1.svs slide2.ndpi ...
//
// For each slide it decodes every tile of every level of the default plane
// and classifies the tile's content area (edge tiles are cut to the level
// size) by these criteria:
//
//	flat   every pixel within ±4 of the tile's first pixel, per channel
//	       (scanner fill, padding: any color)
//	bg99   at least 99% of pixels are background: each channel within
//	       ±20 of the slide's background color
//	bg95   the same at 95%
//
// and adds up the stored (compressed) bytes of the tiles each criterion
// marks. Saved bytes if shared = those bytes minus one tile per level.
// Tiles the slide already leaves out (wsireader.ErrSparseTile: MRXS,
// TILED_SPARSE DICOM) are counted as absent, and percentages are of the
// stored tiles. One JSON line per slide goes to -out and a summary table
// to stdout.
//
// The background color is the most common color (in 8-value bins) of the
// coarsest level: scanners differ (CMU-1.ndpi's is a warm gray near
// 203,193,180, well below a near-white cutoff).
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"
)

var criteria = []string{"flat", "bg99", "bg95"}

type crit struct {
	Tiles int   `json:"tiles"`
	Bytes int64 `json:"bytes"`
	Min   int64 `json:"min_tile_bytes"`
}

type levelResult struct {
	Index      int              `json:"index"`
	Width      int              `json:"width"`
	Height     int              `json:"height"`
	Tiles      int              `json:"tiles"`
	Bytes      int64            `json:"bytes"`
	BytesKnown bool             `json:"bytes_known"`
	Absent     int              `json:"absent"`
	Errors     int              `json:"errors"`
	FirstError string           `json:"first_error,omitempty"`
	Blank      map[string]*crit `json:"blank"`
}

type slideResult struct {
	Path        string         `json:"path"`
	Format      string         `json:"format"`
	Background  [3]int         `json:"background"`
	Compression string         `json:"compression"`
	FileBytes   int64          `json:"file_bytes"`
	Levels      []*levelResult `json:"levels"`
	Seconds     float64        `json:"seconds"`
	Error       string         `json:"error,omitempty"`
}

func main() {
	out := flag.String("out", "", "JSON lines output (appended)")
	workers := flag.Int("workers", runtime.NumCPU(), "decode workers")
	flag.Parse()
	var w *os.File
	if *out != "" {
		f, err := os.OpenFile(*out, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			log.Fatal(err)
		}
		defer f.Close()
		w = f
	}
	fmt.Println("| slide | format | codec | background | levels | stored tiles | absent | errors | stored MB | flat | bg99 | bg95 |")
	fmt.Println("|---|---|---|---|---|---|---|---|---|---|---|---|")
	for _, p := range flag.Args() {
		r := survey(p, *workers)
		if w != nil {
			b, _ := json.Marshal(r)
			w.Write(append(b, '\n'))
		}
		fmt.Println(row(r))
	}
}

func row(r *slideResult) string {
	name := filepath.Base(r.Path)
	if r.Error != "" {
		return fmt.Sprintf("| %s | | | | | | | | | error: %s | | |", name, r.Error)
	}
	var total int64
	var stored, absent, errs int
	known := true
	for _, l := range r.Levels {
		total += l.Bytes
		known = known && l.BytesKnown
		stored += l.Tiles - l.Absent - l.Errors
		absent += l.Absent
		errs += l.Errors
	}
	cells := []string{}
	for _, c := range criteria {
		var tiles int
		var bytes int64
		for _, l := range r.Levels {
			tiles += l.Blank[c].Tiles
			bytes += saved(l.Blank[c])
		}
		all := max(stored, 1)
		if known && total > 0 {
			cells = append(cells, fmt.Sprintf("%.1f%% of tiles, %.1f%% of bytes",
				100*float64(tiles)/float64(all), 100*float64(bytes)/float64(total)))
		} else {
			cells = append(cells, fmt.Sprintf("%.1f%% of tiles", 100*float64(tiles)/float64(all)))
		}
	}
	mb := "?"
	if known {
		mb = fmt.Sprintf("%.0f", float64(total)/1e6)
	}
	bgc := fmt.Sprintf("%d,%d,%d", r.Background[0], r.Background[1], r.Background[2])
	return fmt.Sprintf("| %s | %s | %s | %s | %d | %d | %d | %d | %s | %s |", name, r.Format, r.Compression,
		bgc, len(r.Levels), stored, absent, errs, mb, strings.Join(cells, " | "))
}

// saved is what sharing saves: every marked tile but one stays unstored.
func saved(c *crit) int64 {
	if c.Tiles == 0 {
		return 0
	}
	return c.Bytes - c.Min
}

func survey(path string, workers int) *slideResult {
	t0 := time.Now()
	r := &slideResult{Path: path}
	if st, err := os.Stat(path); err == nil && !st.IsDir() {
		r.FileBytes = st.Size()
	}
	s, err := wsireader.OpenFile(path)
	if err != nil {
		r.Error = err.Error()
		return r
	}
	defer s.Close()
	r.Format = fmt.Sprint(s.Format())
	p := s.Default()
	r.Compression = fmt.Sprint(p.Levels[0].Compression)
	bg, err := background(&p.Levels[len(p.Levels)-1])
	if err != nil {
		r.Error = "background: " + err.Error()
		return r
	}
	r.Background = bg
	for i := range p.Levels {
		r.Levels = append(r.Levels, surveyLevel(&p.Levels[i], bg, workers))
	}
	r.Seconds = time.Since(t0).Seconds()
	return r
}

type tileOut struct {
	bytes  int64
	known  bool
	err    error
	blanks [3]bool
}

// background returns the most common color of level l, in 8-value bins,
// as the mean of the pixels in that bin.
func background(l *wsireader.Level) ([3]int, error) {
	counts := map[int]int{}
	sums := map[int][3]int{}
	for y := range l.Grid.H {
		for x := range l.Grid.W {
			img, err := l.DecodedTile(x, y, wsireader.WithFormat(decoder.RGB8))
			if err != nil {
				continue
			}
			w, h := contentSize(l, img, x, y)
			for yy := range h {
				row := img.Pix[yy*img.Stride : yy*img.Stride+w*3]
				for i := 0; i < len(row); i += 3 {
					k := int(row[i])>>3<<10 | int(row[i+1])>>3<<5 | int(row[i+2])>>3
					counts[k]++
					s := sums[k]
					sums[k] = [3]int{s[0] + int(row[i]), s[1] + int(row[i+1]), s[2] + int(row[i+2])}
				}
			}
		}
	}
	best, n := -1, 0
	for k, c := range counts {
		if c > n || (c == n && k > best) {
			best, n = k, c
		}
	}
	if n == 0 {
		return [3]int{}, fmt.Errorf("no tiles decoded at level %d", l.Index)
	}
	s := sums[best]
	return [3]int{s[0] / n, s[1] / n, s[2] / n}, nil
}

func surveyLevel(l *wsireader.Level, bg [3]int, workers int) *levelResult {
	lr := &levelResult{Index: l.Index, Width: l.Size.W, Height: l.Size.H, BytesKnown: true,
		Blank: map[string]*crit{}}
	for _, c := range criteria {
		lr.Blank[c] = &crit{}
	}
	type job struct{ x, y int }
	jobs := make(chan job, 256)
	results := make(chan tileOut, 256)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				results <- classify(l, bg, j.x, j.y)
			}
		}()
	}
	go func() {
		for y := range l.Grid.H {
			for x := range l.Grid.W {
				jobs <- job{x, y}
			}
		}
		close(jobs)
		wg.Wait()
		close(results)
	}()
	for t := range results {
		lr.Tiles++
		if errors.Is(t.err, wsireader.ErrSparseTile) {
			lr.Absent++
			continue
		}
		if t.err != nil {
			if lr.Errors == 0 {
				lr.FirstError = t.err.Error()
			}
			lr.Errors++
			continue
		}
		if !t.known {
			lr.BytesKnown = false
		}
		lr.Bytes += t.bytes
		for i, c := range criteria {
			if t.blanks[i] {
				b := lr.Blank[c]
				if b.Tiles == 0 || t.bytes < b.Min {
					b.Min = t.bytes
				}
				b.Tiles++
				b.Bytes += t.bytes
			}
		}
	}
	return lr
}

func classify(l *wsireader.Level, ref [3]int, x, y int) tileOut {
	var t tileOut
	if b, err := l.Tile(x, y); err == nil {
		t.bytes, t.known = int64(len(b)), true
	}
	img, err := l.DecodedTile(x, y, wsireader.WithFormat(decoder.RGB8))
	if err != nil {
		t.err = err
		return t
	}
	w, h := contentSize(l, img, x, y)
	p0 := img.Pix[:3]
	r0, g0, b0 := int(p0[0]), int(p0[1]), int(p0[2])
	flat := true
	bg := 0
	for yy := range h {
		row := img.Pix[yy*img.Stride : yy*img.Stride+w*3]
		for i := 0; i < len(row); i += 3 {
			r, g, b := int(row[i]), int(row[i+1]), int(row[i+2])
			if flat && (abs(r-r0) > 4 || abs(g-g0) > 4 || abs(b-b0) > 4) {
				flat = false
			}
			if abs(r-ref[0]) <= 20 && abs(g-ref[1]) <= 20 && abs(b-ref[2]) <= 20 {
				bg++
			}
		}
	}
	n := w * h
	t.blanks = [3]bool{flat, bg*100 >= n*99, bg*100 >= n*95}
	return t
}

// contentSize is the part of a decoded tile that holds image content: the
// tile's cell cut to the level size. A grid that doesn't partition the
// level (BIF's overlapping stored tiles, an MRXS grid that runs past the
// level size) keeps the whole tile.
func contentSize(l *wsireader.Level, img *decoder.Image, x, y int) (int, int) {
	w := min(img.Width, l.Size.W-x*l.TileSize.W)
	h := min(img.Height, l.Size.H-y*l.TileSize.H)
	if l.Overlapping || w <= 0 || h <= 0 {
		return img.Width, img.Height
	}
	return w, h
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
