package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// wsitoolsBinary is the wsitools binary the CLI tests run:
// bin/wsitools (bin/wsitools.exe on Windows, which can't run a file
// without the extension), built by `make build` or CI's build step. The
// test is skipped when it is absent.
func wsitoolsBinary(t *testing.T) string {
	t.Helper()
	name := "wsitools"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	for _, dir := range []string{"./bin", "../../bin"} {
		if abs, err := filepath.Abs(filepath.Join(dir, name)); err == nil {
			if _, err := os.Stat(abs); err == nil {
				return abs
			}
		}
	}
	t.Skipf("bin/%s not found; run `make build` first", name)
	return ""
}

// smallSVS is the CMU-1-Small-Region.svs fixture under WSI_TOOLS_TESTDIR;
// the test is skipped when it is absent.
func smallSVS(t *testing.T) string {
	t.Helper()
	p := firstExisting(t, "svs/CMU-1-Small-Region.svs")
	if p == "" {
		t.Skip("svs/CMU-1-Small-Region.svs not available")
	}
	return p
}
