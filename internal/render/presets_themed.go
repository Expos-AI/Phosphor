package render

// Bundled display fonts used by the styled presets.
const (
	fHud   = "Share Tech Mono"
	fNum   = "Orbitron"
	fNumXL = "Orbitron Black"
	fTech  = "Rajdhani Bold"
	fSynth = "Audiowide"
	fNeon  = "Monoton"
	fRetro = "VT323"
)

var (
	gHeat     = []string{"#5c0011", "#ff003c", "#ff7a00"}
	gHeatUp   = []string{"#5c0011", "#ff003c", "#ffb000"}
	gSpectrum = []string{"Spectrum"}
	gVapor    = []string{"Vaporwave"}
	gSun      = []string{"#ffe66d", "#ff9f1c", "#ff2975", "#c2187a"}
)

func cyberpunkPresets() []*Theme {
	const red, pink = "#ff003c", "#ff4d6d"

	core := &Theme{Name: "Cyber Red - Core", Background: Background{Kind: "gradient", Color: "#160008", Color2: "#000000", Angle: 180}}
	core.Widgets = []Widget{
		{Kind: "brackets", Name: "Frame", X: 14, Y: 14, W: 452, H: 452, Color: red, Thickness: 3, Radius: 38, Glow: 6},
		{Kind: "text", Name: "Header", X: 36, Y: 44, Text: "SYS//MONITOR", Align: "left", Font: fHud, Size: 19, Color: pink},
		{Kind: "clock", Name: "Time", X: 444, Y: 44, Format: "HH:mm:ss", Align: "right", Font: fHud, Size: 19, Color: pink},
		{Kind: "ring", Name: "Temp gauge", X: 240, Y: 226, W: 300, Thickness: 22, Sensor: "cpu.temp", Min: 25, Max: 95,
			Segments: 40, Gap: 2.2, Gradient: gHeat, Color2: "#ff003c22", StartAngle: -135, Sweep: 270, Glow: 5},
		{Kind: "ring", Name: "Load arc", X: 240, Y: 226, W: 236, Thickness: 3, Sensor: "cpu.usage", Color: red, Color2: "#ffffff10", StartAngle: -135, Sweep: 270},
		{Kind: "sensor", Name: "CPU temp", X: 240, Y: 216, Sensor: "cpu.temp", Suffix: "°", Font: fNumXL, Size: 92, Chroma: 3, Color2: red, Color3: "#00f0ff"},
		{Kind: "text", Name: "Label", X: 240, Y: 284, Text: "CPU // TEMP", Font: fHud, Size: 18, Color: pink},
		{Kind: "sensor", Name: "CPU load", X: 240, Y: 314, Sensor: "cpu.usage", Text: "LOAD ", ShowUnit: true, Font: fTech, Size: 24, Color: "#ffb3c1"},
		{Kind: "text", Name: "GPU label", X: 90, Y: 392, Text: "GPU", Font: fHud, Size: 16, Color: pink},
		{Kind: "sensor", Name: "GPU temp", X: 90, Y: 424, Sensor: "gpu.temp", Suffix: "°", Font: fNum, Size: 30, Color: "#ffe3e8"},
		{Kind: "text", Name: "Power label", X: 240, Y: 392, Text: "CPU PWR", Font: fHud, Size: 16, Color: pink},
		{Kind: "sensor", Name: "CPU power", X: 240, Y: 424, Sensor: "cpu.power", Suffix: "W", Font: fNum, Size: 30, Color: "#ffe3e8"},
		{Kind: "text", Name: "RAM label", X: 390, Y: 392, Text: "RAM", Font: fHud, Size: 16, Color: pink},
		{Kind: "sensor", Name: "RAM", X: 390, Y: 424, Sensor: "mem.usage", Suffix: "%", Font: fNum, Size: 30, Color: "#ffe3e8"},
		{Kind: "scanlines", Name: "Scanlines", Color: "#00000050", Thickness: 3},
	}

	line := &Theme{Name: "Cyber Red - Overdrive", Background: Background{Kind: "color", Color: "#070002"}}
	line.Widgets = []Widget{
		{Kind: "text", Name: "Title", X: 240, Y: 50, Text: "OVERDRIVE", Font: fNumXL, Size: 40, Color: "#ffffff", Chroma: 3, Color2: red, Color3: "#00f0ff"},
		{Kind: "rect", Name: "Rule", X: 40, Y: 84, W: 400, H: 2, Gradient: []string{"#ff003c00", red, "#ff003c00"}},
	}
	rows := []struct {
		label, key string
		max        float64
		suffix     string
	}{{"CPU TEMP", "cpu.temp", 95, "°"}, {"CPU LOAD", "cpu.usage", 100, "%"}, {"GPU TEMP", "gpu.temp", 90, "°"}, {"GPU LOAD", "gpu.usage", 100, "%"}}
	for i, r := range rows {
		y := 122 + float64(i)*72
		line.Widgets = append(line.Widgets,
			Widget{Kind: "text", Name: r.label, X: 40, Y: y, Text: r.label, Align: "left", Font: fHud, Size: 18, Color: "#ff6b81"},
			Widget{Kind: "sensor", Name: r.label + " value", X: 440, Y: y, Sensor: r.key, Suffix: r.suffix, Align: "right", Font: fNum, Size: 26},
			Widget{Kind: "bar", Name: r.label + " bar", X: 40, Y: y + 20, W: 400, H: 16, Sensor: r.key, Min: map[bool]float64{true: 25, false: 0}[r.suffix == "°"], Max: r.max,
				Segments: 20, Gap: 4, Gradient: gHeat, Color2: "#ff003c1f", Glow: 3},
		)
	}
	line.Widgets = append(line.Widgets,
		Widget{Kind: "clock", Name: "Time", X: 40, Y: 432, Format: "HH:mm", Align: "left", Font: fNum, Size: 34, Glow: 2},
		Widget{Kind: "clock", Name: "Date", X: 440, Y: 434, Format: "ddd dd MMM", Align: "right", Font: fHud, Size: 18, Color: "#ff6b81"},
		Widget{Kind: "scanlines", Name: "Scanlines", Color: "#00000050", Thickness: 3},
	)

	eq := &Theme{Name: "Cyber Red - Heat Sink", Background: Background{Kind: "gradient", Color: "#1c0005", Color2: "#000000", Angle: 180}}
	eq.Widgets = []Widget{
		{Kind: "clock", Name: "Time", X: 240, Y: 64, Format: "HH:mm", Font: fNumXL, Size: 62, Chroma: 2, Color2: red, Color3: "#00f0ff"},
		{Kind: "clock", Name: "Date", X: 240, Y: 112, Format: "dddd dd MMM", Font: fHud, Size: 18, Color: "#ff6b81"},
	}
	cols := []struct {
		label, key, suffix string
		min, max           float64
	}{{"CPU °", "cpu.temp", "°", 25, 95}, {"CPU %", "cpu.usage", "%", 0, 100}, {"GPU °", "gpu.temp", "°", 25, 90}, {"GPU %", "gpu.usage", "%", 0, 100}}
	for i, c := range cols {
		x := 50 + float64(i)*100
		eq.Widgets = append(eq.Widgets,
			Widget{Kind: "bar", Name: c.label + " bar", X: x, Y: 148, W: 80, H: 214, Sensor: c.key, Min: c.min, Max: c.max, Vertical: true,
				Segments: 14, Gap: 4, Gradient: gHeatUp, Color2: "#ff003c1a", Glow: 5},
			Widget{Kind: "text", Name: c.label, X: x + 40, Y: 390, Text: c.label, Font: fHud, Size: 16, Color: "#ff6b81"},
			Widget{Kind: "sensor", Name: c.label + " value", X: x + 40, Y: 424, Sensor: c.key, Font: fNum, Size: 24},
		)
	}
	eq.Widgets = append(eq.Widgets, Widget{Kind: "scanlines", Name: "Scanlines", Color: "#00000050", Thickness: 3})
	return []*Theme{core, line, eq}
}

