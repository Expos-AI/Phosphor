package render

import (
	"image"
	"image/color"
	"image/draw"
	"math"
	"strconv"
	"strings"

	"golang.org/x/image/vector"
)

// ParseColor accepts #rgb, #rrggbb and #rrggbbaa.
func ParseColor(s string, fallback color.NRGBA) color.NRGBA {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if len(s) != 6 && len(s) != 8 {
		return fallback
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return fallback
	}
	if len(s) == 6 {
		return color.NRGBA{uint8(v >> 16), uint8(v >> 8), uint8(v), 255}
	}
	return color.NRGBA{uint8(v >> 24), uint8(v >> 16), uint8(v >> 8), uint8(v)}
}

func withOpacity(c color.NRGBA, op float64) color.NRGBA {
	if op <= 0 || op >= 1 {
		return c
	}
	c.A = uint8(float64(c.A) * op)
	return c
}

// painter wraps a vector rasterizer sized to its target. Coordinates are
// always canvas coordinates, even when the target is an offset layer.
type painter struct {
	dst    *image.RGBA
	r      *vector.Rasterizer
	ox, oy float64
	ar     *arena
}

// newPainter takes its rasterizer and masks from ar (nil = allocate).
func newPainter(ar *arena, dst *image.RGBA) *painter {
	b := dst.Bounds()
	return &painter{dst: dst, r: ar.rasterizer(b.Dx(), b.Dy()), ox: float64(b.Min.X), oy: float64(b.Min.Y), ar: ar}
}

// fillSrc fills the current path with an image sampled at canvas coordinates
// (used for gradients). The path is rasterised to an alpha mask on the fast
// path and the source is composited through it.
func (p *painter) fillSrc(src *image.RGBA) {
	b := p.dst.Bounds()
	mask := p.ar.alpha(b)
	p.r.Draw(mask, b, image.Opaque, image.Point{})
	compositeMasked(p.dst, src, mask, b.Intersect(src.Bounds()))
}

// compositeMasked blends src over dst through mask (both RGBA premultiplied).
func compositeMasked(dst, src *image.RGBA, mask *image.Alpha, r image.Rectangle) {
	for y := r.Min.Y; y < r.Max.Y; y++ {
		mo := mask.PixOffset(r.Min.X, y)
		so := src.PixOffset(r.Min.X, y)
		do := dst.PixOffset(r.Min.X, y)
		for x := r.Min.X; x < r.Max.X; x, mo, so, do = x+1, mo+1, so+4, do+4 {
			m := uint32(mask.Pix[mo])
			if m == 0 {
				continue
			}
			sa := uint32(src.Pix[so+3]) * m / 255
			if sa == 0 {
				continue
			}
			inv := 255 - sa
			for c := 0; c < 3; c++ {
				dst.Pix[do+c] = uint8((uint32(src.Pix[so+c])*m/255 + uint32(dst.Pix[do+c])*inv/255))
			}
			dst.Pix[do+3] = uint8(sa + uint32(dst.Pix[do+3])*inv/255)
		}
	}
}

func (p *painter) begin() {
	b := p.dst.Bounds()
	p.r.Reset(b.Dx(), b.Dy())
}

func (p *painter) fill(c color.NRGBA) {
	if c.A == 0 {
		return
	}
	p.r.Draw(p.dst, p.dst.Bounds(), image.NewUniform(c), image.Point{})
}

// line adds a straight stroke of width w.
func (p *painter) line(x0, y0, x1, y1, w float64) {
	dx, dy := x1-x0, y1-y0
	l := math.Hypot(dx, dy)
	if l == 0 {
		return
	}
	nx, ny := -dy/l*w/2, dx/l*w/2
	p.polygon([][2]float64{{x0 + nx, y0 + ny}, {x1 + nx, y1 + ny}, {x1 - nx, y1 - ny}, {x0 - nx, y0 - ny}})
}

func (p *painter) polygon(pts [][2]float64) {
	if len(pts) < 3 {
		return
	}
	p.r.MoveTo(float32(pts[0][0]-p.ox), float32(pts[0][1]-p.oy))
	for _, q := range pts[1:] {
		p.r.LineTo(float32(q[0]-p.ox), float32(q[1]-p.oy))
	}
	p.r.ClosePath()
}

func arcPoints(cx, cy, r, a0, a1 float64) [][2]float64 {
	return appendArc(nil, cx, cy, r, a0, a1)
}

// maxArcPoints is far more than any arc needs (a full circle takes 121); it
// keeps a wild angle from asking for millions of points.
const maxArcPoints = 2048

