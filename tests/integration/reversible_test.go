//go:build integration

package integration

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	wsijxl "github.com/wsilabs/wsireader/decoder/jpegxl"
)

// levelTag is the raw value of l's TIFF tag, or nil.
func levelTag(l *wsireader.Level, tag uint16) []byte {
	if tags, ok := l.TIFFTags(); ok {
		if t, ok := tags.Tag(tag); ok {
			return t.Raw
		}
	}
	return nil
}

// levelShort is l's one-SHORT TIFF tag.
func levelShort(t *testing.T, l *wsireader.Level, tag uint16) uint16 {
	t.Helper()
	tags, ok := l.TIFFTags()
	if !ok {
		t.Fatalf("L%d: no TIFF tags", l.Index)
	}
	tg, ok := tags.Tag(tag)
	if !ok {
		t.Fatalf("L%d: no tag %d", l.Index, tag)
	}
	v, ok := tg.Uints()
	if !ok || len(v) != 1 {
		t.Fatalf("L%d: tag %d isn't one SHORT", l.Index, tag)
	}
	return uint16(v[0])
}

// checkArchive checks that archive is a reversible JPEG XL archive of src:
// each level JPEG XL, its tags 65088–65090 holding the source level's
// JPEGTables, tile prefix and Photometric, and each tile rebuilding, with
// the prefix taken out, to the source's stored tile.
func checkArchive(t *testing.T, src, archive string) {
	t.Helper()
	s, err := wsireader.OpenFile(src)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a, err := wsireader.OpenFile(archive)
	if err != nil {
		t.Fatalf("open the archive: %v", err)
	}
	defer a.Close()
	sl, al := s.Default().Levels, a.Default().Levels
	if len(al) != len(sl) {
		t.Fatalf("%d levels, the source %d", len(al), len(sl))
	}
	if n, m := len(a.AssociatedImages()), len(s.AssociatedImages()); n != m {
		t.Errorf("%d associated images, the source %d", n, m)
	}
	for i := range sl {
		sv, av := &sl[i], &al[i]
		if c := levelShort(t, av, 259); c != 50002 {
			t.Fatalf("L%d: compression %d, want JPEG XL (50002)", i, c)
		}
		if levelTag(av, 347) != nil {
			t.Errorf("L%d: an archived level has JPEGTables", i)
		}
		if p, want := levelShort(t, av, 65090), levelShort(t, sv, 262); p != want {
			t.Errorf("L%d: tag 65090 %d, the source's Photometric %d", i, p, want)
		}
		tables := levelTag(av, 65088)
		if !bytes.Equal(tables, levelTag(sv, 347)) {
			t.Fatalf("L%d: tag 65088 isn't the source's JPEGTables", i)
		}
		prefix := levelTag(av, 65089)
		if (prefix == nil) != (tables == nil) || !bytes.Equal(prefix, sv.TilePrefix()) {
			t.Fatalf("L%d: tag 65089 isn't the source's tile prefix", i)
		}
		tw, th := sv.TileSize.W, sv.TileSize.H
		g := sv.Grid
		for y := range g.H {
			for x := range g.W {
				jxl := body(t, av, x, y)
				if !wsijxl.HasJPEGReconstruction(jxl) {
					t.Fatalf("L%d (%d,%d): no JPEG reconstruction data", i, x, y)
				}
				jpg, err := wsijxl.ReconstructJPEG(jxl, tw, th)
				if err != nil {
					t.Fatalf("L%d (%d,%d): rebuild the JPEG: %v", i, x, y, err)
				}
				got := jpg
				if prefix != nil {
					ref, err := wsireader.ReferencedJPEGTables(prefix, jpg)
					if err != nil {
						t.Fatalf("L%d (%d,%d): %v", i, x, y, err)
					}
					if got, err = wsireader.UnspliceJPEGTile(ref, jpg); err != nil {
						t.Fatalf("L%d (%d,%d): take the tables out: %v", i, x, y, err)
					}
				}
				if !bytes.Equal(got, body(t, sv, x, y)) {
					t.Fatalf("L%d (%d,%d): the rebuilt tile isn't the source's", i, x, y)
				}
			}
		}
	}
}

