package render

import (
	"image"
	"image/color"
	"image/draw"
	"math"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"
)

// Render draws theme t onto a fresh w x h canvas.
func (r *Renderer) Render(t *Theme, w, h int, c Context) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	r.RenderTo(dst, t, c)
	return dst
}

// Scratch layers stay allocated between frames, one set per widget, so their
// total is what a theme costs in memory. A crafted theme (hundreds of
// full-screen glowing gradients, or of screen-high texts) could ask for
// gigabytes or for minutes per frame, with the renderer locked meanwhile.
// Past these budgets the remaining widgets are skipped. The busiest preset
// uses 11 canvases' worth of layers and draws in milliseconds.
const (
	frameBudgetMin      = 96 << 20
	frameBudgetCanvases = 48 // x the canvas's own size
	frameTimeBudget     = 5 * time.Second
)

// RenderTo draws theme t onto dst (its bounds set the size), overwriting it.
// The panel's render loop uses it with a buffer it keeps, so steady-state
// drawing doesn't allocate a new canvas every frame.
func (r *Renderer) RenderTo(dst *image.RGBA, t *Theme, c Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c.Now.IsZero() {
		c.Now = time.Now()
	}
	w, h := dst.Rect.Dx(), dst.Rect.Dy()
	if t.Name != r.arenaTheme || w != r.arenaW || h != r.arenaH {
		r.ar.trim() // layers sized for the previous theme or canvas
		r.arenaTheme, r.arenaW, r.arenaH = t.Name, w, h
	}
	r.ar.reset()
	r.faces.maxPx = 2 * float64(max(w, h)) // no real text is taller than the screen
	r.lastErr = ""
	r.busy = false
	if !c.NoSmooth {
		c.Value = r.smoothed(t.Name, c.Now, c.Value)
	}
	r.background(dst, t, c)

	lay := newLayout(t, w, h, c)
	if lay.round {
		lay.k = lay.circleScale(r, t, c)
	}
	s := lay.s
	if r.usedHist == nil {
		r.usedHist = map[string]bool{}
	}
	usedHist := r.usedHist
	clear(usedHist)
	budget, start := max(frameBudgetMin, frameBudgetCanvases*len(dst.Pix)), time.Now()
	for i := range t.Widgets {
		wd := &t.Widgets[i]
		if wd.Hidden {
			continue
		}
		if wd.Kind == "graph" {
			usedHist[wd.Sensor] = true
		}
		if r.ar.used > budget || time.Since(start) > frameTimeBudget {
			r.setErr("this theme is too heavy to draw; some widgets are left out")
			continue
		}
		g := lay.place(r, wd, c)
		if wd.Glow > 0 {
			x, y, bw, bh := r.measure(wd, g, c)
			box := image.Rect(int(x)-2, int(y)-2, int(x+bw)+3, int(y+bh)+3)
			withGlow(&r.ar, dst, box, wd.Glow*s, func(layer *image.RGBA) { r.drawWidget(layer, t, wd, g, c) })
			continue
		}
		r.drawWidget(dst, t, wd, g, c)
	}
	for k := range r.hist {
		if !usedHist[k] {
			delete(r.hist, k)
		}
	}
}

func (r *Renderer) widgetText(wd *Widget, c Context) string {
	switch wd.Kind {
	case "sensor":
		return r.sensorText(wd, c)
	case "clock":
		f := wd.Format
		if f == "" {
			f = "HH:mm"
		}
		return wd.Text + FormatClock(ClockPattern(f, c.Clock), c.Now) + wd.Suffix
	}
	return wd.Text
}

