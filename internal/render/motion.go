package render

import (
	"image"
	"image/color"
	"image/draw"
	"math"
	"math/rand"
	"strconv"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"

	"github.com/Expos-AI/phosphor/internal/sensors"
)

// animState is per-theme motion memory: eased sensor values, rain columns,
// warp stars.
type animState struct {
	v     float64
	last  time.Time
	init  bool
	rain  *rainState
	stars *starState
}

func (r *Renderer) state(key string) *animState {
	st := r.anim[key]
	if st == nil {
		if len(r.anim) > 512 {
			r.anim = map[string]*animState{}
		}
		st = &animState{}
		r.anim[key] = st
	}
	return st
}

// smoothed wraps a sensor lookup so values glide to new readings instead of
// jumping once a second. Every widget bound to the same sensor shares it.
func (r *Renderer) smoothed(theme string, now time.Time, raw func(string) (sensors.Reading, bool)) func(string) (sensors.Reading, bool) {
	if raw == nil {
		return nil
	}
	return func(k string) (sensors.Reading, bool) {
		rd, ok := raw(k)
		if !ok {
			return rd, ok
		}
		st := r.state("v:" + theme + "/" + k)
		dt := now.Sub(st.last).Seconds()
		switch {
		case !st.init || dt > 3 || dt < 0:
			st.v, st.init = rd.Value, true
		case dt > 0:
			st.v += (rd.Value - st.v) * (1 - math.Exp(-dt*5))
		}
		st.last = now
		if math.Abs(rd.Value-st.v) > math.Max(0.05, 0.004*math.Abs(rd.Value)) {
			r.busy = true
		} else {
			st.v = rd.Value
		}
		rd.Value = st.v
		return rd, true
	}
}

func (r *Renderer) dt(st *animState, now time.Time) float64 {
	dt := now.Sub(st.last).Seconds()
	st.last = now
	if dt <= 0 || dt > 0.5 {
		return 1.0 / 20
	}
	return dt
}

// speedFactor lets a sensor drive an animation: idle = slow, loaded = fast.
func speedFactor(wd *Widget, c Context) float64 {
	if wd.Sensor == "" {
		return 1
	}
	rd, ok := lookup(c, wd.Sensor)
	if !ok {
		return 1
	}
	return 0.35 + 2.65*fraction(wd, rd.Value)
}

// ---------- digital rain ----------

const rainGlyphs = "0123456789ABCDEFXZ<>=+*#$%&@/\\|:;"

type rainCol struct {
	y, speed float64
	length   int
	chars    []byte
}

type rainState struct {
	cols, rows int
	cell       float64
	columns    []rainCol
	rng        *rand.Rand
	atlas      map[byte]*image.Alpha
	atlasKey   string
}

const maxRainCell = 256 // px; a real rain font is 16-30 design units

func (r *Renderer) drawRain(dst *image.RGBA, t *Theme, wd *Widget, g geom, c Context) {
	size := wd.Size * g.s
	if size < 6 {
		size = 16 * g.s
	}
	// One mask per glyph is kept at this size, and the column count is the
	// width divided by it.
	size = clampTo(size, 1, maxRainCell)
	rect := rectOf(g.x, g.y, g.w, g.h).Intersect(dst.Bounds())
	if rect.Empty() {
		return
	}
	st := r.state("rain:" + t.Name + "/" + wd.ID)
	dt := r.dt(st, c.Now)
	cols, rows := int(float64(rect.Dx())/size), int(float64(rect.Dy())/size)+1
	rs := st.rain
	if rs == nil || rs.cols != cols || rs.rows != rows {
		rs = &rainState{cols: cols, rows: rows, cell: size, rng: rand.New(rand.NewSource(int64(len(wd.ID)) * 7919))}
		for i := 0; i < cols; i++ {
			rs.columns = append(rs.columns, rs.newCol(rows, true))
		}
		st.rain = rs
	}
	key := wd.Font + "|" + strconv.Itoa(int(size*4))
	if rs.atlasKey != key {
		rs.atlas = map[byte]*image.Alpha{}
		face := r.faces.face(fontOr(wd.Font, "Share Tech Mono"), size)
		m := face.Metrics()
		cell := int(math.Ceil(size))
		for i := 0; i < len(rainGlyphs); i++ {
			ch := rainGlyphs[i]
			mask := image.NewAlpha(image.Rect(0, 0, cell, cell))
			adv := font.MeasureString(face, string(ch))
			d := font.Drawer{Dst: mask, Src: image.Opaque, Face: face,
				Dot: fixed.Point26_6{X: (fixed.I(cell) - adv) / 2, Y: (fixed.I(cell) + m.Ascent - m.Descent) / 2}}
			d.DrawString(string(ch))
			rs.atlas[ch] = mask
		}
		rs.atlasKey = key
	}
	speed := wd.Speed
	if speed <= 0 {
		speed = 1
	}
	speed *= speedFactor(wd, c)
	head := withOpacity(ParseColor(wd.Color, color.NRGBA{220, 255, 230, 255}), wd.Opacity)
	trail := withOpacity(ParseColor(wd.Color2, color.NRGBA{0, 255, 102, 255}), wd.Opacity)
	cell := int(math.Ceil(size))
	for i := range rs.columns {
		col := &rs.columns[i]
		col.y += col.speed * speed * dt
		if rs.rng.Float64() < 4*dt { // glyphs flicker as they fall
			col.chars[rs.rng.Intn(len(col.chars))] = rainGlyphs[rs.rng.Intn(len(rainGlyphs))]
		}
		if int(col.y)-col.length > rows {
			*col = rs.newCol(rows, false)
		}
		x := rect.Min.X + int(float64(i)*size)
		for k := 0; k < col.length; k++ {
			row := int(col.y) - k
			if row < 0 || row >= rows {
				continue
			}
			y := rect.Min.Y + int(float64(row)*size)
			cc := trail
			a := 1 - float64(k)/float64(col.length)
			if k == 0 {
				cc = head
				a = 1
			}
			cc.A = uint8(float64(cc.A) * (0.12 + 0.88*a))
			if cc.A < 8 {
				continue
			}
			mask := rs.atlas[col.chars[row%len(col.chars)]]
			gr := image.Rect(x, y, x+cell, y+cell).Intersect(rect)
			if gr.Empty() {
				continue
			}
			draw.DrawMask(dst, gr, image.NewUniform(cc), image.Point{}, mask, gr.Min.Sub(image.Pt(x, y)), draw.Over)
		}
	}
	r.busy = true
}

