// Command sparse-probe writes test slides for the sparse-tile reader check
// (wsitools#144 scaffolding): copies of one slide in which a pattern of level
// 0 tiles, edge tiles included, either share one tile's bytes or hold no data.
// check.py then opens them with several readers.
//
//	go run ./scripts/qa/sparse-probe -src CMU-1-Small-Region.svs -out DIR
//
// For each TIFF-family target (svs, tiff, ome-tiff, cog-wsi) it converts the
// slide with wsitools (a tile copy, -bin), keeps that as <target>-base, and
// patches level 0's tile table in three copies:
//
//   - <target>-shared: each background slot points at one tile's bytes
//     (offset and byte count of the first background tile), as a blank
//     tile stored once would be.
//   - <target>-empty: each background slot has offset and byte count 0.
//   - <target>-blank: each background slot points at one blank tile of
//     BlankColor appended to the file, built by internal/blanktile to match
//     the level's own tiles (as sparsify would store it).
//
// Patching keeps everything else as wsitools writes it, so a difference
// between base and the copies is the tile table's alone. The writers' own
// shared and empty tiles are tested in their packages; this checks readers.
//
// For DICOM it writes dicom-base and dicom-empty (TILED_SPARSE, background
// frames left out, dicomwriter's EmptyTiles). DICOM can't share a frame.
//
// manifest.json lists the cases, the grid and the background tiles.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/blanktile"
	"github.com/wsilabs/wsitools/internal/dicomwriter"
	"github.com/wsilabs/wsitools/internal/source"
	"github.com/wsilabs/wsitools/internal/tiff"
)

type manifest struct {
	Source     string      `json:"source"`
	Width      int         `json:"width"`
	Height     int         `json:"height"`
	TileWidth  int         `json:"tile_width"`
	TileHeight int         `json:"tile_height"`
	GridX      int         `json:"grid_x"`
	GridY      int         `json:"grid_y"`
	Background [][2]int    `json:"background"`  // tiles patched, [x, y]
	SharedFrom [2]int      `json:"shared_from"` // tile whose bytes the shared slots point at
	BlankColor [3]uint8    `json:"blank_color"` // color of the blank cases' tile
	Cases      []probeCase `json:"cases"`
}

type probeCase struct {
	Name   string `json:"name"`
	Target string `json:"target"`
	Mode   string `json:"mode"` // base, shared, empty, blank
	Path   string `json:"path"` // file, or for DICOM the level-0 instance
	Base   string `json:"base"` // the case's base file
}

// background is the pattern of tiles patched: a diagonal stripe pattern plus
// the right and bottom edge tiles, which are partial.
func background(x, y, gx, gy int) bool {
	return (x+2*y)%3 == 0 || x == gx-1 || y == gy-1
}

func main() {
	src := flag.String("src", "", "source slide (a JPEG tiled slide, e.g. CMU-1-Small-Region.svs)")
	out := flag.String("out", "", "output directory (created; must not exist)")
	bin := flag.String("bin", "bin/wsitools", "wsitools binary for the base conversions")
	flag.Parse()
	if *src == "" || *out == "" {
		flag.Usage()
		os.Exit(2)
	}
	if err := os.Mkdir(*out, 0o755); err != nil {
		log.Fatal(err)
	}

	sl, err := wsireader.OpenFile(*src)
	if err != nil {
		log.Fatal(err)
	}
	l0 := &sl.Default().Levels[0]
	m := manifest{
		Source: filepath.Base(*src),
		Width:  l0.Size.W, Height: l0.Size.H,
		TileWidth: l0.TileSize.W, TileHeight: l0.TileSize.H,
		GridX: l0.Grid.W, GridY: l0.Grid.H,
		SharedFrom: [2]int{-1, -1},
		BlankColor: [3]uint8{240, 236, 232}, // a warm off-white, so chroma counts
	}
	sl.Close()
	for y := 0; y < m.GridY; y++ {
		for x := 0; x < m.GridX; x++ {
			if background(x, y, m.GridX, m.GridY) {
				m.Background = append(m.Background, [2]int{x, y})
				if m.SharedFrom[0] < 0 {
					m.SharedFrom = [2]int{x, y}
				}
			}
		}
	}

	for _, target := range []string{"svs", "tiff", "ome-tiff", "cog-wsi"} {
		ext := map[string]string{"svs": ".svs", "tiff": ".tiff", "ome-tiff": ".ome.tiff", "cog-wsi": ".tiff"}[target]
		base := filepath.Join(*out, target+"-base"+ext)
		run(*bin, "convert", *src, "--to", target, "-o", base)
		m.Cases = append(m.Cases, probeCase{Name: target + "-base", Target: target, Mode: "base", Path: base, Base: base})
		for _, mode := range []string{"shared", "empty", "blank"} {
			p := filepath.Join(*out, target+"-"+mode+ext)
			copyFile(base, p)
			if err := patchL0(p, m, mode); err != nil {
				log.Fatalf("%s: %v", p, err)
			}
			m.Cases = append(m.Cases, probeCase{Name: target + "-" + mode, Target: target, Mode: mode, Path: p, Base: base})
		}
	}

	dbase := filepath.Join(*out, "dicom-base")
	run(*bin, "convert", *src, "--to", "dicom", "-o", dbase)
	dempty := filepath.Join(*out, "dicom-empty")
	if err := writeDICOMEmpty(*src, dempty, m); err != nil {
		log.Fatal(err)
	}
	m.Cases = append(m.Cases,
		probeCase{Name: "dicom-base", Target: "dicom", Mode: "base", Path: filepath.Join(dbase, "level-0.dcm"), Base: filepath.Join(dbase, "level-0.dcm")},
		probeCase{Name: "dicom-empty", Target: "dicom", Mode: "empty", Path: filepath.Join(dempty, "level-0.dcm"), Base: filepath.Join(dbase, "level-0.dcm")})

	b, _ := json.MarshalIndent(m, "", "  ")
	if err := os.WriteFile(filepath.Join(*out, "manifest.json"), append(b, '\n'), 0o644); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%d cases in %s\n", len(m.Cases), *out)
}