func (r *Renderer) drawWidget(dst *image.RGBA, t *Theme, wd *Widget, g geom, c Context) {
	// Rasterise only over the widget's own area: filling a path costs time
	// proportional to the painter's size, not the shape's.
	x, y, w, h := r.measure(wd, g, c)
	area := rectOf(x, y, w, h).Inset(-3).Intersect(dst.Bounds())
	if area.Empty() {
		area = dst.Bounds()
	}
	p := newPainter(&r.ar, dst.SubImage(area).(*image.RGBA))
	switch wd.Kind {
	case "text", "sensor", "clock":
		r.drawText(dst, wd, g, r.widgetText(wd, c), c)
	case "bar":
		r.drawBar(p, wd, g, c)
	case "ring":
		r.drawRing(p, wd, g, c)
	case "graph":
		r.drawGraph(p, wd, g, c)
	case "rect":
		p.begin()
		p.roundRect(g.x, g.y, g.w, g.h, wd.Radius*g.s)
		if src := r.gradSrc(wd, rectOf(g.x, g.y, g.w, g.h), 0, c); src != nil {
			p.fillSrc(src)
		} else {
			p.fill(withOpacity(ParseColor(wd.Color, color.NRGBA{255, 255, 255, 255}), wd.Opacity))
		}
	case "image":
		r.drawImage(dst, t, wd, g)
	case "sun":
		stops := parseStops(wd.Gradient)
		if len(stops) < 2 {
			stops = parseStops(GradientPresets["Synthwave"])
		}
		bands := wd.Count
		if bands == 0 {
			bands = 7
		}
		sunLayer(&r.ar, dst, g.x, g.y, g.w, stops, bands, phase(c.Now, wd.Spin))
	case "grid":
		lines := wd.Count
		if lines == 0 {
			lines = 12
		}
		gridLayer(&r.ar, dst, rectOf(g.x, g.y, g.w, g.h), withOpacity(ParseColor(wd.Color, color.NRGBA{255, 60, 200, 255}), wd.Opacity),
			lines, wd.Thickness*g.s, phase(c.Now, wd.Spin))
	case "scanlines":
		rect := dst.Bounds()
		if g.w > 0 && g.h > 0 {
			rect = rectOf(g.x, g.y, g.w, g.h)
		}
		scanlines(dst, rect, ParseColor(wd.Color, color.NRGBA{0, 0, 0, 70}), int(clampTo(wd.Thickness*g.s, 2, 1<<20)))
	case "brackets":
		r.drawBrackets(p, wd, g, c)
	case "rain":
		r.drawRain(dst, t, wd, g, c)
	case "warp":
		r.drawWarp(p, t, wd, g, c)
	case "calendar":
		r.drawCalendar(dst, p, wd, g, c)
	case "weather":
		r.drawWeather(dst, p, wd, g, c)
	}
}

func rectOf(x, y, w, h float64) image.Rectangle {
	return image.Rect(int(math.Floor(x)), int(math.Floor(y)), int(math.Ceil(x+w)), int(math.Ceil(y+h)))
}

// gradSrc returns a linear gradient image over rect for widgets with a
// gradient, or nil to use the flat colour.
func (r *Renderer) gradSrc(wd *Widget, rect image.Rectangle, angle float64, c Context) *image.RGBA {
	stops := parseStops(wd.Gradient)
	if len(stops) < 2 || rect.Empty() {
		return nil
	}
	img := linearGrad(&r.ar, rect, stops, angle, phase(c.Now, wd.Spin), wd.Spin != 0)
	if wd.Opacity > 0 && wd.Opacity < 1 {
		k := uint32(wd.Opacity * 256)
		for i := range img.Pix {
			img.Pix[i] = uint8(uint32(img.Pix[i]) * k >> 8)
		}
	}
	return img
}