func spectrumPresets() []*Theme {
	core := &Theme{Name: "Spectrum - Core", Background: Background{Kind: "color", Color: "#05060a"}}
	core.Widgets = []Widget{
		{Kind: "ring", Name: "CPU temp ring", X: 240, Y: 240, W: 420, Thickness: 18, Sensor: "cpu.temp", Min: 25, Max: 95, StartAngle: 0, Sweep: 360, Gradient: gSpectrum, Spin: 0.12, Color2: "#ffffff12", Glow: 8},
		{Kind: "ring", Name: "GPU temp ring", X: 240, Y: 240, W: 350, Thickness: 10, Sensor: "gpu.temp", Min: 25, Max: 90, StartAngle: 0, Sweep: 360, Gradient: gSpectrum, Spin: -0.18, Color2: "#ffffff0c", Glow: 6},
		{Kind: "ring", Name: "CPU load ring", X: 240, Y: 240, W: 296, Thickness: 6, Sensor: "cpu.usage", StartAngle: 0, Sweep: 360, Segments: 60, Gap: 2, Gradient: gSpectrum, Spin: 0.25, Color2: "#ffffff10"},
		{Kind: "text", Name: "CPU label", X: 240, Y: 156, Text: "CPU", Font: fHud, Size: 18, Color: "#9aa4b2"},
		{Kind: "sensor", Name: "CPU temp", X: 240, Y: 216, Sensor: "cpu.temp", Suffix: "°", Font: fNumXL, Size: 80, Gradient: gSpectrum, Spin: 0.12, Glow: 3},
		{Kind: "rect", Name: "Divider", X: 190, Y: 268, W: 100, H: 2, Gradient: gSpectrum, Spin: 0.2},
		{Kind: "text", Name: "GPU label", X: 240, Y: 296, Text: "GPU", Font: fHud, Size: 18, Color: "#9aa4b2"},
		{Kind: "sensor", Name: "GPU temp", X: 240, Y: 334, Sensor: "gpu.temp", Suffix: "°", Font: fNum, Size: 38},
	}

	prism := &Theme{Name: "Spectrum - Prism", Background: Background{Kind: "gradient", Color: "#07080d", Color2: "#11131c", Angle: 180}}
	prism.Widgets = []Widget{
		{Kind: "clock", Name: "Time", X: 240, Y: 68, Format: "HH:mm", Font: fNumXL, Size: 64, Gradient: gSpectrum, Spin: 0.1, Glow: 4},
		{Kind: "clock", Name: "Date", X: 240, Y: 116, Format: "dddd d MMMM", Font: fTech, Size: 22, Color: "#aab3c5"},
	}
	for i, r := range []struct {
		label, key, suffix string
		min, max           float64
	}{{"CPU TEMP", "cpu.temp", "°", 25, 95}, {"GPU TEMP", "gpu.temp", "°", 25, 90}, {"CPU LOAD", "cpu.usage", "%", 0, 100}, {"MEMORY", "mem.usage", "%", 0, 100}} {
		y := 166 + float64(i)*74
		prism.Widgets = append(prism.Widgets,
			Widget{Kind: "text", Name: r.label, X: 40, Y: y, Text: r.label, Align: "left", Font: fHud, Size: 18, Color: "#c8d0e0"},
			Widget{Kind: "sensor", Name: r.label + " value", X: 440, Y: y, Sensor: r.key, Suffix: r.suffix, Align: "right", Font: fNum, Size: 26},
			Widget{Kind: "bar", Name: r.label + " bar", X: 40, Y: y + 20, W: 400, H: 14, Sensor: r.key, Min: r.min, Max: r.max,
				Segments: 32, Gap: 3, Gradient: gSpectrum, Spin: 0.15, Color2: "#ffffff12", Glow: 4},
		)
	}

	flow := &Theme{Name: "Spectrum - Flow", Background: Background{Kind: "color", Color: "#04050a"}}
	flow.Widgets = []Widget{
		{Kind: "brackets", Name: "Frame", X: 18, Y: 18, W: 444, H: 444, Gradient: gSpectrum, Spin: 0.2, Thickness: 4, Radius: 52, Glow: 6},
		{Kind: "text", Name: "CPU label", X: 50, Y: 62, Text: "CPU", Align: "left", Font: fHud, Size: 20, Color: "#cfd8e3"},
		{Kind: "sensor", Name: "CPU temp", X: 430, Y: 62, Sensor: "cpu.temp", Suffix: "°", Align: "right", Font: fNum, Size: 34, Gradient: gSpectrum, Spin: 0.1},
		{Kind: "graph", Name: "CPU graph", X: 40, Y: 90, W: 400, H: 120, Sensor: "cpu.temp", Min: 20, Max: 100, Gradient: gSpectrum, Spin: 0.1, Color2: "#ffffff08", History: 90, Thickness: 14, Radius: 6, Glow: 4},
		{Kind: "text", Name: "GPU label", X: 50, Y: 262, Text: "GPU", Align: "left", Font: fHud, Size: 20, Color: "#cfd8e3"},
		{Kind: "sensor", Name: "GPU temp", X: 430, Y: 262, Sensor: "gpu.temp", Suffix: "°", Align: "right", Font: fNum, Size: 34, Gradient: gSpectrum, Spin: -0.1},
		{Kind: "graph", Name: "GPU graph", X: 40, Y: 290, W: 400, H: 120, Sensor: "gpu.temp", Min: 20, Max: 100, Gradient: gSpectrum, Spin: -0.1, Color2: "#ffffff08", History: 90, Thickness: 14, Radius: 6, Glow: 4},
		{Kind: "clock", Name: "Time", X: 240, Y: 440, Format: "HH:mm:ss", Font: fHud, Size: 20, Color: "#8b95a5"},
	}
	return []*Theme{core, prism, flow}
}

