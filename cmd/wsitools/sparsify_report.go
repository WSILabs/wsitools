package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/sparsify"
)

// sparsifyReportSchema is the version of the sparsify --json document.
const sparsifyReportSchema = 1

// sparsifyReport is what sparsify reports: with --dry-run, what it would
// write. docs/machine-interface.md describes it.
type sparsifyReport struct {
	Schema         int    `json:"schema"`
	DryRun         bool   `json:"dry_run"`
	Input          string `json:"input"`
	Output         string `json:"output"`
	Target         string `json:"target"`
	Storage        string `json:"storage"` // "shared" or "empty"
	WouldOverwrite bool   `json:"would_overwrite"`
	// Crop is --rect's: the rectangle asked for and the one written, in the
	// source's level-0 pixels. With it, every other position in the report
	// is the output's: add rect's origin for the source's.
	Crop *sparsifyReportCrop `json:"crop,omitempty"`

	Background [3]uint8           `json:"background"`
	Mask       sparsifyReportMask `json:"mask"`
	Margin     int                `json:"margin"`
	Check      string             `json:"check"`
	MinObject  float64            `json:"min_object_um2"`
	MinObjPx   int                `json:"min_object_px"`
	// MPPSource is where min_object_px's resolution came from: "level", "slide"
	// (the slide's base resolution, for a level that reports none) or
	// "fallback" (0.5 µm/px, for a slide that reports none).
	MPPSource string `json:"mpp_source"`

	Levels  []sparsifyReportLevel `json:"levels"`
	Checked int                   `json:"checked"`
	Rescued []sparsifyReportTile  `json:"rescued"`
	Filled  int                   `json:"filled"`
	Bytes   *sparsifyReportBytes  `json:"bytes"`
	// OutputBytes is the written output's size, and Provenance what it
	// records about how it was made; both absent from a dry run.
	OutputBytes int64  `json:"output_bytes,omitempty"`
	Provenance  string `json:"provenance,omitempty"`
	// Map is level 0, one string per row of tiles, one character per tile:
	// "m" kept by the mask, "r" rescued by the check, "f" kept by the hole
	// fill, "." dropped.
	Map []string `json:"map"`
}

type sparsifyReportCrop struct {
	Requested planRect `json:"requested"`
	Rect      planRect `json:"rect"`
	// Whole is true when the snapped rectangle is the whole slide, which is
	// then written uncropped.
	Whole bool `json:"whole"`
	// RebuiltCodec is the codec the levels below level 0 are rebuilt in;
	// empty when there are none.
	RebuiltCodec string `json:"rebuilt_codec,omitempty"`
}

type sparsifyReportMask struct {
	Source            string    `json:"source"` // "detector" or "file"
	Threshold         float64   `json:"threshold,omitempty"`
	DetectorSize      *planSize `json:"detector_size,omitempty"`
	Fallback          bool      `json:"fallback"`
	FallbackThreshold float64   `json:"fallback_threshold,omitempty"`
	// The rest are --mask's: its file and class, how many polygons it
	// kept tiles by, the points and lines it left out, its polygons wholly
	// outside the slide, and the merged mask's pieces, and whether they
	// look like scattered detections (Fragmented).
	File       string `json:"file,omitempty"`
	Class      string `json:"class,omitempty"`
	Polygons   int    `json:"polygons,omitempty"`
	LeftOut    int    `json:"left_out,omitempty"`
	Outside    int    `json:"outside,omitempty"`
	Pieces     int    `json:"pieces,omitempty"`
	Fragmented bool   `json:"fragmented,omitempty"`
}

type sparsifyReportLevel struct {
	Index    int      `json:"index"`
	Size     planSize `json:"size"`
	TileSize planSize `json:"tile_size"`
	Grid     planSize `json:"grid"`
	Kept     int      `json:"kept"`
	Dropped  int      `json:"dropped"`
}

type sparsifyReportTile struct {
	X       int      `json:"x"`
	Y       int      `json:"y"`
	Rect    planRect `json:"rect"`
	Reason  string   `json:"reason"` // "stained" or "object"
	Largest int      `json:"largest_px"`
	Stained float64  `json:"stained"`
}

// sparsifyReportBytes is from where the source stores its tiles; with a
// crop, level 0's alone, as the rebuilt levels' size isn't known until
// they're encoded.
type sparsifyReportBytes struct {
	Stored int64 `json:"stored"`
	Saved  int64 `json:"saved"`
}

