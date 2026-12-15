package main

import (
	"testing"

	"github.com/wsilabs/wsireader"
)

// l0WidthAndCodec opens path with opentile and returns the L0 pixel width and
// compression — a small shared helper so binary-shelling tests can assert the
// ACTUAL output (a transform applied / codec honored), not just exit 0.
func l0WidthAndCodec(t *testing.T, path string) (int, wsireader.Compression) {
	t.Helper()
	s, err := wsireader.OpenFile(path)
	if err != nil {
		t.Fatalf("wsireader.OpenFile(%s): %v", path, err)
	}
	defer s.Close()
	lv := s.Default().Levels
	if len(lv) == 0 {
		t.Fatalf("no levels in %s", path)
	}
	return lv[0].Size.W, lv[0].Compression
}
