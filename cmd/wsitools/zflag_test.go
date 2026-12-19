package main

import (
	"testing"

	"github.com/wsilabs/wsitools/internal/source"
)

// TestZFlag: --z takes a focal plane number, -1 (the nominal plane, its
// default) or "all"; anything else is refused.
func TestZFlag(t *testing.T) {
	for _, c := range []struct {
		in   string
		want int
		ok   bool
	}{
		{"0", 0, true},
		{"4", 4, true},
		{"-1", source.NominalZ, true},
		{"all", source.AllZ, true},
		{"-2", 0, false},
		{"ALL", 0, false},
		{"x", 0, false},
	} {
		var z zFlag
		err := z.Set(c.in)
		if (err == nil) != c.ok || (c.ok && int(z) != c.want) {
			t.Errorf("Set(%q) = %d, %v; want %d, ok %v", c.in, z, err, c.want, c.ok)
		}
	}
	all := zFlag(source.AllZ)
	if all.String() != "all" {
		t.Errorf("String() = %q, want all", all.String())
	}
}