// newSparsifyReport builds the report of run r.
func newSparsifyReport(r *sparsifyRun, dryRun bool) sparsifyReport {
	p := r.plan
	rep := sparsifyReport{
		Schema: sparsifyReportSchema, DryRun: dryRun,
		Input: r.args.Input, Output: r.args.Output, Target: r.target, Storage: r.storage,
		WouldOverwrite: r.overwrite,
		Background:     p.Background,
		Margin:         p.Margin, Check: p.Check.String(),
		MinObject: p.MinObject, MinObjPx: p.MinObjectPx, MPPSource: p.MPPSource,
		Checked: p.Checked,
		Rescued: []sparsifyReportTile{},
	}
	if p.Detected {
		rep.Mask = sparsifyReportMask{
			Source: "detector", Threshold: p.Threshold,
			DetectorSize: &planSize{p.DetectorW, p.DetectorH},
			Fallback:     p.Fallback,
		}
		if p.Fallback {
			rep.Mask.FallbackThreshold = p.FallbackThreshold
		}
	}
	if m := r.mask; m != nil {
		rep.Mask = sparsifyReportMask{
			Source: "file", File: r.args.Mask, Class: r.args.MaskClass,
			Polygons: m.Features, LeftOut: m.Ignored, Outside: m.Outside,
			Pieces: m.Pieces, Fragmented: m.Fragmented(),
		}
	}
	if w := r.window; w != nil {
		rep.Crop = &sparsifyReportCrop{Requested: toPlanRect(w.Requested), Rect: toPlanRect(w.Rect), Whole: !r.cropped}
		if r.rebuild.fac != nil {
			rep.Crop.RebuiltCodec = r.rebuild.fac.Name()
		}
	}
	for i, lp := range p.Levels {
		var size, tile wsireader.Size
		if p.Window != nil {
			size, tile = p.Window.Levels[i].Size, p.Window.Levels[i].TileSize
		} else {
			size, tile = r.plane.Levels[i].Size, r.plane.Levels[i].TileSize
		}
		rep.Levels = append(rep.Levels, sparsifyReportLevel{
			Index: i, Size: planSize{size.W, size.H},
			TileSize: planSize{tile.W, tile.H},
			Grid:     planSize{lp.Dropped.W, lp.Dropped.H},
			Kept:     lp.Kept(), Dropped: lp.DroppedN(),
		})
	}
	for _, t := range p.Rescued {
		reason := "object"
		if t.Stained > sparsify.MaxStained {
			reason = "stained"
		}
		rep.Rescued = append(rep.Rescued, sparsifyReportTile{
			X: t.X, Y: t.Y,
			Rect:   toPlanRect(t.Rect),
			Reason: reason, Largest: t.Largest, Stained: t.Stained,
		})
	}
	if p.Filled != nil {
		rep.Filled = p.Filled.Count()
	}
	if b := p.Bytes(r.plane, r.storage == "shared"); b.Known {
		rep.Bytes = &sparsifyReportBytes{Stored: b.Stored, Saved: b.Saved}
	}
	rep.Map = sparsifyMap(p)
	return rep
}

func toPlanRect(r wsireader.Region) planRect {
	return planRect{r.Origin.X, r.Origin.Y, r.Size.W, r.Size.H}
}

// sparsifyMap draws level 0's decisions, one string per row of tiles.
func sparsifyMap(p *sparsify.Plan) []string {
	d := p.Levels[0].Dropped
	cells := make([]byte, len(d.Bits))
	for i, dropped := range d.Bits {
		if dropped {
			cells[i] = '.'
		} else {
			cells[i] = 'm'
		}
	}
	for _, t := range p.Rescued {
		cells[t.Y*d.W+t.X] = 'r'
	}
	if p.Filled != nil {
		for i, f := range p.Filled.Bits {
			if f {
				cells[i] = 'f'
			}
		}
	}
	rows := make([]string, d.H)
	for y := range d.H {
		rows[y] = string(cells[y*d.W : (y+1)*d.W])
	}
	return rows
}

// writeSparsifyReport prints rep: JSON with asJSON, else a summary.
func writeSparsifyReport(w io.Writer, rep sparsifyReport, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	writeSparsifySummary(w, rep)
	return nil
}