// checkRestored checks that restored has src's levels back: JPEG, with
// src's JPEGTables and Photometric, none of the archive's tags 65088–65090,
// and each stored tile src's; and src's pixels.
func checkRestored(t *testing.T, bin, src, restored string) {
	t.Helper()
	s, err := wsireader.OpenFile(src)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r, err := wsireader.OpenFile(restored)
	if err != nil {
		t.Fatalf("open the restored slide: %v", err)
	}
	defer r.Close()
	sl, rl := s.Default().Levels, r.Default().Levels
	if len(rl) != len(sl) {
		t.Fatalf("%d levels, the source %d", len(rl), len(sl))
	}
	if n, m := len(r.AssociatedImages()), len(s.AssociatedImages()); n != m {
		t.Errorf("%d associated images, the source %d", n, m)
	}
	for i := range sl {
		sv, rv := &sl[i], &rl[i]
		if c := levelShort(t, rv, 259); c != 7 {
			t.Fatalf("L%d: compression %d, want JPEG (7)", i, c)
		}
		if p, want := levelShort(t, rv, 262), levelShort(t, sv, 262); p != want {
			t.Errorf("L%d: Photometric %d, the source's %d", i, p, want)
		}
		if !bytes.Equal(levelTag(rv, 347), levelTag(sv, 347)) {
			t.Fatalf("L%d: JPEGTables aren't the source's", i)
		}
		for _, tag := range []uint16{65088, 65089, 65090} {
			if levelTag(rv, tag) != nil {
				t.Errorf("L%d: the restored level has tag %d", i, tag)
			}
		}
		g := sv.Grid
		for y := range g.H {
			for x := range g.W {
				if !bytes.Equal(body(t, rv, x, y), body(t, sv, x, y)) {
					t.Fatalf("L%d (%d,%d): the restored tile isn't the source's", i, x, y)
				}
			}
		}
	}
	if h, want := pixelHash(t, bin, restored), pixelHash(t, bin, src); h != want {
		t.Errorf("pixels %s, the source's %s", h, want)
	}
}

// restore restores archive into out with transcode, or convert --to when
// to is set.
func restore(t *testing.T, bin, archive, out, to string) {
	t.Helper()
	args := []string{"transcode"}
	if to != "" {
		args = []string{"convert", "--to", to}
	}
	args = append(args, "--codec", "jpeg", "--reversible", "-o", out, archive)
	if o, err := runCLI(bin, args...); err != nil {
		t.Fatalf("restore: %v\n%s", err, o)
	}
}

// reversibleMarks is what info --json and validate --json say about a
// reversible archive.
type reversibleMarks struct {
	provenance string // info's metadata.reversible_archive
	levels     int    // info's levels marked reversible
	validated  string // the severity of validate's reversible-jpegxl finding, or ""
	// nonstandard is the number of wsireader's nonstandard-compression
	// warnings: one per level of an SVS or OME-TIFF archive.
	nonstandard int
	ok          bool // validate passed
}

// levelCount is the number of levels of the slide at path.
func levelCount(t *testing.T, path string) int {
	t.Helper()
	s, err := wsireader.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	return len(s.Default().Levels)
}

func marksOf(t *testing.T, bin, path string) reversibleMarks {
	t.Helper()
	o, err := runCLI(bin, "info", "--json", path)
	if err != nil {
		t.Fatalf("info: %v\n%s", err, o)
	}
	var info struct {
		Metadata struct {
			ReversibleArchive string `json:"reversible_archive"`
		} `json:"metadata"`
		Levels []struct {
			Reversible bool `json:"reversible"`
		} `json:"levels"`
	}
	if err := json.Unmarshal([]byte(o), &info); err != nil {
		t.Fatalf("info --json: %v\n%s", err, o)
	}
	m := reversibleMarks{provenance: info.Metadata.ReversibleArchive}
	for _, l := range info.Levels {
		if l.Reversible {
			m.levels++
		}
	}
	o, err = runCLI(bin, "validate", "--json", path)
	m.ok = err == nil
	var v struct {
		Findings []struct {
			Severity string `json:"severity"`
			Code     string `json:"code"`
		} `json:"findings"`
	}
	if jerr := json.Unmarshal([]byte(o), &v); jerr != nil {
		t.Fatalf("validate --json: %v\n%s", jerr, o)
	}
	for _, f := range v.Findings {
		switch f.Code {
		case "reversible-jpegxl":
			m.validated = f.Severity
		case "nonstandard-compression":
			if f.Severity == "warning" {
				m.nonstandard++
			}
		}
	}
	return m
}

