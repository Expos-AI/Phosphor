package render

import (
	"image"
	"image/color"
	"image/draw"
	"math"
	"math/rand"
	"time"
)

// Vivid lifts mid-tones and saturation so the panel looks brighter than its
// fixed backlight would suggest. amount is 0..100. Pure white stays white;
// everything darker is pushed up.
func Vivid(img *image.RGBA, amount int) {
	if amount <= 0 {
		return
	}
	a := float64(min(amount, 100)) / 100
	gamma := 1 / (1 + 0.85*a) // < 1 brightens
	sat := 1 + 0.55*a
	var lut [256]uint8
	for i := range lut {
		lut[i] = uint8(math.Round(255 * math.Pow(float64(i)/255, gamma)))
	}
	s256 := int32(sat * 256)
	for i := 0; i < len(img.Pix); i += 4 {
		r, g, b := int32(img.Pix[i]), int32(img.Pix[i+1]), int32(img.Pix[i+2])
		l := (r*77 + g*150 + b*29) >> 8
		r = l + ((r-l)*s256)>>8
		g = l + ((g-l)*s256)>>8
		b = l + ((b-l)*s256)>>8
		img.Pix[i] = lut[clamp8(r)]
		img.Pix[i+1] = lut[clamp8(g)]
		img.Pix[i+2] = lut[clamp8(b)]
	}
}

func clamp8(v int32) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

func ease(p float64) float64 { // easeInOutCubic
	p = math.Max(0, math.Min(1, p))
	if p < 0.5 {
		return 4 * p * p * p
	}
	return 1 - math.Pow(-2*p+2, 3)/2
}

// Transitions lists the theme-change effects.
var Transitions = []string{"glitch", "fade", "slide", "wipe", "none"}

// Transition blends from→to at progress p (0..1) with the named style.
func Transition(style string, from, to *image.RGBA, p float64, seed int64) *image.RGBA {
	if from == nil || from.Rect != to.Rect || p >= 1 {
		return to
	}
	w, h := to.Rect.Dx(), to.Rect.Dy()
	out := image.NewRGBA(to.Rect)
	e := ease(p)
	switch style {
	case "slide":
		off := int(float64(w) * e)
		draw.Draw(out, image.Rect(-off, 0, w-off, h), from, image.Point{}, draw.Src)
		draw.Draw(out, image.Rect(w-off, 0, 2*w-off, h), to, image.Point{}, draw.Src)
	case "wipe":
		// a glowing diagonal line sweeps across, revealing the new frame
		copy(out.Pix, from.Pix)
		edge := e * float64(w+h)
		for y := 0; y < h; y++ {
			x0 := int(edge) - y
			if x0 <= 0 {
				continue
			}
			x1 := min(x0, w)
			copy(out.Pix[y*out.Stride:y*out.Stride+x1*4], to.Pix[y*to.Stride:y*to.Stride+x1*4])
			for gx := max(0, x0-6); gx < min(w, x0+2); gx++ {
				o := y*out.Stride + gx*4
				out.Pix[o], out.Pix[o+1], out.Pix[o+2] = 255, 255, 255
			}
		}
	case "glitch":
		// fade with torn, RGB-split slices that calm down as it settles
		rng := rand.New(rand.NewSource(seed + int64(p*12)))
		fadeTo(out, from, to, e)
		strength := math.Sin(math.Pi * p) // strongest mid-way
		bands := 4 + rng.Intn(6)
		for i := 0; i < bands; i++ {
			y0 := rng.Intn(h)
			bh := 2 + rng.Intn(int(4+30*strength))
			shift := int((rng.Float64()*2 - 1) * 60 * strength)
			src := to
			if rng.Float64() > e {
				src = from
			}
			for y := y0; y < min(h, y0+bh); y++ {
				for x := 0; x < w; x++ {
					sx := x - shift
					if sx < 0 || sx >= w {
						continue
					}
					o, so := y*out.Stride+x*4, y*src.Stride+sx*4
					// chromatic split: red from the left, blue from the right
					rx := min(w-1, max(0, sx-int(6*strength)))
					bx := min(w-1, max(0, sx+int(6*strength)))
					out.Pix[o] = src.Pix[y*src.Stride+rx*4]
					out.Pix[o+1] = src.Pix[so+1]
					out.Pix[o+2] = src.Pix[y*src.Stride+bx*4+2]
					out.Pix[o+3] = 255
				}
			}
		}
	default: // fade
		fadeTo(out, from, to, e)
	}
	return out
}

func fadeTo(out, a, b *image.RGBA, t float64) {
	k := uint32(t * 256)
	for i := range out.Pix {
		out.Pix[i] = uint8((uint32(a.Pix[i])*(256-k) + uint32(b.Pix[i])*k) >> 8)
	}
}

// SplashDuration is how long the connect animation runs.
const SplashDuration = 2600 * time.Millisecond

// phosphorStops is the brand gradient: the colours of old CRT phosphors.
var phosphorStops = []string{"#ff2a6d", "#ff7a00", "#ffd166", "#39ff9c"}