func vaporPresets() []*Theme {
	const pink, cyan, purple, cream = "#ff71ce", "#01cdfe", "#b967ff", "#fffb96"

	sunset := &Theme{Name: "Vaporwave - Outrun", Background: Background{Kind: "gradient", Color: "#0d0221", Color2: "#5a0f6b", Angle: 180}}
	sunset.Widgets = []Widget{
		{Kind: "clock", Name: "Time", X: 240, Y: 76, Format: "HH:mm", Font: fNeon, Size: 70, Color: pink, Glow: 8},
		{Kind: "sun", Name: "Sun", X: 240, Y: 250, W: 230, Gradient: gSun, Count: 8, Spin: 0.15, Glow: 10},
		{Kind: "rect", Name: "Floor", X: 0, Y: 300, W: 480, H: 180, Color: "#12002b"},
		{Kind: "grid", Name: "Grid", X: 0, Y: 300, W: 480, H: 180, Color: "#ff2bd6", Count: 10, Thickness: 2, Spin: 0.35, Glow: 4},
		{Kind: "rect", Name: "Horizon", X: 0, Y: 299, W: 480, H: 2, Color: pink, Glow: 6},
		{Kind: "rect", Name: "Stats backing", X: 30, Y: 392, W: 420, H: 58, Radius: 14, Color: "#12002bcc"},
		{Kind: "sensor", Name: "CPU temp", X: 130, Y: 421, Sensor: "cpu.temp", Text: "CPU ", Suffix: "°", Font: fSynth, Size: 30, Color: cyan, Glow: 6},
		{Kind: "sensor", Name: "GPU temp", X: 350, Y: 421, Sensor: "gpu.temp", Text: "GPU ", Suffix: "°", Font: fSynth, Size: 30, Color: pink, Glow: 6},
		{Kind: "scanlines", Name: "Scanlines", Color: "#00000038", Thickness: 3},
	}

	miami := &Theme{Name: "Vaporwave - Miami 86", Background: Background{Kind: "gradient", Color: "#2d1b69", Color2: "#ff71ce", Angle: 160}}
	miami.Widgets = []Widget{
		{Kind: "clock", Name: "Time", X: 240, Y: 128, Format: "HH:mm", Font: fNeon, Size: 84, Color: "#ffffff", Glow: 10},
		{Kind: "clock", Name: "Day", X: 240, Y: 214, Format: "dddd", Font: fRetro, Size: 40, Color: cream, Shadow: true},
		{Kind: "rect", Name: "CPU card", X: 40, Y: 266, W: 190, H: 170, Radius: 18, Color: "#1a0b3d66"},
		{Kind: "rect", Name: "GPU card", X: 250, Y: 266, W: 190, H: 170, Radius: 18, Color: "#1a0b3d66"},
		{Kind: "text", Name: "CPU label", X: 135, Y: 296, Text: "CPU", Font: fRetro, Size: 32, Color: cyan},
		{Kind: "sensor", Name: "CPU temp", X: 135, Y: 352, Sensor: "cpu.temp", Suffix: "°", Font: fRetro, Size: 74, Color: "#ffffff", Glow: 5},
		{Kind: "sensor", Name: "CPU load", X: 135, Y: 408, Sensor: "cpu.usage", Text: "LOAD ", Suffix: "%", Font: fRetro, Size: 28, Color: cream},
		{Kind: "text", Name: "GPU label", X: 345, Y: 296, Text: "GPU", Font: fRetro, Size: 32, Color: pink},
		{Kind: "sensor", Name: "GPU temp", X: 345, Y: 352, Sensor: "gpu.temp", Suffix: "°", Font: fRetro, Size: 74, Color: "#ffffff", Glow: 5},
		{Kind: "sensor", Name: "GPU load", X: 345, Y: 408, Sensor: "gpu.usage", Text: "LOAD ", Suffix: "%", Font: fRetro, Size: 28, Color: cream},
		{Kind: "scanlines", Name: "Scanlines", Color: "#2d1b6940", Thickness: 3},
	}

	rings := &Theme{Name: "Vaporwave - Rings", Background: Background{Kind: "gradient", Color: "#0b0614", Color2: "#1d0b33", Angle: 180}}
	rings.Widgets = []Widget{
		{Kind: "grid", Name: "Grid", X: 0, Y: 350, W: 480, H: 130, Color: cyan, Count: 9, Thickness: 2, Spin: 0.25, Opacity: 0.7, Glow: 3},
		{Kind: "ring", Name: "CPU ring", X: 128, Y: 180, W: 210, Thickness: 16, Sensor: "cpu.temp", Min: 25, Max: 95, Gradient: gVapor, Color2: "#ffffff14", StartAngle: -135, Sweep: 270, Glow: 6},
		{Kind: "ring", Name: "GPU ring", X: 352, Y: 180, W: 210, Thickness: 16, Sensor: "gpu.temp", Min: 25, Max: 90, Gradient: gVapor, Color2: "#ffffff14", StartAngle: -135, Sweep: 270, Glow: 6},
		{Kind: "text", Name: "CPU label", X: 128, Y: 138, Text: "CPU", Font: fSynth, Size: 18, Color: pink},
		{Kind: "sensor", Name: "CPU temp", X: 128, Y: 184, Sensor: "cpu.temp", Suffix: "°", Font: fSynth, Size: 44, Chroma: 2, Color2: pink, Color3: cyan},
		{Kind: "sensor", Name: "CPU load", X: 128, Y: 228, Sensor: "cpu.usage", Suffix: "%", Font: fRetro, Size: 28, Color: purple},
		{Kind: "text", Name: "GPU label", X: 352, Y: 138, Text: "GPU", Font: fSynth, Size: 18, Color: cyan},
		{Kind: "sensor", Name: "GPU temp", X: 352, Y: 184, Sensor: "gpu.temp", Suffix: "°", Font: fSynth, Size: 44, Chroma: 2, Color2: pink, Color3: cyan},
		{Kind: "sensor", Name: "GPU load", X: 352, Y: 228, Sensor: "gpu.usage", Suffix: "%", Font: fRetro, Size: 28, Color: purple},
		{Kind: "clock", Name: "Time", X: 240, Y: 318, Format: "HH:mm", Font: fNeon, Size: 50, Color: cream, Glow: 6},
		{Kind: "clock", Name: "Date", X: 240, Y: 452, Format: "ddd d MMM yyyy", Font: fRetro, Size: 26, Color: "#ffffff", Shadow: true},
	}
	return []*Theme{sunset, miami, rings}
}
