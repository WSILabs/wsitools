package main

import (
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
)

func TestDepyramidizeProvenance(t *testing.T) {
	levels := []depyrLevel{
		{size: wsireader.Size{W: 46000, H: 32914}, tile: wsireader.Size{W: 256, H: 256}, codec: "jpeg", quality: "q26"},
		{size: wsireader.Size{W: 11500, H: 8228}, tile: wsireader.Size{W: 256, H: 256}, codec: "jpeg", quality: "q59"},
		{size: wsireader.Size{W: 2875, H: 2057}, tile: wsireader.Size{W: 512, H: 256}, codec: "jpeg2000"},
	}
	got := depyramidizeProvenance(levels, true)
	want := "wsitools/" + Version + " depyramidize kept=0 dropped=1:11500x8228/256/jpeg/q59,2:2875x2057/512x256/jpeg2000"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if got := depyramidizeProvenance(levels[:1], true); !strings.HasSuffix(got, " kept=0 dropped=none") {
		t.Errorf("one level: %q", got)
	}

	// Each command's provenance goes under its own name, and is found again.
	sp := "wsitools/1.0 sparsify mask=detector"
	desc := withAperioProvenance(withAperioProvenance("Aperio Image Library|AppMag = 20", sp), want)
	if !strings.Contains(desc, "|WSITools Sparsify = "+sp) || !strings.Contains(desc, "|WSITools Depyramidize = "+want) {
		t.Errorf("Aperio description %q", desc)
	}
	if provenanceIn(desc, "depyramidize") != want || sparsifiedBy(desc) != sp {
		t.Errorf("found %q and %q", provenanceIn(desc, "depyramidize"), sparsifiedBy(desc))
	}
	xml := withOMEProvenance("<OME></OME>", want)
	if !strings.Contains(xml, `ID="Annotation:wsitools-depyramidize"`) || provenanceIn(xml, "depyramidize") != want {
		t.Errorf("OME-XML %q", xml)
	}
}
