package main

import (
	"strings"
	"testing"
)

func TestParseReversibleQuality(t *testing.T) {
	for _, c := range []struct {
		in   string
		want int
		err  string
	}{
		{"", 7, ""},
		{"effort=1", 1, ""},
		{" effort = 9 ", 9, ""},
		{"effort=0", 0, "want 1 to 9"},
		{"effort=10", 0, "want 1 to 9"},
		{"effort=x", 0, "want 1 to 9"},
		{"90", 0, "only --quality effort=N"},
		{"q=90", 0, "only --quality effort=N"},
		{"effort=7,q=90", 0, "only --quality effort=N"},
	} {
		got, err := parseReversibleQuality(c.in)
		switch {
		case c.err == "" && (err != nil || got != c.want):
			t.Errorf("%q: %d, %v; want %d", c.in, got, err, c.want)
		case c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)):
			t.Errorf("%q: %v; want an error saying %q", c.in, err, c.err)
		}
	}
}