// Splash draws the boot animation at progress p (0..1): a CRT power-on
// flash, a phosphor ring sweeping in, the core igniting, then the name.
func (r *Renderer) Splash(w, h int, p float64, version string) *image.RGBA {
	r.mu.Lock() // its text uses this renderer's font faces and arena
	defer r.mu.Unlock()
	r.faces.maxPx = 0 // the last frame's canvas may have been smaller
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	fillSolid(dst, color.NRGBA{4, 3, 8, 255})
	s := math.Min(float64(w), float64(h)) / 480
	cx, cy := float64(w)/2, float64(h)/2-26*s
	now := time.Now()

	// 1. CRT power-on: a white line snaps open into a glowing band, then fades.
	if p < 0.2 {
		k := p / 0.2
		band := math.Max(2, float64(h)*0.5*math.Pow(k, 3))
		pt := newPainter(nil, dst)
		pt.begin()
		pt.roundRect(0, float64(h)/2-band/2, float64(w), band, 0)
		a := uint8(255 * (1 - 0.85*k))
		pt.fill(color.NRGBA{235, 255, 245, a})
		withGlow(nil, dst, image.Rect(0, h/2-4, w, h/2+4), 12*s, func(layer *image.RGBA) {
			lp := newPainter(nil, layer)
			lp.begin()
			lp.roundRect(float64(w)*0.5*k*0.6, float64(h)/2-1.5, float64(w)*(1-0.6*k), 3, 1.5)
			lp.fill(color.NRGBA{255, 255, 255, uint8(255 * (1 - k))})
		})
	}

	stops := parseStops(phosphorStops)
	ring := ease(math.Max(0, math.Min(1, (p-0.12)/0.45)))
	rot := -90 + p*120
	d := 300 * s
	if ring > 0 {
		box := image.Rect(int(cx-d/2-40), int(cy-d/2-40), int(cx+d/2+40), int(cy+d/2+40))
		withGlow(nil, dst, box, 11*s, func(layer *image.RGBA) {
			pt := newPainter(nil, layer)
			// main phosphor arc (300°, like the icon)
			pt.begin()
			pt.arcBand(cx, cy, d/2-12*s, 20*s, rot+30, rot+30+300*ring)
			pt.fillSrc(conicGrad(nil, layer.Bounds(), cx, cy, rot+30, 300, stops, 0, false))
			// counter-rotating tick ring
			pt.begin()
			n := 60
			for i := 0; i < int(float64(n)*ring); i++ {
				a0 := -rot*1.4 + float64(i)*6
				pt.arc(cx, cy, d/2-44*s, 4*s, a0, a0+3, false)
			}
			pt.fill(color.NRGBA{255, 190, 120, 150})
			// core ignites: a hot white dot inside an amber bloom
			core := ease(math.Max(0, math.Min(1, (p-0.3)/0.3)))
			if core > 0 {
				beat := 1 + 0.06*math.Sin(float64(now.UnixMilli()%100000)/1000*2*math.Pi*1.2)
				for _, l := range []struct {
					r float64
					c color.NRGBA
				}{{58, color.NRGBA{255, 140, 50, 70}}, {42, color.NRGBA{255, 190, 110, 140}}, {27, color.NRGBA{255, 232, 200, 230}}, {16, color.NRGBA{255, 255, 255, 255}}} {
					pt.begin()
					pt.circle(cx, cy, l.r*s*core*beat)
					pt.fill(l.c)
				}
				// three particles orbiting the core
				pt.begin()
				for k := 0; k < 3; k++ {
					a := (rot*3 + float64(k)*120) * math.Pi / 180
					rr := 78 * s * core
					pt.circle(cx+rr*math.Sin(a), cy-rr*math.Cos(a), 4.5*s*core)
				}
				pt.fill(color.NRGBA{120, 255, 190, 230})
			}
		})
	}

	text := ease(math.Max(0, math.Min(1, (p-0.48)/0.3)))
	if text > 0 {
		wd := &Widget{Kind: "text", Text: "PHOSPHOR", Font: "Orbitron Black", Size: 42, Align: "center",
			Gradient: phosphorStops, Opacity: math.Max(0.01, text)}
		g := geom{x: cx, y: cy + d/2 + 50*s, s: s}
		c := Context{Now: now}
		x, y, bw, bh := r.measure(wd, g, c)
		withGlow(nil, dst, rectOf(x, y, bw, bh), 6*s, func(layer *image.RGBA) { r.drawText(layer, wd, g, wd.Text, c) })
		sub := &Widget{Kind: "text", Text: "COOLER DISPLAY  //  v" + version, Font: "Share Tech Mono", Size: 16, Align: "center",
			Color: "#c9a98a", Opacity: math.Max(0.01, text)}
		r.drawText(dst, sub, geom{x: cx, y: cy + d/2 + 88*s, s: s}, sub.Text, c)
	}
	scanlines(dst, dst.Bounds(), color.NRGBA{0, 0, 0, 60}, int(math.Max(2, 3*s)))
	if p > 0.86 {
		darken(dst, (p-0.86)/0.14)
	}
	return dst
}