// patchL0 rewrites the background slots of level 0's tile table (the first
// table with the level's tile count) in place.
func patchL0(path string, m manifest, mode string) error {
	tables, err := tiff.ReadTileTables(path)
	if err != nil {
		return err
	}
	var tb *tiff.TileTable
	for i := range tables {
		if len(tables[i].Offsets) == m.GridX*m.GridY {
			tb = &tables[i]
			break
		}
	}
	if tb == nil {
		return fmt.Errorf("no level-0 tile table of %d tiles", m.GridX*m.GridY)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	sr := m.SharedFrom[1]*m.GridX + m.SharedFrom[0]
	sharedOff, sharedCount := tb.Offsets[sr], tb.Counts[sr]
	if mode == "blank" {
		blank, err := blankTile(path, m.BlankColor)
		if err != nil {
			return err
		}
		end, err := f.Seek(0, io.SeekEnd)
		if err != nil {
			return err
		}
		end += end & 1 // word-align the new tile
		if _, err := f.WriteAt(blank, end); err != nil {
			return err
		}
		sharedOff, sharedCount = uint64(end), uint64(len(blank))
	}
	for _, t := range m.Background {
		r := uint64(t[1]*m.GridX + t[0])
		off, n := uint64(0), uint64(0)
		if mode == "shared" || mode == "blank" {
			off, n = sharedOff, sharedCount
		}
		if err := put(f, tb.OffsetsAt+r*uint64(tb.OffsetsSize), tb.OffsetsSize, off); err != nil {
			return err
		}
		if err := put(f, tb.CountsAt+r*uint64(tb.CountsSize), tb.CountsSize, n); err != nil {
			return err
		}
	}
	return nil
}

// blankTile builds a tile of color c framed like level 0's stored tiles:
// a stored tile body, the level's JPEGTables and its photometric.
func blankTile(path string, c [3]uint8) ([]byte, error) {
	s, err := wsireader.OpenFile(path)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	l := &s.Default().Levels[0]
	if l.Compression != wsireader.CompressionJPEG {
		return nil, fmt.Errorf("level 0 is %v, not JPEG", l.Compression)
	}
	buf := make([]byte, l.TileBodyMaxSize())
	n, err := l.TileBodyInto(0, 0, buf)
	if err != nil {
		return nil, err
	}
	var tables []byte
	photometric := uint64(2)
	if tags, ok := l.TIFFTags(); ok {
		if t, ok := tags.Tag(347); ok {
			tables = t.Raw
		}
		if t, ok := tags.Tag(262); ok {
			if v, ok := t.Uints(); ok && len(v) > 0 {
				photometric = uint64(v[0])
			}
		}
	}
	return blanktile.JPEG(buf[:n], tables, photometric == 2, blanktile.RGB(c))
}

// put writes v as a little-endian value of size bytes (wsitools writes
// little-endian TIFF).
func put(f *os.File, at uint64, size int, v uint64) error {
	switch size {
	case 4:
		return tiff.PatchUint32(f, int64(at), uint32(v))
	case 8:
		return tiff.PatchUint64(f, int64(at), v)
	}
	return fmt.Errorf("tile table of %d-byte values", size)
}

// writeDICOMEmpty writes src as a DICOM series whose level-0 background
// tiles are left out (TILED_SPARSE).
func writeDICOMEmpty(srcPath, dir string, m manifest) error {
	s, err := source.Open(srcPath)
	if err != nil {
		return err
	}
	defer s.Close()
	bg := map[[2]int]bool{}
	for _, t := range m.Background {
		bg[t] = true
	}
	holey := holeySource{Source: s, empty: func(x, y int) bool { return bg[[2]int{x, y}] }}
	if err := os.Mkdir(dir, 0o755); err != nil {
		return err
	}
	return dicomwriter.WritePyramid(holey, dicomwriter.Options{EmptyTiles: true},
		func(name string) (io.WriteCloser, error) { return os.Create(filepath.Join(dir, name+".dcm")) })
}

// holeySource reports level 0's background tiles empty, as a sparse source
// does.
type holeySource struct {
	source.Source
	empty func(x, y int) bool
}

func (s holeySource) Levels() []source.Level {
	ls := append([]source.Level(nil), s.Source.Levels()...)
	ls[0] = holeyLevel{Level: ls[0], empty: s.empty}
	return ls
}

type holeyLevel struct {
	source.Level
	empty func(x, y int) bool
}

func (l holeyLevel) TileInto(x, y int, dst []byte) (int, error) {
	if l.empty(x, y) {
		return 0, &wsireader.TileError{X: x, Y: y, Err: wsireader.ErrSparseTile}
	}
	return l.Level.TileInto(x, y, dst)
}

func run(bin string, args ...string) {
	cmd := exec.Command(bin, args...)
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		log.Fatalf("%s %v: %v", bin, args, err)
	}
}

func copyFile(from, to string) {
	b, err := os.ReadFile(from)
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(to, b, 0o644); err != nil {
		log.Fatal(err)
	}
}