// TestReversibleArchive (wsitools#176 phase 3): --codec jpegxl --reversible
// recompresses the JPEG tiles of an SVS, TIFF, OME-TIFF and COG-WSI, into
// the same format, so every tile and every level's JPEGTables can be had
// back byte for byte, and restoring the archive gives them back.
func TestReversibleArchive(t *testing.T) {
	bin := buildOnce(t)
	in := filepath.Join(testdir(t), "svs/CMU-1-Small-Region.svs")
	if _, err := os.Stat(in); err != nil {
		t.Skip("CMU-1-Small-Region.svs missing")
	}
	dir := t.TempDir()

	// Each archive's pixels, which every reader decodes (SVS and OME-TIFF
	// since wsireader v0.100.0) to the same hash: the formats copy the same
	// JPEG tiles, so the archives hold the same JPEG XL.
	archivePixels := map[string]string{}
	t.Cleanup(func() {
		for to, h := range archivePixels {
			if want := archivePixels["svs"]; want != "" && h != want {
				t.Errorf("%s archive's pixels %s, the SVS archive's %s", to, h, want)
			}
		}
	})

	for _, c := range []struct {
		to, ext string
		extra   []string
	}{
		{"svs", ".svs", []string{"--allow-nonconformant"}},
		{"tiff", ".tiff", nil},
		{"ome-tiff", ".ome.tiff", []string{"--allow-nonconformant"}},
		{"cog-wsi", ".tiff", nil},
	} {
		t.Run(c.to, func(t *testing.T) {
			src := in
			if c.to != "svs" {
				src = filepath.Join(dir, "src-"+c.to+c.ext)
				if o, err := runCLI(bin, "convert", "--to", c.to, "-o", src, in); err != nil {
					t.Fatalf("build the source: %v\n%s", err, o)
				}
			}
			out := filepath.Join(dir, "archive-"+c.to+c.ext)
			args := append([]string{"transcode", "--codec", "jpegxl", "--reversible", "-o", out}, c.extra...)
			if o, err := runCLI(bin, append(args, src)...); err != nil {
				t.Fatalf("archive: %v\n%s", err, o)
			}
			checkArchive(t, src, out)
			archivePixels[c.to] = pixelHash(t, bin, out)
			if a, b := fileSize(t, src), fileSize(t, out); b >= a {
				t.Errorf("archive %d bytes, the source %d", b, a)
			}
			// The marks: info's levels and provenance, validate's note, and
			// wsireader's warning on each level where the format defines no
			// JPEG XL.
			m := marksOf(t, bin, out)
			srcLevels := levelCount(t, src)
			warned := 0
			if c.to == "svs" || c.to == "ome-tiff" {
				warned = srcLevels
			}
			if !strings.Contains(m.provenance, " transcode reversible-jpegxl libjxl=") || !strings.Contains(m.provenance, " lfs=0 effort=7") ||
				m.levels != srcLevels || m.validated != "info" || m.nonstandard != warned || !m.ok {
				t.Errorf("archive marks %+v; want the provenance, %d reversible levels, an info note, %d nonstandard-compression warnings, valid", m, srcLevels, warned)
			}
			back := filepath.Join(dir, "restored-"+c.to+c.ext)
			restore(t, bin, out, back, "")
			checkRestored(t, bin, src, back)
			if m := marksOf(t, bin, back); m != (reversibleMarks{ok: true}) {
				t.Errorf("restored slide's marks %+v; want none, valid", m)
			}
		})
	}

	t.Run("damaged", func(t *testing.T) {
		// A tile whose JPEG doesn't rebuild fails validate.
		out := filepath.Join(dir, "archive-tiff.tiff")
		if _, err := os.Stat(out); err != nil {
			t.Skip("no TIFF archive")
		}
		bad := filepath.Join(dir, "damaged.tiff")
		b, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		a, err := wsireader.OpenFile(out)
		if err != nil {
			t.Fatal(err)
		}
		loc, err := a.Default().Levels[0].TileLocation(1, 1)
		a.Close()
		if err != nil {
			t.Fatal(err)
		}
		b[loc.Offset+loc.Length-2] ^= 0xFF
		if err := os.WriteFile(bad, b, 0o644); err != nil {
			t.Fatal(err)
		}
		o, err := runCLI(bin, "validate", bad)
		if err == nil || !strings.Contains(o, "irreversible-tile") || !strings.Contains(o, "tile (1,1)") {
			t.Errorf("validate passed a damaged archive, or didn't name its tile:\n%s", o)
		}
	})

	t.Run("sparsified", func(t *testing.T) {
		sp := filepath.Join(dir, "sparse.svs")
		if o, err := runCLI(bin, "sparsify", "-o", sp, in); err != nil {
			t.Fatalf("sparsify: %v\n%s", err, o)
		}
		out := filepath.Join(dir, "archive-sparse.svs")
		if o, err := runCLI(bin, "transcode", "--codec", "jpegxl", "--reversible", "--allow-nonconformant", "-o", out, sp); err != nil {
			t.Fatalf("archive: %v\n%s", err, o)
		}
		checkArchive(t, sp, out)
		back := filepath.Join(dir, "restored-sparse.svs")
		restore(t, bin, out, back, "")
		checkRestored(t, bin, sp, back)
	})

	t.Run("keep-levels", func(t *testing.T) {
		out := filepath.Join(dir, "archive-l0.svs")
		if o, err := runCLI(bin, "convert", "--codec", "jpegxl", "--reversible", "--allow-nonconformant", "--keep-levels", "0", "-o", out, in); err != nil {
			t.Fatalf("archive: %v\n%s", err, o)
		}
		a, err := wsireader.OpenFile(out)
		if err != nil {
			t.Fatal(err)
		}
		n := len(a.Default().Levels)
		a.Close()
		if n != 1 {
			t.Errorf("%d levels, want 1", n)
		}
	})

	t.Run("philips", func(t *testing.T) {
		ph := filepath.Join(testdir(t), "philips-tiff/Philips-1.tiff")
		if _, err := os.Stat(ph); err != nil {
			t.Skip("Philips-1.tiff missing")
		}
		out := filepath.Join(dir, "archive-philips.tiff")
		if o, err := runCLI(bin, "convert", "--to", "tiff", "--codec", "jpegxl", "--reversible", "-o", out, ph); err != nil {
			t.Fatalf("archive: %v\n%s", err, o)
		}
		checkArchive(t, ph, out)
		back := filepath.Join(dir, "restored-philips.tiff")
		restore(t, bin, out, back, "tiff")
		checkRestored(t, bin, ph, back)
	})
}

