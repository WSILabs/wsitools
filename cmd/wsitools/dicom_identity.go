package main

import (
	"github.com/spf13/cobra"

	"github.com/wsilabs/wsitools/internal/dicomwriter"
	"github.com/wsilabs/wsitools/internal/source"
)

// Slide identity for DICOM output (wsitools#47), shared by every command that can
// write DICOM: convert --to dicom, downsample, crop.
var (
	dicomContainerID string
	dicomAnonymous   bool
)

func init() {
	for _, c := range []*cobra.Command{convertCmd, downsampleCmd, cropCmd} {
		c.Flags().StringVar(&dicomContainerID, "container-id", "",
			"DICOM output: the slide identifier written as Container Identifier (0040,0512) and Specimen Identifier,\n"+
				"e.g. case-specimen-block-slide (max 64 chars). Default: the source's own (a DICOM source), else the\n"+
				"input's file name without extension")
		c.Flags().BoolVar(&dicomAnonymous, "anonymous", false,
			"DICOM output: write ANONYMOUS as the container/specimen and patient identifiers and omit the series\n"+
				"description, accession number and barcode (--container-id still wins). Suppresses these fields only;\n"+
				"wsitools does not de-identify (pixels, labels and other metadata are untouched)")
	}
}

// dicomIdentity resolves the slide identity for a DICOM write of the slide at
// input whose metadata is md.
func dicomIdentity(md source.Metadata, input string) dicomwriter.Identity {
	id := dicomwriter.ResolveIdentity(md, input, dicomContainerID, dicomAnonymous)
	id.ImageComments = outDescription
	return id
}