// appendArc appends the arc's points to pts.
func appendArc(pts [][2]float64, cx, cy, r, a0, a1 float64) [][2]float64 {
	// angles in degrees, 0 = 12 o'clock, clockwise
	span := math.Abs(a1 - a0)
	if math.IsNaN(span) || math.IsInf(span, 0) {
		return pts
	}
	n := int(math.Ceil(math.Min(span, 3*maxArcPoints)/3)) + 1
	if n < 2 {
		n = 2
	}
	for i := 0; i < n; i++ {
		a := (a0 + (a1-a0)*float64(i)/float64(n-1)) * math.Pi / 180
		pts = append(pts, [2]float64{cx + r*math.Sin(a), cy - r*math.Cos(a)})
	}
	return pts
}

// scratch returns an empty point slice to build one polygon in.
func (p *painter) scratch() [][2]float64 {
	if p.ar == nil {
		return nil
	}
	return p.ar.pts[:0]
}

func (p *painter) keep(pts [][2]float64) {
	if p.ar != nil {
		p.ar.pts = pts[:0]
	}
}

func (p *painter) circle(cx, cy, r float64) {
	pts := appendArc(p.scratch(), cx, cy, r, 0, 360)
	p.polygon(pts)
	p.keep(pts)
}

// arcBand adds a thick arc with round caps.
func (p *painter) arcBand(cx, cy, r, thick, a0, a1 float64) { p.arc(cx, cy, r, thick, a0, a1, true) }

// arc adds a thick arc, optionally with round caps.
func (p *painter) arc(cx, cy, r, thick, a0, a1 float64, caps bool) {
	if math.Abs(a1-a0) < 0.01 {
		return
	}
	pts := appendArc(p.scratch(), cx, cy, r+thick/2, a0, a1)
	pts = appendArc(pts, cx, cy, r-thick/2, a1, a0)
	p.polygon(pts)
	p.keep(pts)
	if !caps {
		return
	}
	for _, a := range []float64{a0, a1} {
		rad := a * math.Pi / 180
		p.circle(cx+r*math.Sin(rad), cy-r*math.Cos(rad), thick/2)
	}
}

func (p *painter) roundRect(x, y, w, h, rad float64) {
	if w <= 0 || h <= 0 {
		return
	}
	rad = math.Max(0, math.Min(rad, math.Min(w, h)/2))
	if rad < 0.5 {
		p.polygon([][2]float64{{x, y}, {x + w, y}, {x + w, y + h}, {x, y + h}})
		return
	}
	var pts [][2]float64
	pts = append(pts, arcPoints(x+w-rad, y+rad, rad, 0, 90)...)
	pts = append(pts, arcPoints(x+w-rad, y+h-rad, rad, 90, 180)...)
	pts = append(pts, arcPoints(x+rad, y+h-rad, rad, 180, 270)...)
	pts = append(pts, arcPoints(x+rad, y+rad, rad, 270, 360)...)
	p.polygon(pts)
}

func fillSolid(dst *image.RGBA, c color.NRGBA) {
	draw.Draw(dst, dst.Bounds(), image.NewUniform(c), image.Point{}, draw.Src)
}

func fillGradient(dst *image.RGBA, c1, c2 color.NRGBA, angle float64) {
	b := dst.Bounds()
	w, h := float64(b.Dx()), float64(b.Dy())
	a := angle * math.Pi / 180
	dx, dy := math.Sin(a), -math.Cos(a)
	// project corners to find the span
	span := math.Abs(w*dx) + math.Abs(h*dy)
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			t := ((float64(x)-w/2)*dx+(float64(y)-h/2)*dy)/span + 0.5
			t = math.Max(0, math.Min(1, t))
			i := dst.PixOffset(x, y)
			dst.Pix[i+0] = lerp8(c1.R, c2.R, t)
			dst.Pix[i+1] = lerp8(c1.G, c2.G, t)
			dst.Pix[i+2] = lerp8(c1.B, c2.B, t)
			dst.Pix[i+3] = 255
		}
	}
}

func lerp8(a, b uint8, t float64) uint8 { return uint8(float64(a) + (float64(b)-float64(a))*t + 0.5) }

// darken multiplies every pixel by (1-amount).
func darken(img *image.RGBA, amount float64) {
	if amount <= 0 {
		return
	}
	k := uint32((1 - math.Min(amount, 1)) * 256)
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i] = uint8(uint32(img.Pix[i]) * k >> 8)
		img.Pix[i+1] = uint8(uint32(img.Pix[i+1]) * k >> 8)
		img.Pix[i+2] = uint8(uint32(img.Pix[i+2]) * k >> 8)
	}
}