func (r *Renderer) drawText(dst *image.RGBA, wd *Widget, g geom, text string, c Context) {
	if text == "" {
		return
	}
	face := r.faces.face(wd.Font, wd.Size*g.s)
	m := face.Metrics()
	adv := font.MeasureString(face, text)
	x := fixed.Int26_6(g.x * 64)
	switch wd.Align {
	case "center":
		x -= adv / 2
	case "right":
		x -= adv
	}
	// y is the vertical centre of the text.
	base := fixed.Int26_6(g.y*64) + (m.Ascent-m.Descent)/2
	col := withOpacity(ParseColor(wd.Color, color.NRGBA{255, 255, 255, 255}), wd.Opacity)
	if wd.Kind == "sensor" && wd.Warn != 0 && wd.Color3 != "" {
		if rd, ok := lookup(c, wd.Sensor); ok && rd.Value >= wd.Warn {
			col = r.alertColor(wd, rd.Value, c.Now)
		}
	}
	put := func(src image.Image, dx, dy fixed.Int26_6) {
		d := font.Drawer{Dst: dst, Src: src, Face: face, Dot: fixed.Point26_6{X: x + dx, Y: base + dy}}
		d.DrawString(text)
	}
	if wd.Shadow {
		off := fixed.Int26_6(math.Max(1, wd.Size*g.s/18) * 64)
		put(image.NewUniform(color.NRGBA{0, 0, 0, uint8(float64(col.A) * 0.6)}), off, off)
	}
	if wd.Chroma > 0 {
		off := fixed.Int26_6(wd.Chroma * g.s * 64)
		a := withOpacity(ParseColor(wd.Color2, color.NRGBA{255, 0, 60, 255}), 0.75)
		b := withOpacity(ParseColor(wd.Color3, color.NRGBA{0, 240, 255, 255}), 0.75)
		put(image.NewUniform(a), -off, 0)
		put(image.NewUniform(b), off, 0)
	}
	if len(wd.Gradient) > 0 {
		x0 := int(x>>6) - 1
		rect := image.Rect(x0, int((base-m.Ascent)>>6)-1, x0+int(adv>>6)+3, int((base+m.Descent)>>6)+2)
		// A long line in a huge font is far wider than the screen; the
		// gradient and its mask only need the part near it. (dst may be a
		// glow layer, so the limit comes from the canvas.)
		m := max(dst.Rect.Max.X, dst.Rect.Max.Y, r.arenaW, r.arenaH)
		rect = rect.Intersect(image.Rect(-m/2, -m/2, m+m/2, m+m/2))
		if gs := r.gradSrc(wd, rect, 0, c); gs != nil {
			// font.Drawer samples Src from its origin, so render the glyphs
			// as a mask and paint the gradient through it.
			mask := r.ar.alpha(rect)
			d := font.Drawer{Dst: mask, Src: image.Opaque, Face: face, Dot: fixed.Point26_6{X: x, Y: base}}
			d.DrawString(text)
			draw.DrawMask(dst, rect, gs, rect.Min, mask, rect.Min, draw.Over)
			return
		}
	}
	put(image.NewUniform(col), 0, 0)
}

func fraction(wd *Widget, v float64) float64 {
	span := wd.Max - wd.Min
	f := (v - wd.Min) / span
	if span == 0 || f != f { // NaN (a broken reading) must not become a loop count
		return 0
	}
	return math.Max(0, math.Min(1, f))
}

func gaugeColor(wd *Widget, v float64) color.NRGBA {
	c := ParseColor(wd.Color, color.NRGBA{0x4f, 0xc3, 0xf7, 255})
	if warn(wd, v) {
		c = ParseColor(wd.Color3, c)
	}
	return withOpacity(c, wd.Opacity)
}

// alertColor is gaugeColor plus a heartbeat pulse while over the warn level.
func (r *Renderer) alertColor(wd *Widget, v float64, now time.Time) color.NRGBA {
	col := gaugeColor(wd, v)
	if warn(wd, v) {
		r.busy = true
		k := pulse(now)
		col.A = uint8(float64(col.A) * (0.45 + 0.55*k))
	}
	return col
}

// pulse is a 0..1 heartbeat at ~1.4 Hz.
func pulse(now time.Time) float64 {
	t := float64(now.UnixMilli()%100000) / 1000
	return 0.5 + 0.5*math.Sin(2*math.Pi*1.4*t)
}

func warn(wd *Widget, v float64) bool { return wd.Warn != 0 && v >= wd.Warn && wd.Color3 != "" }

