package render

import (
	"image"

	"golang.org/x/image/vector"
)

// arena hands out scratch images for one frame (glow layers, gradient
// sources, sun and grid layers) and takes them all back when the next frame
// starts. A theme asks for the same layers in the same order every frame, so
// after the first frame drawing allocates almost nothing: no garbage, no GC
// spikes. A nil arena falls back to plain allocation.
type arena struct {
	bufs [][]byte
	n    int
	ras  []*vector.Rasterizer // path rasterizers (each holds a w*h coverage buffer)
	rn   int
	pts  [][2]float64 // polygon scratch, consumed immediately by painter.polygon
	f32  [][]float32
	fn   int
	used int // bytes handed out since reset
}

// floats returns an n-element float32 scratch slice (not cleared), valid
// until the next reset.
func (a *arena) floats(n int) []float32 {
	if a == nil {
		return make([]float32, n)
	}
	a.used += 4 * n
	if a.fn < len(a.f32) && cap(a.f32[a.fn]) >= n {
		f := a.f32[a.fn][:n]
		a.fn++
		return f
	}
	f := make([]float32, n)
	if a.fn < len(a.f32) {
		a.f32[a.fn] = f
	} else {
		a.f32 = append(a.f32, f)
	}
	a.fn++
	return f
}

func (a *arena) reset() {
	if a != nil {
		a.n, a.rn, a.fn, a.used = 0, 0, 0, 0
	}
}

// bytes returns a cleared n-byte slice, valid until the next reset.
func (a *arena) bytes(size int) []byte {
	if a == nil {
		return make([]byte, size)
	}
	a.used += size
	var b []byte
	if a.n < len(a.bufs) && cap(a.bufs[a.n]) >= size {
		b = a.bufs[a.n][:size]
		clear(b)
	} else {
		// Some headroom: glow boxes around changing text vary by a few
		// pixels from frame to frame.
		b = make([]byte, size, size+size/4)
		if a.n < len(a.bufs) {
			a.bufs[a.n] = b
		} else {
			a.bufs = append(a.bufs, b)
		}
	}
	a.n++
	return b
}

// rgba returns a cleared image covering r, valid until the next reset.
func (a *arena) rgba(r image.Rectangle) *image.RGBA {
	if a == nil || r.Empty() {
		return image.NewRGBA(r)
	}
	return &image.RGBA{Pix: a.bytes(4 * r.Dx() * r.Dy()), Stride: 4 * r.Dx(), Rect: r}
}

// alpha returns a cleared mask covering r, valid until the next reset.
func (a *arena) alpha(r image.Rectangle) *image.Alpha {
	if a == nil || r.Empty() {
		return image.NewAlpha(r)
	}
	return &image.Alpha{Pix: a.bytes(r.Dx() * r.Dy()), Stride: r.Dx(), Rect: r}
}

// rasterizer returns a rasterizer reset to w x h. Reset keeps the coverage
// buffer when it is big enough, so these stop allocating after frame one.
func (a *arena) rasterizer(w, h int) *vector.Rasterizer {
	if a == nil {
		return vector.NewRasterizer(w, h)
	}
	a.used += 4 * w * h
	if a.rn < len(a.ras) {
		z := a.ras[a.rn]
		a.rn++
		z.Reset(w, h)
		return z
	}
	z := vector.NewRasterizer(w, h)
	a.ras = append(a.ras, z)
	a.rn++
	return z
}

// trim drops buffers the current theme no longer uses (after a theme switch
// the old theme's layers would otherwise stay allocated).
func (a *arena) trim() {
	if a == nil {
		return
	}
	for i := a.n; i < len(a.bufs); i++ {
		a.bufs[i] = nil
	}
	a.bufs = a.bufs[:a.n]
	for i := a.rn; i < len(a.ras); i++ {
		a.ras[i] = nil
	}
	a.ras = a.ras[:a.rn]
	for i := a.fn; i < len(a.f32); i++ {
		a.f32[i] = nil
	}
	a.f32 = a.f32[:a.fn]
}
