package main

import (
	"fmt"
	"io"
	"os"

	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/source"
)

// warnDroppedPlanes warns on stderr when input holds pyramids or focal
// planes the output won't (source.DroppedPlanes): convert, downsample and
// crop write the default plane only. It is called once per command, at its
// entry. An input that fails to open, or that the command refuses
// (fluorescence, CheckBrightfield), is passed over: the command reports it.
func warnDroppedPlanes(input string) {
	warnDroppedPlanesTo(os.Stderr, input)
}

func warnDroppedPlanesTo(w io.Writer, input string) {
	s, err := wsireader.OpenFile(input)
	if err != nil {
		return
	}
	defer s.Close()
	if source.CheckBrightfield(s) != nil {
		return // refused by the command itself; a warning would be noise
	}
	if msg := source.DroppedPlanes(s); msg != "" {
		fmt.Fprintf(w, "warning: %s\n", msg)
	}
}
