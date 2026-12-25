package retile

import (
	"runtime"
	"sync"
)

// boxDownsample2x reduces an RGBImage by 2× in both dimensions via 2×2 box
// averaging, rounded half up ((a+b+c+d+2)/4), as wsireader's resample.Box
// rounds: truncating darkened each level by about 0.375 on average, which
// added up down the pyramid (wsitools#183). Odd-dimension sources treat the last row/column as duplicated, so
// the output is ceil(srcH/2) × ceil(srcW/2). A large strip is split by rows
// across the cores: it runs on the one goroutine that feeds the levels, so
// done serially it held a JPEG re-encode to about two cores (wsitools#143).
func boxDownsample2x(src *RGBImage) *RGBImage {
	srcW, srcH := src.W, src.H
	if srcW == 0 || srcH == 0 {
		return &RGBImage{Pix: []byte{}, Stride: 0, W: 0, H: 0}
	}
	w := (srcW + 1) / 2
	h := (srcH + 1) / 2
	dst := newPooledRGB(w, h)
	parts := min(runtime.GOMAXPROCS(0), h, w*h/(64*1024)+1)
	if parts <= 1 {
		boxRows(src, dst, 0, h)
		return dst
	}
	var wg sync.WaitGroup
	for p := 0; p < parts; p++ {
		y0, y1 := h*p/parts, h*(p+1)/parts
		wg.Add(1)
		go func() {
			defer wg.Done()
			boxRows(src, dst, y0, y1)
		}()
	}
	wg.Wait()
	return dst
}

// boxRows writes dst's rows [y0, y1) of boxDownsample2x.
func boxRows(src, dst *RGBImage, y0, y1 int) {
	srcW, srcH := src.W, src.H
	w := dst.W
	for y := y0; y < y1; y++ {
		sy1 := min(2*y+1, srcH-1)
		r0 := src.Pix[2*y*src.Stride : 2*y*src.Stride+srcW*3]
		r1 := src.Pix[sy1*src.Stride : sy1*src.Stride+srcW*3]
		d := dst.Pix[y*dst.Stride : y*dst.Stride+w*3]
		for x := 0; x < w; x++ {
			i0 := 6 * x
			i1 := i0 + 3
			if 2*x+1 >= srcW {
				i1 = i0
			}
			di := 3 * x
			d[di] = byte((uint32(r0[i0]) + uint32(r0[i1]) + uint32(r1[i0]) + uint32(r1[i1]) + 2) / 4)
			d[di+1] = byte((uint32(r0[i0+1]) + uint32(r0[i1+1]) + uint32(r1[i0+1]) + uint32(r1[i1+1]) + 2) / 4)
			d[di+2] = byte((uint32(r0[i0+2]) + uint32(r0[i1+2]) + uint32(r1[i0+2]) + uint32(r1[i1+2]) + 2) / 4)
		}
	}
}
