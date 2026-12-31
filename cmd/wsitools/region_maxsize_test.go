package main

import (
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wsilabs/wsireader"
	otresample "github.com/wsilabs/wsireader/resample"

	"github.com/wsilabs/wsitools/internal/source"
)

// peakHeapDuring runs f while sampling the heap, and returns the most
// heap in use above what was in use before.
func peakHeapDuring(f func()) uint64 {
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	base := ms.HeapInuse
	var peak atomic.Uint64
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		var m runtime.MemStats
		for {
			runtime.ReadMemStats(&m)
			if m.HeapInuse > base && m.HeapInuse-base > peak.Load() {
				peak.Store(m.HeapInuse - base)
			}
			select {
			case <-stop:
				return
			case <-time.After(time.Millisecond):
			}
		}
	}()
	f()
	close(stop)
	<-done
	return peak.Load()
}

// TestReadScaledRGBBoundedMemory: a --max-size preview of a whole slide
// streams strips from a coarse level, so its memory is a small fixed amount
// (wsireader's decode-cache budget), not the size of the full-resolution
// raster, nor of the level it reads from.
func TestReadScaledRGBBoundedMemory(t *testing.T) {
	for _, c := range []struct {
		fixture string
		limit   uint64
	}{
		{"ndpi/CMU-1.ndpi", 64 << 20},                         // 51200x38144: a 5.6 GB raster
		{"svs/590_crop_none_imagescope.tif", 64 << 20},        // one uncompressed level
		{"dicom/3DHISTECH-JP2K", 64 << 20},                    // JPEG 2000
		{"cog-wsi/CMU-1-Small-Region_cog-wsi.tiff", 64 << 20}, // small
	} {
		t.Run(c.fixture, func(t *testing.T) {
			path := firstExisting(t, c.fixture)
			if path == "" {
				t.Skip("fixture missing")
			}
			s, err := wsireader.OpenFile(path)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			pl := source.WritePlane(s)
			l0 := pl.Levels[0].Size
			tw, th := thumbDims(l0.W, l0.H, 512)
			var rgb []byte
			peak := peakHeapDuring(func() {
				rgb, err = readScaledRGB(pl, nil, otresample.Box, wsireader.Region{Size: l0}, tw, th, previewStripRows)
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(rgb) != tw*th*3 || max(tw, th) > 512 {
				t.Fatalf("%d bytes for %dx%d", len(rgb), tw, th)
			}
			raster := uint64(l0.W) * uint64(l0.H) * 3
			t.Logf("%dx%d preview of %dx%d: peak heap %.1f MB (full raster %.0f MB)",
				tw, th, l0.W, l0.H, float64(peak)/(1<<20), float64(raster)/(1<<20))
			if peak > c.limit {
				t.Errorf("peak heap %d MB, want at most %d MB", peak>>20, c.limit>>20)
			}
		})
	}
}
