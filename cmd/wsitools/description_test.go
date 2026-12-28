package main

import (
	"strings"
	"testing"

	"github.com/wsilabs/wsitools/internal/tiff/streamwriter"
)

// setDescription sets the description for one test.
func setDescription(t *testing.T, text string) {
	t.Helper()
	reset, err := applyDescription(text)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(reset)
}

func TestApplyDescription(t *testing.T) {
	for _, bad := range []string{"a|b", "a\nb", "a\rb", "a\tb"} {
		if _, err := applyDescription(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if outDescription != "" {
		t.Fatal("a refused --description was kept")
	}
	dicomAnonymous = true
	_, err := applyDescription("note")
	dicomAnonymous = false
	if err == nil || !strings.Contains(err.Error(), "--anonymous") {
		t.Errorf("with --anonymous: %v", err)
	}
	reset, err := applyDescription("H&E; recut")
	if err != nil || outDescription != "H&E; recut" {
		t.Fatalf("%v, %q", err, outDescription)
	}
	reset()
	if outDescription != "" {
		t.Error("reset kept the description")
	}
}

func TestCheckDescriptionTarget(t *testing.T) {
	if err := checkDescriptionTarget("dzi"); err != nil {
		t.Errorf("no description: %v", err)
	}
	setDescription(t, "note")
	for _, target := range convertTargets {
		err := checkDescriptionTarget(target)
		if want := descriptionTargets[target]; (err == nil) != want {
			t.Errorf("%s: %v, want accepted %v", target, err, want)
		}
	}
	// Text outside ASCII: refused where the description is a TIFF ASCII
	// field, which ImageScope reads in the Windows code page; taken by
	// OME-TIFF (UTF-8 XML) and DICOM (Specific Character Set).
	setDescription(t, "café, 5 µm")
	for target, ascii := range map[string]bool{"svs": true, "tiff": true, "cog-wsi": true, "ome-tiff": false, "dicom": false} {
		err := checkDescriptionTarget(target)
		if ascii != (err != nil) {
			t.Errorf("non-ASCII into %s: %v, want refused %v", target, err, ascii)
		}
		if ascii && err != nil && !strings.Contains(err.Error(), `'é'`) {
			t.Errorf("non-ASCII into %s: %v, want it to name the character", target, err)
		}
	}
}

// TestDescribedL0 places the description as each format's readers expect:
// in SVS, where ImageScope's Extract Image Region puts it (a sample export:
// "...JPEG/RGB Q=70;this is a DESCRIPTION...;Aperio Image, Grundium Ocus\r\n|MPP...").
func TestDescribedL0(t *testing.T) {
	setDescription(t, "a note")
	for _, c := range []struct{ name, in, want string }{
		{"svs crop", "Aperio Image Library v0.47.1\r\n2220x2967 [0,0 1000x1000] (240x240) JPEG/RGB Q=85;Aperio Image, Grundium Ocus\n|MPP = 0.25",
			"Aperio Image Library v0.47.1\r\n2220x2967 [0,0 1000x1000] (240x240) JPEG/RGB Q=85;a note;Aperio Image, Grundium Ocus\n|MPP = 0.25"},
		{"svs scan", "Aperio Image Library v10.0.51\r\n46920x33014 [0,100 46000x32914] (256x256) JPEG/RGB Q=30|AppMag = 20",
			"Aperio Image Library v10.0.51\r\n46920x33014 [0,100 46000x32914] (256x256) JPEG/RGB Q=30;a note|AppMag = 20"},
		{"svs geometry only", "Aperio Image, wsitools/0.47.1\r\n100x100 (256x256) JPEG/RGB Q=85",
			"Aperio Image, wsitools/0.47.1\r\n100x100 (256x256) JPEG/RGB Q=85;a note"},
		{"tiff", `wsi-tools/0.47.1 transcode source=svs codec=tile-copy`, `wsi-tools/0.47.1 transcode source=svs codec=tile-copy description="a note"`},
		{"none", "", `description="a note"`},
		{"ome", `<OME><Image ID="Image:0" Name="Image"><Pixels/></Image><Image ID="Image:1"><Pixels/></Image></OME>`,
			`<OME><Image ID="Image:0" Name="Image"><Description>a note</Description><Pixels/></Image><Image ID="Image:1"><Pixels/></Image></OME>`},
		{"ome after acquisition date", `<OME><Image ID="Image:0">
    <AcquisitionDate>2009-12-29T09:59:15</AcquisitionDate>
    <InstrumentRef ID="Instrument:0"/><Pixels/></Image></OME>`,
			`<OME><Image ID="Image:0">
    <AcquisitionDate>2009-12-29T09:59:15</AcquisitionDate><Description>a note</Description>
    <InstrumentRef ID="Instrument:0"/><Pixels/></Image></OME>`},
		{"ome replaces", `<OME><Image ID="Image:0"><Description>old</Description><Pixels/></Image></OME>`,
			`<OME><Image ID="Image:0"><Description>a note</Description><Pixels/></Image></OME>`},
		{"ome replaces empty", `<OME><Image ID="Image:0"><Description/><Pixels/></Image></OME>`,
			`<OME><Image ID="Image:0"><Description>a note</Description><Pixels/></Image></OME>`},
	} {
		if got := describedL0(c.in); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
	setDescription(t, "<b> & c")
	if got := describedL0(`<OME><Image ID="Image:0"><Pixels/></Image></OME>`); !strings.Contains(got, "<Description>&lt;b&gt; &amp; c</Description>") {
		t.Errorf("OME text not escaped: %s", got)
	}
}

func TestDescribeImage(t *testing.T) {
	svsL0 := "Aperio Image Library v0.47.1\r\n2220x2967 (240x240) JPEG/RGB Q=85|MPP = 0.25"
	im := streamwriter.Image{Type: "thumbnail", L0Desc: svsL0, W: 574, H: 768, L0W: 2220, L0H: 2967}
	if got := describeImage(im); got != "" {
		t.Errorf("no description: %q", got)
	}
	setDescription(t, "a note")
	if got, want := describeImage(im), "Aperio Image, wsitools/"+Version+" \r\n2220x2967 -> 574x768 - ;a note"; got != want {
		t.Errorf("svs thumbnail:\n got %q\nwant %q", got, want)
	}
	im.Desc = "Aperio Image Library v12.4.7 \n8105x7398 -> 841x768 - |MPP = 0.25"
	if got, want := describeImage(im), "Aperio Image Library v12.4.7 \n8105x7398 -> 841x768 - ;a note|MPP = 0.25"; got != want {
		t.Errorf("svs thumbnail with a description:\n got %q\nwant %q", got, want)
	}
	if got := describeImage(streamwriter.Image{Type: "label", L0Desc: svsL0, Desc: "Aperio Image Library\nlabel 100x100"}); got != "Aperio Image Library\nlabel 100x100" {
		t.Errorf("svs label changed: %q", got)
	}
	if got := describeImage(streamwriter.Image{Type: "thumbnail", L0Desc: "wsi-tools/0.47.1 transcode"}); got != "" {
		t.Errorf("tiff thumbnail got a description: %q", got)
	}
}

func TestDescriptionFlagAndCapabilities(t *testing.T) {
	for _, c := range []string{"convert", "transcode", "crop", "downsample", "sparsify", "depyramidize"} {
		cmd, _, err := rootCmd.Find([]string{c})
		if err != nil || cmd.Flags().Lookup("description") == nil {
			t.Errorf("%s has no --description", c)
		}
	}
	doc := buildCapabilities(rootCmd)
	for _, target := range convertTargets {
		if got := doc.Containers[target].Description; got != descriptionTargets[target] {
			t.Errorf("%s: description %v, want %v", target, got, descriptionTargets[target])
		}
	}
}