// TestReversibleRefusals: --reversible refuses what it can't keep exactly,
// and writes nothing.
func TestReversibleRefusals(t *testing.T) {
	bin := buildOnce(t)
	in := filepath.Join(testdir(t), "svs/CMU-1-Small-Region.svs")
	if _, err := os.Stat(in); err != nil {
		t.Skip("CMU-1-Small-Region.svs missing")
	}
	jp2k := filepath.Join(testdir(t), "svs/590_crop_jp2k_imagescope.svs")
	dir := t.TempDir()
	for _, c := range []struct {
		name string
		args []string
		in   string
		want string
	}{
		{"no codec", []string{"convert", "--reversible"}, in, "needs --codec jpegxl"},
		{"other codec", []string{"transcode", "--codec", "avif", "--reversible"}, in, "needs --codec jpegxl"},
		{"restore a non-archive", []string{"transcode", "--codec", "jpeg", "--reversible"}, in, "isn't one"},
		{"restore quality", []string{"transcode", "--codec", "jpeg", "--reversible", "--quality", "90"}, in, "takes no --quality"},
		{"restore keep-levels", []string{"convert", "--codec", "jpeg", "--reversible", "--keep-levels", "0"}, in, "--keep-levels"},
		{"cross format", []string{"convert", "--to", "tiff", "--codec", "jpegxl", "--reversible"}, in, "as svs only"},
		{"quality", []string{"transcode", "--codec", "jpegxl", "--reversible", "--quality", "90"}, in, "only --quality effort=N"},
		{"effort", []string{"transcode", "--codec", "jpegxl", "--reversible", "--quality", "effort=10"}, in, "want 1 to 9"},
		{"factor", []string{"convert", "--codec", "jpegxl", "--reversible", "--factor", "2"}, in, "--factor"},
		{"rect", []string{"convert", "--codec", "jpegxl", "--reversible", "--rect", "0,0,512,512"}, in, "--rect"},
		{"tile size", []string{"convert", "--codec", "jpegxl", "--reversible", "--tile-size", "512"}, in, "--tile-size"},
		{"svs gate", []string{"transcode", "--codec", "jpegxl", "--reversible"}, in, "non-conformant"},
		{"not jpeg", []string{"transcode", "--codec", "jpegxl", "--reversible", "--allow-nonconformant"}, jp2k, "level 0 is"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if _, err := os.Stat(c.in); err != nil {
				t.Skip(c.in + " missing")
			}
			out := filepath.Join(dir, strings.ReplaceAll(c.name, " ", "-")+".svs")
			o, err := runCLI(bin, append(append([]string{}, c.args...), "-o", out, c.in)...)
			if err == nil {
				t.Fatalf("accepted:\n%s", o)
			}
			if !strings.Contains(o, c.want) {
				t.Errorf("error doesn't say %q:\n%s", c.want, o)
			}
			if _, err := os.Stat(out); err == nil {
				t.Errorf("wrote %s", out)
			}
		})
	}
}

