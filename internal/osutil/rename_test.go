package osutil

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestRenameMovesDirectory(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "tmp"), filepath.Join(dir, "out")
	if err := os.Mkdir(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "level-0.dcm"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Rename(src, dst); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dst, "level-0.dcm")); err != nil {
		t.Errorf("renamed directory lacks its file: %v", err)
	}
}

// TestRenameMissingFailsFast: an error a retry can't cure is returned at
// once, not after the retries.
func TestRenameMissingFailsFast(t *testing.T) {
	dir := t.TempDir()
	if err := Rename(filepath.Join(dir, "absent"), filepath.Join(dir, "out")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("err = %v, want not-exist", err)
	}
}

func TestTransient(t *testing.T) {
	wrap := func(e error) error { return &os.LinkError{Op: "rename", Old: "a", New: "b", Err: e} }
	for _, c := range []struct {
		err  error
		want bool
	}{
		{wrap(syscall.Errno(5)), true},
		{wrap(syscall.Errno(32)), true},
		{wrap(syscall.Errno(2)), false},
		{errors.New("other"), false},
		{nil, false},
	} {
		if got := transient(c.err); got != c.want {
			t.Errorf("transient(%v) = %v, want %v", c.err, got, c.want)
		}
	}
}