func (r *Renderer) drawBar(p *painter, wd *Widget, g geom, c Context) {
	rad := wd.Radius * g.s
	track := withOpacity(ParseColor(wd.Color2, color.NRGBA{255, 255, 255, 40}), wd.Opacity)
	rd, ok := lookup(c, wd.Sensor)
	f, v := 0.0, 0.0
	if ok {
		v = rd.Value
		f = fraction(wd, v)
	}
	var src *image.RGBA
	if !warn(wd, v) {
		src = r.gradSrc(wd, rectOf(g.x, g.y, g.w, g.h), map[bool]float64{true: 270, false: 0}[wd.Vertical], c)
	}
	fillWith := func() {
		if src != nil {
			p.fillSrc(src)
		} else {
			p.fill(r.alertColor(wd, v, c.Now))
		}
	}
	if n := min(wd.Segments, maxSegments); n > 1 {
		gap := wd.Gap * g.s
		if wd.Gap == 0 {
			gap = 3 * g.s
		}
		lit := int(math.Round(f * float64(n)))
		seg := func(i int) {
			if wd.Vertical {
				sh := (g.h - gap*float64(n-1)) / float64(n)
				p.roundRect(g.x, g.y+g.h-float64(i+1)*sh-float64(i)*gap, g.w, sh, rad)
			} else {
				sw := (g.w - gap*float64(n-1)) / float64(n)
				p.roundRect(g.x+float64(i)*(sw+gap), g.y, sw, g.h, rad)
			}
		}
		// one fill for all unlit blocks, one for all lit ones
		p.begin()
		for i := lit; i < n; i++ {
			seg(i)
		}
		p.fill(track)
		if lit > 0 {
			p.begin()
			for i := 0; i < lit; i++ {
				seg(i)
			}
			fillWith()
		}
		return
	}
	p.begin()
	p.roundRect(g.x, g.y, g.w, g.h, rad)
	p.fill(track)
	if f <= 0 {
		return
	}
	p.begin()
	if wd.Vertical {
		fh := g.h * f
		p.roundRect(g.x, g.y+g.h-fh, g.w, fh, rad)
	} else {
		p.roundRect(g.x, g.y, g.w*f, g.h, rad)
	}
	fillWith()
}

func (r *Renderer) drawRing(p *painter, wd *Widget, g geom, c Context) {
	d := g.w
	if d <= 0 {
		d = 200 * g.s
	}
	thick := wd.Thickness * g.s
	rad := d/2 - thick/2
	track := withOpacity(ParseColor(wd.Color2, color.NRGBA{255, 255, 255, 40}), wd.Opacity)
	rd, ok := lookup(c, wd.Sensor)
	f, v := 0.0, 0.0
	if ok {
		v = rd.Value
		f = fraction(wd, v)
	} else if wd.Sensor == "" {
		f = 1 // decorative ring: fully lit
	}
	start := wd.StartAngle
	if wd.Rotate != 0 {
		start = math.Mod(start+wd.Rotate*float64(c.Now.UnixMilli()%3_600_000)/1000, 360)
	}
	var src *image.RGBA
	if stops := parseStops(wd.Gradient); len(stops) >= 2 && !warn(wd, v) {
		for i := range stops {
			stops[i] = withOpacity(stops[i], wd.Opacity)
		}
		box := rectOf(g.x-d/2, g.y-d/2, d, d).Intersect(p.dst.Bounds())
		src = conicGrad(&r.ar, box, g.x, g.y, start, wd.Sweep, stops, phase(c.Now, wd.Spin), wd.Spin != 0 || wd.Rotate != 0)
	}
	fillWith := func() {
		if src != nil {
			p.fillSrc(src)
		} else {
			p.fill(r.alertColor(wd, v, c.Now))
		}
	}
	if n := min(wd.Segments, maxSegments); n > 1 {
		gap := wd.Gap
		if gap == 0 {
			gap = 2.5
		}
		step := wd.Sweep / float64(n)
		lit := int(math.Round(f * float64(n)))
		seg := func(i int) {
			a0 := start + float64(i)*step + gap/2
			p.arc(g.x, g.y, rad, thick, a0, a0+step-gap, false)
		}
		p.begin()
		for i := lit; i < n; i++ {
			seg(i)
		}
		p.fill(track)
		if lit > 0 {
			p.begin()
			for i := 0; i < lit; i++ {
				seg(i)
			}
			fillWith()
		}
		return
	}
	p.begin()
	p.arcBand(g.x, g.y, rad, thick, start, start+wd.Sweep)
	p.fill(track)
	if f <= 0.002 {
		return
	}
	p.begin()
	p.arcBand(g.x, g.y, rad, thick, start, start+wd.Sweep*f)
	fillWith()
}

type history struct {
	vals []float64
	last time.Time
}

