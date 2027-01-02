package main

import (
	"bufio"
	"compress/flate"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"os"
	"runtime"
	"sync"

	"github.com/wsilabs/wsireader/decoder"

	"github.com/wsilabs/wsitools/internal/pzlib"
)

// writePNG writes img (RGB8 or RGBA8) as an 8-bit PNG, truecolor or
// truecolor with alpha, with profile in an iCCP chunk when it isn't
// empty. It uses every core (wsitools#282): the rows are filtered in
// parallel, each with the filter whose output has the smallest sum of
// absolute values (libpng's and image/png's heuristic), and the filtered
// image is deflated in independent chunks (pzlib), one IDAT each. Encoding
// reports progress in rows.
func writePNG(path string, img *decoder.Image, profile []byte) error {
	spp := img.Format.BytesPerPixel()
	var colorType byte
	switch spp {
	case 3:
		colorType = 2 // truecolor
	case 4:
		colorType = 6 // truecolor with alpha
	default:
		return fmt.Errorf("png: %d samples per pixel", spp)
	}
	bar := newRowProgress("encoding", int64(img.Height))
	defer bar.Wait()

	pix := regionPixels(img)
	rowBytes := img.Width * spp
	filtered := filterPNGRows(pix, img.Width, img.Height, spp)

	// Compression is the slow part: count it in rows, as chunks finish.
	var mu sync.Mutex
	var doneBytes, doneRows int64
	lineBytes := int64(rowBytes + 1)
	pieces, err := pzlib.Compress(filtered, flate.DefaultCompression, 0, 0, func(n int) {
		mu.Lock()
		doneBytes += int64(n)
		rows := doneBytes/lineBytes - doneRows
		doneRows += rows
		mu.Unlock()
		bar.Add(rows)
	})
	if err != nil {
		return err
	}
	bar.Add(int64(img.Height) - doneRows)

	f, err := os.Create(path)
	if err != nil {
		return err
	}
	w := bufio.NewWriterSize(f, 1<<20)
	werr := func() error {
		if _, err := w.WriteString("\x89PNG\r\n\x1a\n"); err != nil {
			return err
		}
		ihdr := make([]byte, 13)
		binary.BigEndian.PutUint32(ihdr[0:], uint32(img.Width))
		binary.BigEndian.PutUint32(ihdr[4:], uint32(img.Height))
		ihdr[8], ihdr[9] = 8, colorType // bit depth, color type; compression, filter, interlace 0
		if err := writePNGChunk(w, "IHDR", ihdr); err != nil {
			return err
		}
		if len(profile) > 0 {
			iccp, err := pngICCPData(profile)
			if err != nil {
				return err
			}
			if err := writePNGChunk(w, "iCCP", iccp); err != nil {
				return err
			}
		}
		for _, p := range pieces {
			if err := writePNGChunk(w, "IDAT", p); err != nil {
				return err
			}
		}
		if err := writePNGChunk(w, "IEND", nil); err != nil {
			return err
		}
		return w.Flush()
	}()
	if werr != nil {
		f.Close()
		return werr
	}
	return f.Close()
}

// writePNGChunk writes one PNG chunk: length, type, data, CRC-32 of type
// and data.
func writePNGChunk(w *bufio.Writer, typ string, data []byte) error {
	var hdr [8]byte
	binary.BigEndian.PutUint32(hdr[:4], uint32(len(data)))
	copy(hdr[4:], typ)
	crc := crc32.NewIEEE()
	crc.Write(hdr[4:])
	crc.Write(data)
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if _, err := w.Write(data); err != nil {
		return err
	}
	var sum [4]byte
	binary.BigEndian.PutUint32(sum[:], crc.Sum32())
	_, err := w.Write(sum[:])
	return err
}

// filterPNGRows is pix (h rows of w·spp bytes) as PNG scanlines: each row
// led by its filter type byte and filtered with it, rows spread over every
// core.
func filterPNGRows(pix []byte, w, h, spp int) []byte {
	rowBytes := w * spp
	line := rowBytes + 1
	out := make([]byte, h*line)
	workers := min(runtime.NumCPU(), max(1, h))
	band := (h + workers - 1) / workers
	var wg sync.WaitGroup
	for y0 := 0; y0 < h; y0 += band {
		wg.Add(1)
		go func(y0, y1 int) {
			defer wg.Done()
			var cand [5][]byte
			for i := range cand {
				cand[i] = make([]byte, rowBytes)
			}
			for y := y0; y < y1; y++ {
				var prev []byte
				if y > 0 {
					prev = pix[(y-1)*rowBytes : y*rowBytes]
				}
				ft := filterPNGRow(&cand, pix[y*rowBytes:(y+1)*rowBytes], prev, spp)
				out[y*line] = ft
				copy(out[y*line+1:(y+1)*line], cand[ft])
			}
		}(y0, min(y0+band, h))
	}
	wg.Wait()
	return out
}

// filterPNGRow fills cand with cur under each of PNG's five filters (None,
// Sub, Up, Average, Paeth; prev is the row above, nil for the first) and
// returns the one whose bytes, read as signed, have the smallest sum of
// absolute values.
func filterPNGRow(cand *[5][]byte, cur, prev []byte, spp int) byte {
	n := len(cur)
	copy(cand[0], cur)
	for i := 0; i < n; i++ {
		var a, b, c byte
		if i >= spp {
			a = cur[i-spp]
		}
		if prev != nil {
			b = prev[i]
			if i >= spp {
				c = prev[i-spp]
			}
		}
		x := cur[i]
		cand[1][i] = x - a
		cand[2][i] = x - b
		cand[3][i] = x - byte((int(a)+int(b))/2)
		cand[4][i] = x - paeth(a, b, c)
	}
	best, bestSum := byte(0), -1
	for ft := range cand {
		sum := 0
		for _, v := range cand[ft] {
			s := int(int8(v))
			if s < 0 {
				s = -s
			}
			sum += s
			if bestSum >= 0 && sum >= bestSum {
				break
			}
		}
		if bestSum < 0 || sum < bestSum {
			best, bestSum = byte(ft), sum
		}
	}
	return best
}

// paeth is PNG's Paeth predictor of the byte after a (left), b (above)
// and c (above left).
func paeth(a, b, c byte) byte {
	p := int(a) + int(b) - int(c)
	pa, pb, pc := p-int(a), p-int(b), p-int(c)
	if pa < 0 {
		pa = -pa
	}
	if pb < 0 {
		pb = -pb
	}
	if pc < 0 {
		pc = -pc
	}
	if pa <= pb && pa <= pc {
		return a
	}
	if pb <= pc {
		return b
	}
	return c
}
