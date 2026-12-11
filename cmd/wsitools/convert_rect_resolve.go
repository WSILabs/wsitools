package main

import (
	"github.com/spf13/cobra"
	"github.com/wsilabs/wsireader"
)

// rectFlagsSet reports whether any of --rect/--x/--y/--w/--h was provided.
func rectFlagsSet(cmd *cobra.Command) bool {
	return cmd.Flags().Changed("rect") || cmd.Flags().Changed("x") ||
		cmd.Flags().Changed("y") || cmd.Flags().Changed("w") || cmd.Flags().Changed("h")
}

// resolveConvertRect returns the source region for a convert operation: the full
// L0 (srcW×srcH) when no rect flag is set, else the validated crop rect.
func resolveConvertRect(cmd *cobra.Command, srcW, srcH int) (wsireader.Region, error) {
	if !rectFlagsSet(cmd) {
		return wsireader.Region{Origin: wsireader.Point{X: 0, Y: 0}, Size: wsireader.Size{W: srcW, H: srcH}}, nil
	}
	rx, ry, rw, rh, err := resolveRectValues(cmd, cvRect, cvRectX, cvRectY, cvRectW, cvRectH)
	if err != nil {
		return wsireader.Region{}, err
	}
	if err := validateCropBounds(rx, ry, rw, rh, srcW, srcH); err != nil {
		return wsireader.Region{}, err
	}
	return wsireader.Region{Origin: wsireader.Point{X: rx, Y: ry}, Size: wsireader.Size{W: rw, H: rh}}, nil
}
