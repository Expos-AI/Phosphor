package render

import (
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"
	"time"
)

// Calendar and weather widgets. Both are drawn from shapes and text only,
// so they stay sharp at any screen size and cost no media files.

// label draws one line of text centred on (x, y) in screen pixels, using
// the widget's font. size is in design units (scaled by g.s).
func (r *Renderer) label(dst *image.RGBA, wd *Widget, g geom, x, y, size float64, col, align, text string, c Context) {
	tw := Widget{Kind: "text", Font: wd.Font, Size: size, Color: col, Align: align, Opacity: wd.Opacity, Shadow: wd.Shadow}
	r.drawText(dst, &tw, geom{x: x, y: y, s: g.s}, text, c)
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// readableOn picks dark or light text for a filled accent colour.
func readableOn(c color.NRGBA) string {
	lum := 0.2126*float64(c.R) + 0.7152*float64(c.G) + 0.0722*float64(c.B)
	if lum > 150 {
		return "#0b0f17"
	}
	return "#ffffff"
}

// weekStart is Sunday where clocks are 12-hour (US style), Monday elsewhere.
func weekStart(c Context) time.Weekday {
	if strings.HasPrefix(c.Clock, "12") {
		return time.Sunday
	}
	return time.Monday
}

var dayLetters = [7]string{"S", "M", "T", "W", "T", "F", "S"}
var dayShort = [7]string{"SUN", "MON", "TUE", "WED", "THU", "FRI", "SAT"}

// drawCalendar draws a month grid (format "month", the default) or a
// one-week strip (format "week"). Color: day numbers; Color2: weekday
// letters and the header; Color3 or Gradient: today's highlight.
func (r *Renderer) drawCalendar(dst *image.RGBA, p *painter, wd *Widget, g geom, c Context) {
	if g.w <= 0 || g.h <= 0 {
		return
	}
	now := c.Now
	first := weekStart(c)
	txt := orDefault(wd.Color, "#e8eef7")
	dim := orDefault(wd.Color2, "#ffffff70")
	accent := ParseColor(orDefault(wd.Color3, "#4fc3f7"), color.NRGBA{79, 195, 247, 255})
	size := wd.Size
	if size <= 0 {
		size = 18
	}
	highlight := func(cx, cy, rad float64, pill bool, w float64) {
		p.begin()
		if pill {
			p.roundRect(cx-w/2, cy-rad, w, 2*rad, rad)
		} else {
			p.circle(cx, cy, rad)
		}
		box := rectOf(cx-math.Max(rad, w/2), cy-rad, math.Max(2*rad, w), 2*rad)
		if src := r.gradSrc(wd, box, 0, c); src != nil {
			p.fillSrc(src)
		} else {
			p.fill(withOpacity(accent, wd.Opacity))
		}
	}
	onAccent := readableOn(accent)

	if wd.Format == "week" {
		// Weekday letters on top, dates below, today in a pill.
		start := now.AddDate(0, 0, -int((now.Weekday()-first+7)%7))
		cw := g.w / 7
		for i := 0; i < 7; i++ {
			d := start.AddDate(0, 0, i)
			cx := g.x + cw*(float64(i)+0.5)
			today := d.YearDay() == now.YearDay() && d.Year() == now.Year()
			ly, dy := g.y+g.h*0.27, g.y+g.h*0.68
			if today {
				highlight(cx, g.y+g.h/2, g.h*0.48, true, cw*0.86)
				r.label(dst, wd, g, cx, ly, size*0.62, onAccent, "center", dayShort[d.Weekday()], c)
				r.label(dst, wd, g, cx, dy, size, onAccent, "center", strconv.Itoa(d.Day()), c)
				continue
			}
			r.label(dst, wd, g, cx, ly, size*0.62, dim, "center", dayShort[d.Weekday()], c)
			r.label(dst, wd, g, cx, dy, size, txt, "center", strconv.Itoa(d.Day()), c)
		}
		return
	}

	// Month grid: header, weekday letters, then the weeks of this month.
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	lead := int((monthStart.Weekday() - first + 7) % 7)
	days := monthStart.AddDate(0, 1, -1).Day()
	weeks := (lead + days + 6) / 7
	headH := size * 1.9 * g.s
	letterH := size * 1.25 * g.s
	if wd.Text == "-" { // "-" hides the month header
		headH = 0
	}
	cw := g.w / 7
	ch := (g.h - headH - letterH) / float64(weeks)
	if headH > 0 {
		head := strings.ToUpper(now.Format("January")) + "  " + strconv.Itoa(now.Year())
		if wd.Text != "" {
			head = wd.Text + head
		}
		r.label(dst, wd, g, g.x+g.w/2, g.y+headH*0.42, size*0.9, dim, "center", head, c)
	}
	for i := 0; i < 7; i++ {
		wdIdx := (int(first) + i) % 7
		r.label(dst, wd, g, g.x+cw*(float64(i)+0.5), g.y+headH+letterH/2, size*0.7, dim, "center", dayLetters[wdIdx], c)
	}
	rad := math.Min(cw, ch) * 0.46
	for d := 1; d <= days; d++ {
		cell := lead + d - 1
		cx := g.x + cw*(float64(cell%7)+0.5)
		cy := g.y + headH + letterH + ch*(float64(cell/7)+0.5)
		col := txt
		if d == now.Day() {
			highlight(cx, cy, rad, false, 0)
			col = onAccent
		} else if d < now.Day() {
			col = dim // days gone by step back
		}
		r.label(dst, wd, g, cx, cy, size, col, "center", strconv.Itoa(d), c)
	}
}

// Weather codes (WMO, as Open-Meteo reports them) grouped into the icons
// Phosphor draws.
type sky int

const (
	skyClear sky = iota
	skyPartly
	skyCloudy
	skyFog
	skyDrizzle
	skyRain
	skySnow
	skyStorm
)

func skyFor(code int) sky {
	switch {
	case code == 0:
		return skyClear
	case code == 1 || code == 2:
		return skyPartly
	case code == 3:
		return skyCloudy
	case code == 45 || code == 48:
		return skyFog
	case code >= 51 && code <= 57:
		return skyDrizzle
	case (code >= 61 && code <= 67) || (code >= 80 && code <= 82):
		return skyRain
	case (code >= 71 && code <= 77) || code == 85 || code == 86:
		return skySnow
	case code >= 95:
		return skyStorm
	}
	return skyCloudy
}

// WeatherText describes a WMO weather code in a few words.
func WeatherText(code int) string {
	switch {
	case code == 0:
		return "Clear"
	case code == 1:
		return "Mostly clear"
	case code == 2:
		return "Partly cloudy"
	case code == 3:
		return "Overcast"
	case code == 45 || code == 48:
		return "Fog"
	case code >= 51 && code <= 57:
		return "Drizzle"
	case code == 61 || code == 80:
		return "Light rain"
	case code == 63 || code == 81:
		return "Rain"
	case code == 65 || code == 82:
		return "Heavy rain"
	case code == 66 || code == 67:
		return "Freezing rain"
	case code >= 71 && code <= 77, code == 85, code == 86:
		return "Snow"
	case code >= 95:
		return "Thunderstorm"
	}
	return "Cloudy"
}

// drawWeatherIcon draws a weather symbol filling a box of side d centred on
// (cx, cy).
func drawWeatherIcon(p *painter, cx, cy, d float64, s sky, day bool, opacity float64) {
	sun := withOpacity(color.NRGBA{255, 201, 77, 255}, opacity)
	moon := withOpacity(color.NRGBA{214, 224, 255, 255}, opacity)
	cloud := withOpacity(color.NRGBA{226, 233, 243, 255}, opacity)
	dark := withOpacity(color.NRGBA{150, 162, 182, 255}, opacity)
	rain := withOpacity(color.NRGBA{79, 195, 247, 255}, opacity)
	bolt := withOpacity(color.NRGBA{255, 213, 79, 255}, opacity)

	celestial := func(x, y, r float64) {
		if day {
			p.begin()
			p.circle(x, y, r*0.62)
			p.fill(sun)
			p.begin()
			for i := 0; i < 8; i++ {
				a := float64(i) * math.Pi / 4
				ca, sa := math.Cos(a), math.Sin(a)
				w := r * 0.09
				x0, y0 := x+ca*r*0.8, y+sa*r*0.8
				x1, y1 := x+ca*r*1.05, y+sa*r*1.05
				p.polygon([][2]float64{{x0 - sa*w, y0 + ca*w}, {x1 - sa*w, y1 + ca*w}, {x1 + sa*w, y1 - ca*w}, {x0 + sa*w, y0 - ca*w}})
			}
			p.fill(sun)
			return
		}
		p.begin()
		pts := crescent(p.scratch(), x, y, r*0.72, x+r*0.36, y-r*0.26, r*0.6)
		p.polygon(pts)
		p.keep(pts)
		p.fill(moon)
	}
	cloudShape := func(x, y, w float64, col color.NRGBA) {
		h := w * 0.36
		p.begin()
		p.roundRect(x-w/2, y-h/2, w, h, h/2)
		p.circle(x-w*0.18, y-h*0.45, w*0.24)
		p.circle(x+w*0.12, y-h*0.62, w*0.3)
		p.fill(col)
	}
	drops := func(x, y, w float64, col color.NRGBA, n int, long float64) {
		p.begin()
		for i := 0; i < n; i++ {
			dx := x - w/2 + w*(float64(i)+0.5)/float64(n)
			l := d * long
			t := d * 0.035
			p.polygon([][2]float64{{dx + t, y}, {dx - l*0.35 + t, y + l}, {dx - l*0.35 - t, y + l}, {dx - t, y}})
		}
		p.fill(col)
	}

	switch s {
	case skyClear:
		celestial(cx, cy, d*0.42)
	case skyPartly:
		celestial(cx+d*0.14, cy-d*0.14, d*0.3)
		cloudShape(cx-d*0.06, cy+d*0.14, d*0.7, cloud)
	case skyCloudy:
		cloudShape(cx+d*0.14, cy-d*0.08, d*0.5, dark)
		cloudShape(cx-d*0.06, cy+d*0.1, d*0.74, cloud)
	case skyFog:
		cloudShape(cx, cy-d*0.12, d*0.7, cloud)
		p.begin()
		for i := 0; i < 3; i++ {
			y := cy + d*0.16 + float64(i)*d*0.11
			w := d * (0.78 - 0.12*float64(i%2))
			p.roundRect(cx-w/2, y, w, d*0.05, d*0.025)
		}
		p.fill(dark)
	case skyDrizzle, skyRain:
		cloudShape(cx, cy-d*0.12, d*0.78, cloud)
		n, l := 3, 0.16
		if s == skyRain {
			n, l = 4, 0.24
		}
		drops(cx+d*0.04, cy+d*0.14, d*0.55, rain, n, l)
	case skySnow:
		cloudShape(cx, cy-d*0.12, d*0.78, cloud)
		p.begin()
		for i := 0; i < 3; i++ {
			x := cx - d*0.22 + float64(i)*d*0.22
			y := cy + d*0.26 + float64(i%2)*d*0.1
			p.circle(x, y, d*0.06)
		}
		p.fill(withOpacity(color.NRGBA{240, 248, 255, 255}, opacity))
	case skyStorm:
		cloudShape(cx, cy-d*0.14, d*0.78, dark)
		p.begin()
		x, y := cx+d*0.02, cy+d*0.04
		p.polygon([][2]float64{{x + d*0.06, y}, {x - d*0.12, y + d*0.24}, {x - d*0.01, y + d*0.24}, {x - d*0.08, y + d*0.44}, {x + d*0.15, y + d*0.16}, {x + d*0.03, y + d*0.16}, {x + d*0.12, y}})
		p.fill(bolt)
	}
}

// drawWeather draws the weather from the weather.* readings. Format
// "full" (default): icon, temperature, condition and today's high/low;
// "compact": icon and temperature side by side; "icon": just the symbol.
// Color: main text; Color2: secondary text.
func (r *Renderer) drawWeather(dst *image.RGBA, p *painter, wd *Widget, g geom, c Context) {
	if g.w <= 0 || g.h <= 0 {
		return
	}
	txt := orDefault(wd.Color, "#ffffff")
	dim := orDefault(wd.Color2, "#ffffffa0")
	size := wd.Size
	if size <= 0 {
		size = 48
	}
	temp := func(key string) (string, bool) {
		rd, ok := lookup(c, key)
		if !ok {
			return "--°", false
		}
		v := rd.Value
		if c.Fahrenheit {
			v = v*9/5 + 32
		}
		return strconv.Itoa(int(math.Round(v))) + "°", true
	}
	code, have := lookup(c, "weather.code")
	isDay := true
	if d, ok := lookup(c, "weather.isDay"); ok {
		isDay = d.Value >= 0.5
	} else {
		h := c.Now.Hour()
		isDay = h >= 7 && h < 19
	}
	s := skyFor(int(code.Value))
	if !have {
		s = skyPartly
	}
	opacity := wd.Opacity
	if !have {
		opacity = 0.35 // dimmed: weather is off or hasn't arrived yet
	}
	now, _ := temp("weather.temp")

	switch wd.Format {
	case "icon":
		d := math.Min(g.w, g.h)
		drawWeatherIcon(p, g.x+g.w/2, g.y+g.h/2, d, s, isDay, opacity)
	case "compact":
		d := math.Min(g.h, g.w*0.45)
		drawWeatherIcon(p, g.x+d/2, g.y+g.h/2, d, s, isDay, opacity)
		r.label(dst, wd, g, g.x+d*1.08, g.y+g.h/2, size, txt, "left", now, c)
	default:
		d := math.Min(g.w*0.42, g.h)
		drawWeatherIcon(p, g.x+d/2, g.y+g.h/2, d, s, isDay, opacity)
		tx := g.x + d*1.12
		r.label(dst, wd, g, tx, g.y+g.h*0.3, size, txt, "left", now, c)
		cond := "Weather is off"
		if have {
			cond = WeatherText(int(code.Value))
		}
		if wd.Text != "" && have {
			cond = wd.Text + cond
		}
		r.label(dst, wd, g, tx, g.y+g.h*0.64, size*0.36, dim, "left", cond, c)
		if hi, ok := temp("weather.high"); ok {
			lo, _ := temp("weather.low")
			r.label(dst, wd, g, tx, g.y+g.h*0.86, size*0.3, dim, "left", "H "+hi+"   L "+lo, c)
		} else if !have {
			r.label(dst, wd, g, tx, g.y+g.h*0.86, size*0.3, dim, "left", "Turn it on in Settings", c)
		}
	}
}

// crescent outlines circle (x, y, R) minus circle (x2, y2, r2): the outer
// circle's points outside the second circle, then the second circle's
// points inside the first, walked back the other way.
func crescent(pts [][2]float64, x, y, R, x2, y2, r2 float64) [][2]float64 {
	off := math.Atan2(y2-y, x2-x)
	const n = 120
	start := len(pts)
	for i := 0; i <= n; i++ { // outer, starting inside the bite so the run is contiguous
		a := off + 2*math.Pi*float64(i)/n
		px, py := x+R*math.Cos(a), y+R*math.Sin(a)
		if math.Hypot(px-x2, py-y2) >= r2 {
			pts = append(pts, [2]float64{px, py})
		}
	}
	if len(pts) == start {
		return pts
	}
	last := pts[len(pts)-1]
	var inner [][2]float64
	for i := 0; i <= n; i++ { // inner, starting outside the first circle
		a := off + 2*math.Pi*float64(i)/n
		px, py := x2+r2*math.Cos(a), y2+r2*math.Sin(a)
		if math.Hypot(px-x, py-y) <= R {
			inner = append(inner, [2]float64{px, py})
		}
	}
	if len(inner) > 0 {
		d0 := math.Hypot(inner[0][0]-last[0], inner[0][1]-last[1])
		d1 := math.Hypot(inner[len(inner)-1][0]-last[0], inner[len(inner)-1][1]-last[1])
		if d1 < d0 {
			for i, j := 0, len(inner)-1; i < j; i, j = i+1, j-1 {
				inner[i], inner[j] = inner[j], inner[i]
			}
		}
	}
	return append(pts, inner...)
}
