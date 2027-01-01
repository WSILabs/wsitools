package main

import (
	"log/slog"
	"strings"

	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/dicomedit"
	"github.com/wsilabs/wsitools/internal/dicomwriter"
	"github.com/wsilabs/wsitools/internal/source"
)

// withDICOMCopyRecords sets opts for a convert of DICOM src (opened from
// input) that copies its frames: as stored (a plain copy), reversibly
// archived or restored (archive), or re-encoded (reencode), so the
// provenance and identity the source has survive (wsitools#260):
//
//   - the source's Derivation Description is kept, with an archive's record
//     joined after it (within DICOM's 1024 characters, else the archive's
//     alone);
//   - frames copied as stored keep their level's Image Type;
//   - an archive records each instance's pre-archive identity and
//     provenance in its Original Attributes Sequence, and its restore writes
//     them back, so the restored series is the pre-archive one again.
//
// --anonymous, and a non-DICOM source, leave opts as they are (an archive
// still records its own provenance).
func withDICOMCopyRecords(opts *dicomwriter.Options, src source.Source, input string, archive *reversibleArchive, reencode bool) {
	archiving := archive != nil && !archive.restore
	if src.Format() != string(wsireader.FormatDICOM) || dicomAnonymous {
		if archiving {
			opts.DerivationDescription = reversibleProvenance(archive.effort)
		}
		return
	}
	inherited := dicomedit.DerivationDescription(input)
	own := dicomedit.InstanceRecords(input, false)
	if !reencode {
		opts.SourceImageType = dicomedit.VolumeImageTypes(own)
	}
	switch {
	case archiving:
		opts.Originals = own
		opts.DerivationDescription = joinProvenance(inherited, reversibleProvenance(archive.effort))
		if len(opts.DerivationDescription) > depyrDICOMMax {
			slog.Warn("the source's Derivation Description and the archive's don't fit in one; recording the archive's (the restore gives back the source's)")
			opts.DerivationDescription = reversibleProvenance(archive.effort)
		}
	case archive != nil:
		// A restore. An archive made before wsitools#260 has no record: it
		// keeps what the archive inherited, without the archive's own.
		opts.Restores = dicomedit.InstanceRecords(input, true)
		opts.DerivationDescription = withoutRecord(inherited, "transcode")
		if len(opts.Restores) == 0 {
			slog.Warn("the archive records no pre-archive identity (made before wsitools#260): the restore is a new series")
		}
	default:
		opts.DerivationDescription = inherited
	}
}

// withoutRecord is a joined provenance (joinProvenance) without cmd's
// records.
func withoutRecord(prov, cmd string) string {
	var keep []string
	for _, r := range strings.Split(prov, " | ") {
		if provenanceIn(r, cmd) == "" {
			keep = append(keep, r)
		}
	}
	return joinProvenance(keep...)
}