func (rs *rainState) newCol(rows int, scatter bool) rainCol {
	c := rainCol{speed: 6 + rs.rng.Float64()*14, length: 6 + rs.rng.Intn(18), chars: make([]byte, rows+1)}
	for i := range c.chars {
		c.chars[i] = rainGlyphs[rs.rng.Intn(len(rainGlyphs))]
	}
	if scatter {
		c.y = rs.rng.Float64() * float64(rows+c.length)
	} else {
		c.y = -rs.rng.Float64() * float64(rows) * 0.25
	}
	return c
}

func fontOr(f, def string) string {
	if f == "" {
		return def
	}
	return f
}

// ---------- warp starfield ----------

type star struct{ x, y, z float64 }

type starState struct {
	stars []star
	rng   *rand.Rand
}

func (r *Renderer) drawWarp(p *painter, t *Theme, wd *Widget, g geom, c Context) {
	n := wd.Count
	if n <= 0 {
		n = 220
	}
	n = min(n, maxCount)
	st := r.state("warp:" + t.Name + "/" + wd.ID)
	dt := r.dt(st, c.Now)
	ss := st.stars
	if ss == nil || len(ss.stars) != n {
		ss = &starState{rng: rand.New(rand.NewSource(int64(n) * 104729))}
		for i := 0; i < n; i++ {
			ss.stars = append(ss.stars, star{ss.rng.Float64()*2 - 1, ss.rng.Float64()*2 - 1, ss.rng.Float64()})
		}
		st.stars = ss
	}
	speed := wd.Speed
	if speed <= 0 {
		speed = 0.5
	}
	speed *= speedFactor(wd, c)
	cx, cy := g.x+g.w/2, g.y+g.h/2
	scale := math.Max(g.w, g.h) * 0.5
	stops := parseStops(wd.Gradient)
	base := withOpacity(ParseColor(wd.Color, color.NRGBA{200, 230, 255, 255}), wd.Opacity)
	// draw in a few brightness buckets: one fill per bucket keeps it cheap
	const buckets = 5
	type seg struct{ x0, y0, x1, y1, w float64 }
	var bins [buckets][]seg
	var binCol [buckets]color.NRGBA
	for b := 0; b < buckets; b++ {
		k := float64(b+1) / buckets
		col := base
		if len(stops) >= 2 {
			col = withOpacity(gradAt(stops, k), wd.Opacity)
		}
		col.A = uint8(float64(col.A) * (0.25 + 0.75*k))
		binCol[b] = col
	}
	streak := 0.015 + speed*0.07
	for i := range ss.stars {
		s := &ss.stars[i]
		s.z -= speed * dt
		if s.z <= 0.03 {
			*s = star{ss.rng.Float64()*2 - 1, ss.rng.Float64()*2 - 1, 1}
		}
		x1, y1 := cx+s.x/s.z*scale*0.35, cy+s.y/s.z*scale*0.35
		z0 := math.Min(1, s.z+streak)
		x0, y0 := cx+s.x/z0*scale*0.35, cy+s.y/z0*scale*0.35
		if x1 < g.x-20 || x1 > g.x+g.w+20 || y1 < g.y-20 || y1 > g.y+g.h+20 {
			*s = star{ss.rng.Float64()*2 - 1, ss.rng.Float64()*2 - 1, 1}
			continue
		}
		bright := 1 - s.z
		b := int(bright * buckets)
		if b >= buckets {
			b = buckets - 1
		}
		w := math.Max(0.7, (1.4-s.z)*1.3) * g.s
		if math.Hypot(x1-x0, y1-y0) < 0.6 {
			x0 -= 0.4
		}
		bins[b] = append(bins[b], seg{x0, y0, x1, y1, w})
	}
	for b := 0; b < buckets; b++ {
		if len(bins[b]) == 0 {
			continue
		}
		p.begin()
		for _, sg := range bins[b] {
			p.line(sg.x0, sg.y0, sg.x1, sg.y1, sg.w)
		}
		p.fill(binCol[b])
	}
	r.busy = true
}
