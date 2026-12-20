// Package osutil holds small file-system helpers shared by the writers.
package osutil

import (
	"errors"
	"os"
	"runtime"
	"syscall"
	"time"
)

// Windows error codes a rename can fail with while another process (an
// antivirus scanner, the search indexer) briefly holds a file that was just
// written: the rename succeeds once it lets go.
const (
	errorAccessDenied     = syscall.Errno(5)
	errorSharingViolation = syscall.Errno(32)
)

// renameAttempts and renameBackoff bound the retries: 50 ms doubling to
// 800 ms, about 3 s in all, then the last error is returned.
var (
	renameAttempts = 7
	renameBackoff  = 50 * time.Millisecond
)

// Rename is os.Rename, retried for a few seconds on Windows when it fails
// with "Access is denied" or a sharing violation. Writers rename their
// finished output (a temp file, or a temp directory of DICOM instances)
// into place, and on Windows a scanner that opens the new files for a
// moment makes that rename fail now and then; a retry succeeds. Elsewhere,
// and for any other error, it is os.Rename.
func Rename(oldpath, newpath string) error {
	err := os.Rename(oldpath, newpath)
	if runtime.GOOS != "windows" {
		return err
	}
	wait := renameBackoff
	for i := 1; i < renameAttempts && transient(err); i++ {
		time.Sleep(wait)
		wait *= 2
		err = os.Rename(oldpath, newpath)
	}
	return err
}

// transient reports whether err is a Windows rename failure that a retry
// can cure.
func transient(err error) bool {
	var errno syscall.Errno
	return errors.As(err, &errno) && (errno == errorAccessDenied || errno == errorSharingViolation)
}
