package main

import (
	"fmt"
	"io"
	"log/slog"
	"os"

	"github.com/spf13/cobra"
	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/source"
)

// addPlaneFlags registers --pyramid and --z, which choose the plane a write
// command reads.
func addPlaneFlags(cmd *cobra.Command, pyramid, z *int) {
	cmd.Flags().IntVar(pyramid, "pyramid", 0,
		"Pyramid to read (see `info`): e.g. 1 for a DICOM Z-stack stored beside its extended-depth-of-field image, or another image of a multi-image OME-TIFF")
	cmd.Flags().IntVar(z, "z", source.NominalZ,
		"Focal plane to read from the pyramid, 0-based (see `info`); default its nominal plane")
}

// selectPlane sets the plane the command reads (--pyramid, --z) and checks
// it against input. With the default selection it warns when the input
// holds pyramids or focal planes the output won't (source.DroppedPlanes);
// with another it logs the plane chosen. It returns an error only for a
// selection out of range: an input that fails to open, or that the command
// refuses (fluorescence, CheckBrightfield), is passed over and the command
// reports it. Callers reset the selection when they finish:
//
//	defer source.SelectPlane(source.DefaultSelection)
func selectPlane(input string, pyramid, z int) error {
	return selectPlaneTo(os.Stderr, input, source.PlaneSelection{Pyramid: pyramid, Z: z})
}

func selectPlaneTo(w io.Writer, input string, sel source.PlaneSelection) error {
	source.SelectPlane(sel)
	s, err := wsireader.OpenFile(input)
	if err != nil {
		return nil
	}
	defer s.Close()
	pl, err := source.ResolvePlane(s, sel)
	if err != nil {
		return err
	}
	if source.CheckBrightfield(s) != nil {
		return nil // refused by the command itself; a warning would be noise
	}
	if !sel.IsDefault() {
		slog.Info("reading plane", "pyramid", pl.Pyramid().Index, "z", pl.Z, "offset_microns", pl.FocalPlane.OffsetMicrons)
		return nil
	}
	if msg := source.DroppedPlanes(s); msg != "" {
		fmt.Fprintf(w, "warning: %s\n", msg)
	}
	return nil
}
