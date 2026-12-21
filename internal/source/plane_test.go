package source

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// openZStack opens the 3DHISTECH Z-stack crop (an EDF pyramid and a
// 5-plane Z-stack, 1 µm apart), skipping when it's absent.
func openZStack(t *testing.T) Source {
	t.Helper()
	dir := os.Getenv("WSI_TOOLS_TESTDIR")
	if dir == "" {
		dir = "../../sample_files"
	}
	p := filepath.Join(dir, "dicom", "3DHISTECH-ZSTACK-crop")
	if _, err := os.Stat(p); err != nil {
		t.Skip("dicom/3DHISTECH-ZSTACK-crop: fixture missing")
	}
	src, err := Open(p)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { src.Close() })
	return src
}

// centerTile is the compressed bytes of src's center L0 tile (the corner is
// background, the same in every focal plane).
func centerTile(t *testing.T, src Source) []byte {
	t.Helper()
	l0 := src.Levels()[0]
	buf := make([]byte, l0.TileMaxSize())
	g := l0.Grid()
	n, err := l0.TileInto(g.X/2, g.Y/2, buf)
	if err != nil {
		t.Fatalf("TileInto: %v", err)
	}
	return buf[:n]
}

// TestAllPlanes: every plane of the Z-stack, pyramid by pyramid and focal
// plane by focal plane, with its offset and EDF flag.
func TestAllPlanes(t *testing.T) {
	src := openZStack(t)
	set := AllPlanes(src.(*opentileSource).t)
	want := PlaneSet{
		{PlaneSelection{0, 0}, 0, false, true},
		{PlaneSelection{1, 0}, -2, false, false},
		{PlaneSelection{1, 1}, -1, false, false},
		{PlaneSelection{1, 2}, 0, false, false},
		{PlaneSelection{1, 3}, 1, false, false},
		{PlaneSelection{1, 4}, 2, false, false},
	}
	if len(set) != len(want) {
		t.Fatalf("%d planes, want %d: %+v", len(set), len(want), set)
	}
	for i := range want {
		if set[i] != want[i] {
			t.Errorf("plane %d = %+v, want %+v", i, set[i], want[i])
		}
	}
}

// TestPlaneView: a view reads its own plane of the parent's slide, while
// the parent keeps reading the plane it was opened with; closing a view
// leaves the parent open.
func TestPlaneView(t *testing.T) {
	src := openZStack(t)
	parent := centerTile(t, src)

	z0, err := PlaneView(src, PlaneSelection{Pyramid: 1, Z: 0})
	if err != nil {
		t.Fatalf("PlaneView(1, 0): %v", err)
	}
	z4, err := PlaneView(src, PlaneSelection{Pyramid: 1, Z: 4})
	if err != nil {
		t.Fatalf("PlaneView(1, 4): %v", err)
	}
	a, b := centerTile(t, z0), centerTile(t, z4)
	if bytes.Equal(a, b) {
		t.Error("focal planes 0 and 4 read the same tile bytes")
	}
	if z0.Metadata().ExtendedDepthOfField {
		t.Error("a Z-stack plane's metadata says extended depth of field")
	}
	if !src.Metadata().ExtendedDepthOfField {
		t.Error("the parent (pyramid 0, EDF) lost its EDF metadata")
	}

	if err := z0.Close(); err != nil {
		t.Fatalf("view Close: %v", err)
	}
	if got := centerTile(t, src); !bytes.Equal(got, parent) {
		t.Error("the parent reads different bytes after a view was opened and closed")
	}
	if got := centerTile(t, z4); !bytes.Equal(got, b) {
		t.Error("a view stopped reading its plane after a sibling closed")
	}
}

// TestPlaneViewOutOfRange: a selection the slide doesn't hold fails naming
// what it does hold.
func TestPlaneViewOutOfRange(t *testing.T) {
	src := openZStack(t)
	for _, c := range []struct {
		sel  PlaneSelection
		want string
	}{
		{PlaneSelection{Pyramid: 2, Z: 0}, "2 pyramids (0–1)"},
		{PlaneSelection{Pyramid: 1, Z: 5}, "5 focal planes (0–4)"},
	} {
		if _, err := PlaneView(src, c.sel); err == nil || !bytes.Contains([]byte(err.Error()), []byte(c.want)) {
			t.Errorf("PlaneView(%+v) = %v, want an error naming %q", c.sel, err, c.want)
		}
	}
}
