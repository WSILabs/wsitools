package osutil

import (
	"crypto/rand"
	"encoding/hex"
	"path/filepath"
)

// TempPrefix starts the name of every temporary file or directory a writer
// leaves beside its output while it works. A run that finishes, fails or is
// interrupted removes its own; only a killed process leaves one behind, and
// a caller can remove what matches TempPrefix+"*" in the output's
// directory once no wsitools process is writing there.
const TempPrefix = ".wsitools-"

// TempPath returns a fresh temporary path beside output: in its directory,
// named TempPrefix + output's base name + a random suffix + ext. Writers
// build their output there and rename it into place when it is complete.
func TempPath(output, ext string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return filepath.Join(filepath.Dir(output), TempPrefix+filepath.Base(output)+"-"+hex.EncodeToString(b[:])+ext)
}