func (r *Renderer) drawGraph(p *painter, wd *Widget, g geom, c Context) {
	hs := r.hist[wd.Sensor]
	if hs == nil {
		hs = &history{}
		r.hist[wd.Sensor] = hs
	}
	if rd, ok := lookup(c, wd.Sensor); ok && c.Now.Sub(hs.last) >= time.Second {
		hs.vals = append(hs.vals, rd.Value)
		hs.last = c.Now
		if n := max(wd.History, 5); len(hs.vals) > n {
			hs.vals = hs.vals[len(hs.vals)-n:]
		}
	}
	p.begin()
	p.roundRect(g.x, g.y, g.w, g.h, wd.Radius*g.s)
	p.fill(withOpacity(ParseColor(wd.Color2, color.NRGBA{255, 255, 255, 20}), wd.Opacity))
	n := max(wd.History, 5)
	// Faint guide lines at 25/50/75% so the chart reads as a chart even
	// while its history is still filling up.
	guide := ParseColor(wd.Color, color.NRGBA{255, 255, 255, 255})
	guide.A = uint8(float64(guide.A) * 0.12)
	p.begin()
	for _, f := range []float64{0.25, 0.5, 0.75} {
		y := g.y + g.h*f
		p.line(g.x+g.w*0.02, y, g.x+g.w*0.98, y, math.Max(1, g.s))
	}
	p.fill(withOpacity(guide, wd.Opacity))
	if len(hs.vals) == 0 {
		return
	}
	th := math.Max(1.5, wd.Thickness*g.s/5)
	step := g.w / float64(n-1)
	x0 := g.x + g.w - step*float64(len(hs.vals)-1)
	pt := func(i int) [2]float64 {
		return [2]float64{x0 + step*float64(i), g.y + g.h - g.h*fraction(wd, hs.vals[i])}
	}
	line := gaugeColor(wd, hs.vals[len(hs.vals)-1])
	src := r.gradSrc(wd, rectOf(g.x, g.y, g.w, g.h), 0, c)
	area := line
	area.A = uint8(float64(area.A) * 0.3)
	if len(hs.vals) == 1 {
		p.begin()
		pt0 := pt(0)
		p.circle(pt0[0], pt0[1], th*1.7)
		p.fill(line)
		return
	}
	poly := [][2]float64{{x0, g.y + g.h}}
	for i := range hs.vals {
		poly = append(poly, pt(i))
	}
	poly = append(poly, [2]float64{x0 + step*float64(len(hs.vals)-1), g.y + g.h})
	p.begin()
	p.polygon(poly)
	if src != nil {
		faded := r.ar.rgba(src.Bounds())
		draw.DrawMask(faded, faded.Bounds(), src, src.Bounds().Min, image.NewUniform(color.Alpha{77}), image.Point{}, draw.Src)
		p.fillSrc(faded)
	} else {
		p.fill(area)
	}
	p.begin()
	for i := 1; i < len(hs.vals); i++ {
		a, b := pt(i-1), pt(i)
		p.line(a[0], a[1], b[0], b[1], th)
	}
	last := pt(len(hs.vals) - 1)
	p.circle(last[0], last[1], th*1.7) // the live value
	if src != nil {
		p.fillSrc(src)
	} else {
		p.fill(line)
	}
}

func (r *Renderer) drawBrackets(p *painter, wd *Widget, g geom, c Context) {
	l := wd.Radius * g.s
	if l <= 0 {
		l = math.Min(g.w, g.h) * 0.18
	}
	t := wd.Thickness * g.s
	x0, y0, x1, y1 := g.x, g.y, g.x+g.w, g.y+g.h
	p.begin()
	for _, cr := range [][4]float64{{x0, y0, 1, 1}, {x1, y0, -1, 1}, {x0, y1, 1, -1}, {x1, y1, -1, -1}} {
		x, y, sx, sy := cr[0], cr[1], cr[2], cr[3]
		p.polygon([][2]float64{{x, y}, {x + sx*l, y}, {x + sx*l, y + sy*t}, {x + sx*t, y + sy*t}, {x + sx*t, y + sy*l}, {x, y + sy*l}})
	}
	if src := r.gradSrc(wd, rectOf(g.x, g.y, g.w, g.h), 0, c); src != nil {
		p.fillSrc(src)
	} else {
		p.fill(withOpacity(ParseColor(wd.Color, color.NRGBA{255, 255, 255, 255}), wd.Opacity))
	}
}

