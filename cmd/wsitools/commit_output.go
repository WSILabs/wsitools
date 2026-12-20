package main

import (
	"fmt"
	"os"

	"github.com/wsilabs/wsitools/internal/osutil"
)

// commitTemp finishes an edit written to tmp: optionally fsyncs it, then
// renames it over outPath. On any failure tmp is removed.
//
// release runs just before the rename and must close every handle on
// outPath; for --in-place, outPath is the input, so that is the source slide
// being edited (source.Source's Close is idempotent, so pass src.Close).
// Windows can't replace a file that is open — Go opens files without
// FILE_SHARE_DELETE, and a memory-mapped file can't be replaced at all — so
// without this an in-place edit fails there with "Access is denied".
//
// The fsync reopens tmp read-write: on Windows, File.Sync (FlushFileBuffers)
// fails with ERROR_ACCESS_DENIED on a read-only handle (wsitools#38 fixed the
// same thing in edit.Splice).
func commitTemp(tmp, outPath string, fsync bool, release func() error) error {
	fail := func(err error) error {
		os.Remove(tmp)
		return err
	}
	if fsync {
		f, err := os.OpenFile(tmp, os.O_RDWR, 0)
		if err != nil {
			return fail(fmt.Errorf("fsync open: %w", err))
		}
		syncErr := f.Sync()
		closeErr := f.Close()
		if syncErr != nil {
			return fail(fmt.Errorf("fsync: %w", syncErr))
		}
		if closeErr != nil {
			return fail(fmt.Errorf("fsync close: %w", closeErr))
		}
	}
	if release != nil {
		if err := release(); err != nil {
			return fail(fmt.Errorf("close source: %w", err))
		}
	}
	if err := osutil.Rename(tmp, outPath); err != nil {
		return fail(fmt.Errorf("rename: %w", err))
	}
	return nil
}