// writeSparsifySummary prints rep for a person.
func writeSparsifySummary(w io.Writer, rep sparsifyReport) {
	if rep.DryRun {
		fmt.Fprintln(w, "dry run: nothing written")
	}
	fmt.Fprintf(w, "input:      %s\n", rep.Input)
	fmt.Fprintf(w, "output:     %s (%s, background tiles %s)", rep.Output, rep.Target, rep.Storage)
	if rep.WouldOverwrite {
		fmt.Fprint(w, ", would be overwritten")
	}
	fmt.Fprintln(w)
	if c := rep.Crop; c != nil {
		q, s := c.Requested, c.Rect
		fmt.Fprintf(w, "crop:       %d,%d %dx%d, snapped to the tile grid: %d,%d %dx%d", q.X, q.Y, q.W, q.H, s.X, s.Y, s.W, s.H)
		if c.Whole {
			fmt.Fprint(w, " (the whole slide: not cropped)")
		}
		fmt.Fprintln(w)
		if c.RebuiltCodec != "" {
			fmt.Fprintf(w, "            level 0 copied; levels 1-%d rebuilt from it in %s\n", len(rep.Levels)-1, c.RebuiltCodec)
		}
	}
	switch m := rep.Mask; m.Source {
	case "file":
		fmt.Fprintf(w, "mask:       %s", m.File)
		if m.Class != "" {
			fmt.Fprintf(w, ", class %q", m.Class)
		}
		fmt.Fprintf(w, ": %d polygons, merged into %d pieces", m.Polygons, m.Pieces)
		if m.LeftOut > 0 {
			fmt.Fprintf(w, "; %d points and lines left out", m.LeftOut)
		}
		if m.Outside > 0 {
			fmt.Fprintf(w, "; %d polygons outside the slide", m.Outside)
		}
		if m.Fragmented {
			fmt.Fprint(w, "; fragmented, so tissue between the pieces may be dropped")
		}
		fmt.Fprintln(w)
	default:
		fmt.Fprintf(w, "mask:       %s, threshold %.1f on %dx%d", m.Source, m.Threshold, m.DetectorSize.W, m.DetectorSize.H)
		if m.Fallback {
			fmt.Fprintf(w, "; the check rescued many tiles, so the mask at %.1f is kept as well", m.FallbackThreshold)
		}
		fmt.Fprintln(w)
	}
	fmt.Fprintf(w, "background: %d,%d,%d\n", rep.Background[0], rep.Background[1], rep.Background[2])
	fmt.Fprintf(w, "check:      %s, %d tiles decoded, %d rescued (objects of %g µm² = %d px, or >%g%% stained); %d kept by the hole fill\n",
		rep.Check, rep.Checked, len(rep.Rescued), rep.MinObject, rep.MinObjPx, 100*sparsify.MaxStained, rep.Filled)
	if rep.MPPSource == sparsify.MPPFromFallback {
		fmt.Fprintln(w, "note:       the slide reports no resolution, so --min-object assumed 0.5 µm/px")
	}
	var lv []string
	for _, l := range rep.Levels {
		lv = append(lv, fmt.Sprintf("  level %d: %dx%d, dropped %d of %d tiles (%.1f%%)",
			l.Index, l.Size.W, l.Size.H, l.Dropped, l.Kept+l.Dropped, 100*float64(l.Dropped)/float64(max(1, l.Kept+l.Dropped))))
	}
	fmt.Fprintf(w, "levels:\n%s\n", strings.Join(lv, "\n"))
	if rep.OutputBytes > 0 {
		fmt.Fprintf(w, "wrote:      %s (%s)\n", rep.Output, formatBytes(rep.OutputBytes))
	}
	if b := rep.Bytes; b != nil && b.Stored > 0 {
		of := "the tile bytes"
		if rep.Crop != nil && rep.Crop.RebuiltCodec != "" {
			of = "level 0's tile bytes"
		}
		fmt.Fprintf(w, "saved:      about %.1f%% of %s (%.1f of %.1f MB)\n",
			100*float64(b.Saved)/float64(b.Stored), of, float64(b.Saved)/1e6, float64(b.Stored)/1e6)
	} else {
		fmt.Fprintln(w, "saved:      unknown (the reader can't say where this slide's tiles are stored)")
	}
}
