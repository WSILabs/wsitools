//go:build integration

package integration

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// TestInfoDICOMSeriesSize: info --json gives a DICOM series' size as the
// total of its files, whether it's given the series directory or one
// instance, and leaves out other files in the directory (wsitools#141).
func TestInfoDICOMSeriesSize(t *testing.T) {
	bin := buildOnce(t)
	src := filepath.Join(testdir(t), "dicom", "3DHISTECH-ZSTACK-crop")
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Skip("dicom/3DHISTECH-ZSTACK-crop: fixture missing")
	}
	dir := filepath.Join(t.TempDir(), "series")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var want int64
	var instance string
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		dst := filepath.Join(dir, e.Name())
		want += copySized(t, filepath.Join(src, e.Name()), dst)
		instance = dst
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("not part of the series\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dir, instance} {
		var r struct {
			SizeBytes int64 `json:"size_bytes"`
		}
		if err := json.Unmarshal([]byte(runWSI(t, bin, "info", "--json", path)), &r); err != nil {
			t.Fatalf("info --json %s: %v", path, err)
		}
		if r.SizeBytes != want {
			t.Errorf("info --json %s: size_bytes %d, want the series' %d", path, r.SizeBytes, want)
		}
	}
}

// copySized copies src to dst and returns the bytes copied.
func copySized(t *testing.T, src, dst string) int64 {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	n, err := io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatal(err)
	}
	return n
}