// TestReversibleDryRun: --dry-run checks every tile and estimates the
// archive's size from a sample, writing nothing; a tile libjxl can't
// recompress refuses the slide, in the dry run and the real run alike.
func TestReversibleDryRun(t *testing.T) {
	bin := buildOnce(t)
	in := filepath.Join(testdir(t), "svs/CMU-1-Small-Region.svs")
	if _, err := os.Stat(in); err != nil {
		t.Skip("CMU-1-Small-Region.svs missing")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "src.tiff")
	if o, err := runCLI(bin, "convert", "--to", "tiff", "-o", src, in); err != nil {
		t.Fatalf("build the source: %v\n%s", err, o)
	}

	type report struct {
		DryRun               bool   `json:"dry_run"`
		Kind                 string `json:"kind"`
		Target               string `json:"target"`
		LibJXL               string `json:"libjxl"`
		Effort               int    `json:"effort"`
		InputBytes           int64  `json:"input_bytes"`
		EstimatedOutputBytes *int64 `json:"estimated_output_bytes"`
		RefusedTiles         int    `json:"refused_tiles"`
		Levels               []struct {
			StoredTiles  int `json:"stored_tiles"`
			SampledTiles int `json:"sampled_tiles"`
			RefusedTiles int `json:"refused_tiles"`
			Refused      []struct {
				X, Y   int
				Reason string
			} `json:"refused"`
		} `json:"levels"`
	}
	dryRun := func(t *testing.T, path, out string, extra ...string) (report, string, error) {
		t.Helper()
		args := append([]string{"transcode", "--codec", "jpegxl", "--reversible", "--dry-run", "--json", "-o", out}, extra...)
		o, err := runCLI(bin, append(args, path)...)
		var r report
		if i := strings.Index(o, "{"); i >= 0 {
			if jerr := json.NewDecoder(strings.NewReader(o[i:])).Decode(&r); jerr != nil {
				t.Fatalf("the report: %v\n%s", jerr, o)
			}
		}
		if _, serr := os.Stat(out); serr == nil {
			t.Errorf("the dry run wrote %s", out)
		}
		return r, o, err
	}

	t.Run("estimate", func(t *testing.T) {
		out := filepath.Join(dir, "a.tiff")
		r, o, err := dryRun(t, src, out, "--quality", "effort=5")
		if err != nil {
			t.Fatalf("%v\n%s", err, o)
		}
		if !r.DryRun || r.Kind != "reversible" || r.Target != "tiff" || r.Effort != 5 || r.LibJXL == "" || r.RefusedTiles != 0 || len(r.Levels) == 0 ||
			r.Levels[0].SampledTiles == 0 || r.Levels[0].StoredTiles != 130 || r.EstimatedOutputBytes == nil {
			t.Fatalf("report %+v", r)
		}
		if o, err := runCLI(bin, "transcode", "--codec", "jpegxl", "--reversible", "--quality", "effort=5", "-o", out, src); err != nil {
			t.Fatalf("archive: %v\n%s", err, o)
		}
		got, est := fileSize(t, out), *r.EstimatedOutputBytes
		if d := float64(est-got) / float64(got); d > 0.15 || d < -0.15 {
			t.Errorf("estimated %d bytes, wrote %d", est, got)
		}
	})

	t.Run("refused", func(t *testing.T) {
		// Tile (1,0) marked arithmetic-coded (SOF9), which libjxl can't
		// recompress.
		bad := filepath.Join(dir, "arith.tiff")
		b, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		s, err := wsireader.OpenFile(src)
		if err != nil {
			t.Fatal(err)
		}
		loc, err := s.Default().Levels[0].TileLocation(1, 0)
		s.Close()
		if err != nil {
			t.Fatal(err)
		}
		tile := b[loc.Offset : loc.Offset+loc.Length]
		i := bytes.Index(tile, []byte{0xFF, 0xC0})
		if i < 0 {
			t.Fatal("tile (1,0) has no SOF0")
		}
		tile[i+1] = 0xC9
		if err := os.WriteFile(bad, b, 0o644); err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(dir, "arith-archive.tiff")
		r, o, err := dryRun(t, bad, out)
		if err == nil || r.RefusedTiles != 1 || len(r.Levels) == 0 || r.Levels[0].RefusedTiles != 1 ||
			len(r.Levels[0].Refused) != 1 || r.Levels[0].Refused[0].X != 1 || r.Levels[0].Refused[0].Y != 0 ||
			!strings.Contains(r.Levels[0].Refused[0].Reason, "arithmetic coding") {
			t.Errorf("dry run: %v, report %+v\n%s", err, r, o)
		}
		o, err = runCLI(bin, "transcode", "--codec", "jpegxl", "--reversible", "-o", out, bad)
		if err == nil || !strings.Contains(o, "tile (1,0)") || !strings.Contains(o, "arithmetic coding") {
			t.Errorf("archive: %v\n%s", err, o)
		}
		if _, err := os.Stat(out); err == nil {
			t.Error("the refused archive was written")
		}
	})

	t.Run("lossy note", func(t *testing.T) {
		// --codec jpegxl without --reversible re-encodes from pixels: a note
		// says so (wsitools#215); with --reversible there's none.
		out := filepath.Join(dir, "lossy.tiff")
		o, err := runCLI(bin, "transcode", "--codec", "jpegxl", "-o", out, src)
		if err != nil || !strings.Contains(o, "note: --codec jpegxl re-encodes") {
			t.Errorf("%v\n%s", err, o)
		}
		o, err = runCLI(bin, "transcode", "--codec", "jpegxl", "--reversible", "-o", filepath.Join(dir, "rev.tiff"), src)
		if err != nil || strings.Contains(o, "note: --codec jpegxl") {
			t.Errorf("%v\n%s", err, o)
		}
	})

	t.Run("refusals", func(t *testing.T) {
		for _, c := range []struct {
			args []string
			want string
		}{
			{[]string{"transcode", "--codec", "jpegxl", "--reversible", "--json"}, "--json needs --dry-run"},
			{[]string{"transcode", "--codec", "jpeg", "--reversible", "--dry-run"}, "doesn't report a restore"},
		} {
			out := filepath.Join(dir, "r.tiff")
			o, err := runCLI(bin, append(append([]string{}, c.args...), "-o", out, src)...)
			if err == nil || !strings.Contains(o, c.want) {
				t.Errorf("%v: %v\n%s", c.args, err, o)
			}
		}
		// Without --reversible, the general dry run plans the re-encode
		// (wsitools#133).
		o, err := runCLI(bin, "transcode", "--codec", "jpegxl", "--dry-run", "--json", "-o", filepath.Join(dir, "g.tiff"), src)
		if err != nil || !strings.Contains(o, `"kind": "convert"`) {
			t.Errorf("transcode --codec jpegxl --dry-run: %v\n%s", err, o)
		}
	})
}