func (r *Renderer) drawImage(dst *image.RGBA, t *Theme, wd *Widget, g geom) {
	path, ok := t.SafeMediaPath(wd.Media)
	if !ok || g.w < 1 || g.h < 1 {
		return
	}
	img, err := r.images.get(path, int(g.w+0.5), int(g.h+0.5), "contain")
	if err != nil {
		r.setErr("image widget: " + err.Error())
		return
	}
	at := image.Pt(int(g.x+0.5), int(g.y+0.5))
	rect := img.Bounds().Add(at)
	if wd.Opacity > 0 && wd.Opacity < 1 {
		mask := image.NewUniform(color.Alpha{uint8(wd.Opacity * 255)})
		draw.DrawMask(dst, rect, img, image.Point{}, mask, image.Point{}, draw.Over)
		return
	}
	draw.Draw(dst, rect, img, image.Point{}, draw.Over)
}

// measure returns a widget's bounds in the units of g (pixels when rendering,
// design units when g is the identity).
func (r *Renderer) measure(wd *Widget, g geom, c Context) (x, y, w, h float64) {
	switch wd.Kind {
	case "text", "sensor", "clock":
		face := r.faces.face(wd.Font, wd.Size*g.s)
		adv := float64(font.MeasureString(face, r.widgetText(wd, c))) / 64
		m := face.Metrics()
		hgt := float64(m.Ascent+m.Descent) / 64
		x = g.x
		switch wd.Align {
		case "center":
			x -= adv / 2
		case "right":
			x -= adv
		}
		extra := wd.Chroma * g.s
		return x - extra, g.y - hgt/2, math.Max(adv, 8) + 2*extra, hgt
	case "ring", "sun":
		d := g.w
		if d <= 0 {
			d = 200 * g.s
		}
		return g.x - d/2, g.y - d/2, d, d
	}
	return g.x, g.y, math.Max(g.w, 4), math.Max(g.h, 4)
}

// Box is a widget's on-screen bounds in theme design coordinates.
type Box struct {
	ID string  `json:"id"`
	X  float64 `json:"x"`
	Y  float64 `json:"y"`
	W  float64 `json:"w"`
	H  float64 `json:"h"`
}

// Boxes measures every widget, for hit-testing in the editor.
func (r *Renderer) Boxes(t *Theme, c Context) []Box {
	// measure draws on this renderer's font faces, which the render loop
	// may be using right now.
	r.mu.Lock()
	defer r.mu.Unlock()
	if c.Now.IsZero() {
		c.Now = time.Now()
	}
	r.faces.maxPx = 0 // design units here, not this renderer's last canvas
	var out []Box
	for i := range t.Widgets {
		wd := &t.Widgets[i]
		g := geom{x: wd.X, y: wd.Y, w: wd.W, h: wd.H, s: 1}
		if wd.Kind == "scanlines" && (wd.W == 0 || wd.H == 0) {
			out = append(out, Box{ID: wd.ID, X: 0, Y: 0, W: float64(t.Width), H: float64(t.Height)})
			continue
		}
		x, y, w, h := r.measure(wd, g, c)
		out = append(out, Box{ID: wd.ID, X: x, Y: y, W: w, H: h})
	}
	return out
}

// layout maps theme design coordinates onto a screen. A theme drawn for a
// different shape is fitted, not stretched: on a much wider (or taller)
// screen the widgets keep their proportions and sit centred while
// full-screen layers (rain, starfield, grid, scanlines) still fill it. On a
// round screen anything poking outside the circle is pulled in.
type layout struct {
	sx, sy, s float64 // stretch factors and the uniform scale
	ox, oy    float64 // offset of the fitted design area
	fit       bool
	w, h      float64
	round     bool
	k         float64 // round-screen shrink factor (0 = none)
	tw, th    float64
}

