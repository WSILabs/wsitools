package cogwsiwriter

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader/tileorder"
)

// TestOrderForBlockOrder: every order the writer can declare maps back to
// itself, and an unknown value errors.
func TestOrderForBlockOrder(t *testing.T) {
	for _, o := range []tileorder.OrderStrategy{tileorder.RowMajor, tileorder.ColumnMajor, tileorder.HilbertCurve, tileorder.Morton} {
		got, err := OrderForBlockOrder(blockOrderName(o))
		if err != nil || got != o {
			t.Errorf("OrderForBlockOrder(%q) = %v, %v; want %s", blockOrderName(o), got, err, o.Name())
		}
	}
	if _, err := OrderForBlockOrder("SPIRAL"); err == nil {
		t.Error("OrderForBlockOrder(SPIRAL): want an error")
	}
}

// TestReadGhostFile reads the ghost area after a classic and a BigTIFF
// header, and errors when there is none.
func TestReadGhostFile(t *testing.T) {
	g := ghostFor(tileorder.Morton)
	body, err := g.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, hdr := range map[string][]byte{
		"classic": {'I', 'I', 42, 0, 0, 0, 0, 0},
		"bigtiff": {'I', 'I', 43, 0, 8, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
	} {
		p := filepath.Join(dir, name+".tiff")
		if err := os.WriteFile(p, append(append([]byte{}, hdr...), body...), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := ReadGhostFile(p)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got.BlockOrder != "MORTON" || got.Version != COGWSIVersion {
			t.Errorf("%s: got %+v", name, got)
		}
	}
	p := filepath.Join(dir, "plain.tiff")
	if err := os.WriteFile(p, append([]byte{'I', 'I', 42, 0, 8, 0, 0, 0}, make([]byte, 64)...), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadGhostFile(p); err == nil {
		t.Error("plain TIFF: want an error")
	}
}