// TestReversibleArchiveCopies (wsitools#216): a verbatim copy of an archive
// keeps each level's restore tags and the provenance, so it restores as the
// archive does; a step that can't keep it restorable refuses it.
func TestReversibleArchiveCopies(t *testing.T) {
	bin := buildOnce(t)
	in := filepath.Join(testdir(t), "svs/239551.svs")
	if _, err := os.Stat(in); err != nil {
		t.Skip("239551.svs missing")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "src.tiff")
	archive := filepath.Join(dir, "archive.tiff")
	for _, args := range [][]string{
		{"convert", "--to", "tiff", "-o", src, in},
		{"transcode", "--codec", "jpegxl", "--reversible", "-o", archive, src},
	} {
		if o, err := runCLI(bin, args...); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, o)
		}
	}
	want := pixelHash(t, bin, src)

	for _, c := range []struct {
		name   string
		args   []string
		levels int
	}{
		{"convert", []string{"convert", "--to", "tiff"}, 3},
		{"keep-levels", []string{"convert", "--keep-levels", "0,2"}, 2},
		{"depyramidize", []string{"depyramidize"}, 1},
		{"label remove", []string{"label", "remove"}, 3},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := filepath.Join(dir, strings.ReplaceAll(c.name, " ", "-")+".tiff")
			if o, err := runCLI(bin, append(append(append([]string{}, c.args...), "-o", out), archive)...); err != nil {
				t.Fatalf("%v\n%s", err, o)
			}
			m := marksOf(t, bin, out)
			if !strings.Contains(m.provenance, "transcode reversible-jpegxl") || m.levels != c.levels || !m.ok {
				t.Errorf("marks %+v; want the provenance and %d reversible levels, valid", m, c.levels)
			}
			back := filepath.Join(dir, "back-"+strings.ReplaceAll(c.name, " ", "-")+".tiff")
			restore(t, bin, out, back, "")
			if c.levels == 3 {
				if h := pixelHash(t, bin, back); h != want {
					t.Errorf("restored pixels %s, the source's %s", h, want)
				}
			}
		})
	}

	for _, c := range []struct {
		name string
		args []string
		out  string
	}{
		{"sparsify", []string{"sparsify"}, "x.tiff"},
		{"lossless crop", []string{"convert", "--to", "tiff", "--lossless", "--rect", "0,0,2400,2400"}, "x.tiff"},
		{"into cog-wsi", []string{"convert", "--to", "cog-wsi"}, "x.cog.tiff"},
		{"into dicom", []string{"convert", "--to", "dicom"}, "x-dicom"},
	} {
		t.Run("refuse "+c.name, func(t *testing.T) {
			out := filepath.Join(dir, c.out)
			o, err := runCLI(bin, append(append(append([]string{}, c.args...), "-o", out), archive)...)
			if err == nil || !strings.Contains(o, "reversible JPEG XL archive") || !strings.Contains(o, "restore it first") {
				t.Errorf("%v\n%s", err, o)
			}
			if _, err := os.Stat(out); err == nil {
				t.Errorf("wrote %s", out)
			}
		})
	}
}
