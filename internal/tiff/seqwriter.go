package tiff

import (
	"bufio"
	"fmt"
	"io"
)

// SeqWriter turns a run of positioned writes that move forward through a file
// into buffered sequential I/O. It is for writers that know every offset up
// front but emit data in offset order with only small alignment gaps between
// pieces, such as the COG-WSI finalize pass, whose per-tile WriteAt calls
// (one syscall per tile) dominated its run time on Windows (wsitools#37).
//
// WriteAt(p, off) behaves like io.WriterAt for such callers, producing
// byte-identical files:
//   - off at the current position: appended to the buffer;
//   - off a little ahead (gap < maxPad) of everything written so far: the gap
//     is written as zeros, which is what an unwritten hole reads as, then p is
//     appended;
//   - any other off (a jump back, or a large gap): the buffer is flushed and the
//     underlying file is repositioned with Seek. A large gap is left as a hole,
//     as WriteAt would leave it.
//
// Zero-fill happens only past the furthest byte this SeqWriter has written, so
// its own earlier writes are never overwritten. Other writers are another
// matter: the caller must not have put bytes in such a gap some other way (the
// COG-WSI head block, for instance, ends before the first tile). Flush before
// closing or syncing the file, and don't interleave other writes to the same
// file while a SeqWriter holds unflushed data.
type SeqWriter struct {
	ws     io.WriteSeeker
	bw     *bufio.Writer
	pos    int64 // file offset the next buffered byte lands at
	hwm    int64 // end of the furthest byte written so far
	valid  bool  // pos/bw reflect the file position (false until the first write)
	maxPad int64
	zeros  []byte
}

// NewSeqWriter returns a SeqWriter over ws with a bufSize-byte buffer that
// zero-fills forward gaps smaller than maxPad bytes.
func NewSeqWriter(ws io.WriteSeeker, bufSize int, maxPad int64) *SeqWriter {
	return &SeqWriter{ws: ws, bw: bufio.NewWriterSize(ws, bufSize), maxPad: maxPad, zeros: make([]byte, maxPad)}
}

// WriteAt writes p at file offset off. See SeqWriter for the contract.
func (s *SeqWriter) WriteAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, fmt.Errorf("tiff: SeqWriter.WriteAt: negative offset %d", off)
	}
	switch gap := off - s.pos; {
	case s.valid && gap == 0:
	case s.valid && gap > 0 && gap < s.maxPad && s.pos >= s.hwm:
		if _, err := s.bw.Write(s.zeros[:gap]); err != nil {
			return 0, err
		}
		s.pos = off
	default:
		if err := s.bw.Flush(); err != nil {
			return 0, err
		}
		if _, err := s.ws.Seek(off, io.SeekStart); err != nil {
			return 0, err
		}
		s.pos, s.valid = off, true
	}
	n, err := s.bw.Write(p)
	s.pos += int64(n)
	if s.pos > s.hwm {
		s.hwm = s.pos
	}
	return n, err
}

// Flush writes any buffered data to the underlying file.
func (s *SeqWriter) Flush() error { return s.bw.Flush() }
