// Package pzlib deflates a buffer into one zlib stream (RFC 1950) on
// several cores, as pigz does: the data is cut into chunks that are
// deflated independently, each but the last ending with a sync flush (an
// empty stored block, which byte-aligns it without ending the stream), so
// the raw deflate outputs concatenate into one valid stream. The Adler-32
// is computed over all of the data. A chunk starts without the previous
// one's window, which costs a little size at each boundary.
package pzlib

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"hash/adler32"
	"runtime"
	"sync"
)

// DefaultChunk is the chunk size Compress uses for chunk <= 0: large enough
// that the lost window at each boundary costs well under 1% of the output.
const DefaultChunk = 1 << 20

// Compress deflates data at level (a compress/flate level) into a zlib
// stream, returned as pieces whose concatenation is the stream: the first
// starts with the zlib header, the last ends with the Adler-32. Each piece
// is one chunk's output, so a container with its own framing (PNG's IDAT
// chunks) can write one frame per piece. chunk is the uncompressed bytes
// per piece (DefaultChunk when <= 0) and workers the goroutines (NumCPU
// when <= 0). progress, when non-nil, is called with each chunk's
// uncompressed byte count as it finishes, from any goroutine.
func Compress(data []byte, level, chunk, workers int, progress func(n int)) ([][]byte, error) {
	if chunk <= 0 {
		chunk = DefaultChunk
	}
	if workers <= 0 {
		workers = runtime.NumCPU()
	}
	n := (len(data) + chunk - 1) / chunk
	if n == 0 {
		n = 1 // an empty input still needs a final block
	}
	pieces := make([][]byte, n)
	errs := make([]error, n)

	var sum uint32
	var sumDone sync.WaitGroup
	sumDone.Add(1)
	go func() {
		defer sumDone.Done()
		sum = adler32.Checksum(data)
	}()

	jobs := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < min(workers, n); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var buf bytes.Buffer
			fw, err := flate.NewWriter(&buf, level)
			for i := range jobs {
				if err != nil {
					errs[i] = err
					continue
				}
				lo, hi := i*chunk, min((i+1)*chunk, len(data))
				buf.Reset()
				fw.Reset(&buf)
				if _, errs[i] = fw.Write(data[lo:hi]); errs[i] != nil {
					continue
				}
				if i == n-1 {
					errs[i] = fw.Close()
				} else {
					errs[i] = fw.Flush()
				}
				pieces[i] = bytes.Clone(buf.Bytes())
				if progress != nil {
					progress(hi - lo)
				}
			}
		}()
	}
	for i := 0; i < n; i++ {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	sumDone.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	// CMF 0x78: deflate, 32 KiB window. FLG 0x9C: the default level, no
	// dictionary, and the check bits that make CMF·256+FLG a multiple of
	// 31. The level bits are informational only.
	pieces[0] = append([]byte{0x78, 0x9c}, pieces[0]...)
	pieces[n-1] = binary.BigEndian.AppendUint32(pieces[n-1], sum)
	return pieces, nil
}
