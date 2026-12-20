package main

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"

	"github.com/spf13/cobra"
	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/source"
)

// addPlaneFlags registers --pyramid and --z, which choose the plane a write
// command reads. --z also takes "all" (source.AllZ), which only
// convert --to dicom writes; every other command refuses it
// (refuseAllZ).
func addPlaneFlags(cmd *cobra.Command, pyramid, z *int) {
	*pyramid = 0
	cmd.Flags().Var((*pyramidFlag)(pyramid), "pyramid",
		"Pyramid to read (see `info`): e.g. 1 for a DICOM Z-stack stored beside its extended-depth-of-field image, or another image of a multi-image OME-TIFF. "+
			"\"all\" writes every pyramid with every focal plane (convert --to dicom only)")
	*z = source.NominalZ
	cmd.Flags().Var((*zFlag)(z), "z",
		"Focal plane to read from the pyramid, 0-based (see `info`); default its nominal plane. "+
			"\"all\" writes every focal plane as a Z-stack (convert --to dicom only)")
}

// pyramidFlag is --pyramid: a pyramid number, or "all"
// (source.AllPyramids).
type pyramidFlag int

func (p *pyramidFlag) String() string {
	if int(*p) == source.AllPyramids {
		return "all"
	}
	return strconv.Itoa(int(*p))
}

func (p *pyramidFlag) Set(s string) error {
	if s == "all" {
		*p = pyramidFlag(source.AllPyramids)
		return nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return fmt.Errorf("want a pyramid number (0 or more) or \"all\"")
	}
	*p = pyramidFlag(n)
	return nil
}

func (p *pyramidFlag) Type() string { return "int|all" }

// zFlag is --z: a focal plane number, or "all" (source.AllZ).
type zFlag int

func (z *zFlag) String() string {
	if int(*z) == source.AllZ {
		return "all"
	}
	return strconv.Itoa(int(*z))
}

func (z *zFlag) Set(s string) error {
	if s == "all" {
		*z = zFlag(source.AllZ)
		return nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < source.NominalZ {
		return fmt.Errorf("want a focal plane number (0 or more) or \"all\"")
	}
	*z = zFlag(n)
	return nil
}

func (z *zFlag) Type() string { return "int|all" }

// refuseAll fails --pyramid all and --z all for a command that reads one
// plane.
func refuseAll(command string, pyramid, z int) error {
	if pyramid == source.AllPyramids {
		return fmt.Errorf("--pyramid all: %s reads one pyramid; only convert --to dicom writes them all", command)
	}
	if z == source.AllZ {
		return fmt.Errorf("--z all: %s reads one focal plane; only convert --to dicom writes them all (a Z-stack)", command)
	}
	return nil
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
	if sel.Pyramid == source.AllPyramids {
		slog.Info("reading every pyramid and focal plane", "pyramids", len(s.Pyramids()))
		return nil
	}
	if sel.Z == source.AllZ {
		slog.Info("reading every focal plane", "pyramid", pl.Pyramid().Index, "focal_planes", len(pl.Pyramid().FocalPlanes))
		return nil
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