func newLayout(t *Theme, w, h int, c Context) layout {
	tw, th := float64(max(t.Width, 1)), float64(max(t.Height, 1)) // a theme that skipped Normalize
	l := layout{sx: float64(w) / tw, sy: float64(h) / th, w: float64(w), h: float64(h), tw: tw, th: th}
	l.s = math.Min(l.sx, l.sy)
	if c.Raw {
		return l
	}
	l.round = c.Round
	ratio := (l.w / l.h) / (l.tw / l.th)
	if ratio > 1.3 || ratio < 1/1.3 {
		l.fit = true
		l.ox = (l.w - l.tw*l.s) / 2
		l.oy = (l.h - l.th*l.s) / 2
	}
	return l
}

// fullLayer reports whether a widget covers (nearly) the whole design area.
func (l layout) fullLayer(wd *Widget) bool {
	switch wd.Kind {
	case "rain", "warp", "scanlines":
		return true
	case "grid":
		return true
	case "rect", "image", "brackets":
		return wd.W >= l.tw*0.9
	}
	return false
}

func (l layout) place(r *Renderer, wd *Widget, c Context) geom {
	if l.fullLayer(wd) {
		return l.bound(geom{x: wd.X * l.sx, y: wd.Y * l.sy, w: wd.W * l.sx, h: wd.H * l.sy, s: l.s})
	}
	g := l.base(wd)
	if l.k > 0 && l.k < 1 {
		cx, cy := l.w/2, l.h/2
		g = geom{x: cx + (g.x-cx)*l.k, y: cy + (g.y-cy)*l.k, w: g.w * l.k, h: g.h * l.k, s: g.s * l.k}
	}
	return l.bound(g)
}

// bound keeps a scaled widget within sight of the canvas. Gradient sources
// and scaled images are allocated at the widget's size, so a theme designed
// at 64x64 with a 4096-wide widget would otherwise ask a 1920-wide screen
// for a 120000-pixel layer. The limit is on the longer side for both axes: on
// a 1920x480 strip a 16:9 picture showing its middle band is 1080 tall.
func (l layout) bound(g geom) geom {
	side := math.Max(l.w, l.h)
	far := 8 * side
	g.x, g.y = clampTo(g.x, -far, far), clampTo(g.y, -far, far)
	g.w, g.h = clampTo(g.w, -4*side, 4*side), clampTo(g.h, -4*side, 4*side)
	return g
}

// clampTo limits v to lo..hi; NaN becomes lo.
func clampTo(v, lo, hi float64) float64 {
	if !(v > lo) {
		return lo
	}
	return math.Min(v, hi)
}

func (l layout) base(wd *Widget) geom {
	if l.fit {
		return geom{x: wd.X*l.s + l.ox, y: wd.Y*l.s + l.oy, w: wd.W * l.s, h: wd.H * l.s, s: l.s}
	}
	g := geom{x: wd.X * l.sx, y: wd.Y * l.sy, w: wd.W * l.sx, h: wd.H * l.sy, s: l.s}
	if wd.Kind == "ring" || wd.Kind == "sun" { // circles stay round
		g.w, g.h = wd.W*l.s, wd.H*l.s
	}
	return g
}

// circleScale is the single factor (about the screen centre) that brings
// every widget inside a round screen, with a small margin for the bezel.
// One factor for the whole theme keeps panels and their contents aligned.
func (l layout) circleScale(r *Renderer, t *Theme, c Context) float64 {
	cx, cy := l.w/2, l.h/2
	rad := math.Min(l.w, l.h) / 2 * 0.95
	k := 1.0
	for i := range t.Widgets {
		wd := &t.Widgets[i]
		if wd.Hidden || l.fullLayer(wd) {
			continue
		}
		x, y, bw, bh := r.measure(wd, l.base(wd), c)
		var need float64
		switch wd.Kind {
		case "ring", "sun":
			need = math.Hypot(x+bw/2-cx, y+bh/2-cy) + bw/2
		default:
			for _, px := range []float64{x - cx, x + bw - cx} {
				for _, py := range []float64{y - cy, y + bh - cy} {
					need = math.Max(need, math.Hypot(px, py))
				}
			}
		}
		if need > rad {
			k = math.Min(k, rad/need)
		}
	}
	return math.Max(k, 0.55)
}
