package render

// Layouts for long bar screens (Trofeo Vision 1280x480 / 1920x462 and the
// other wide Thermalright panels). Designed at 1600x480.
func widePresets() []*Theme {
	dash := &Theme{Name: "Wide - Dashboard", Background: Background{Kind: "gradient", Color: "#070b16", Color2: "#120a1e", Angle: 90}}
	dash.Widgets = []Widget{
		{Kind: "ring", Name: "CPU ring", X: 200, Y: 240, W: 330, Thickness: 18, Sensor: "cpu.temp", Min: 25, Max: 95, StartAngle: -135, Sweep: 270,
			Gradient: []string{"#00e5ff", "#00ffa3", "#ffd000", "#ff3d00"}, Color2: "#ffffff12", Warn: 88, Color3: "#ff1744", Glow: 6},
		{Kind: "text", Name: "CPU label", X: 200, Y: 180, Text: "CPU", Font: fHud, Size: 22, Color: "#7fd8ff"},
		{Kind: "sensor", Name: "CPU temp", X: 200, Y: 238, Sensor: "cpu.temp", Suffix: "°", Font: fNumXL, Size: 76, Glow: 3, Warn: 88, Color3: "#ff1744"},
		{Kind: "sensor", Name: "CPU load", X: 200, Y: 300, Sensor: "cpu.usage", Text: "LOAD ", Suffix: "%", Font: fTech, Size: 24, Color: "#7fffd4"},
		{Kind: "ring", Name: "GPU ring", X: 560, Y: 240, W: 330, Thickness: 18, Sensor: "gpu.temp", Min: 25, Max: 90, StartAngle: -135, Sweep: 270,
			Gradient: []string{"#b388ff", "#ff4fd8", "#ff3d6e"}, Color2: "#ffffff12", Warn: 83, Color3: "#ff1744", Glow: 6},
		{Kind: "text", Name: "GPU label", X: 560, Y: 180, Text: "GPU", Font: fHud, Size: 22, Color: "#d1b3ff"},
		{Kind: "sensor", Name: "GPU temp", X: 560, Y: 238, Sensor: "gpu.temp", Suffix: "°", Font: fNumXL, Size: 76, Glow: 3, Warn: 83, Color3: "#ff1744"},
		{Kind: "sensor", Name: "GPU load", X: 560, Y: 300, Sensor: "gpu.usage", Text: "LOAD ", Suffix: "%", Font: fTech, Size: 24, Color: "#e3b8ff"},
		{Kind: "clock", Name: "Time", X: 930, Y: 220, Format: "HH:mm", Font: fNumXL, Size: 110, Glow: 4, Color: "#f4f1ff"},
		{Kind: "clock", Name: "Date", X: 930, Y: 310, Format: "dddd d MMMM", Font: fTech, Size: 30, Color: "#9aa3c7"},
		{Kind: "rect", Name: "Divider", X: 1150, Y: 70, W: 2, H: 340, Color: "#ffffff1c"},
	}
	row := func(y float64, label, key, suffix string, max float64, col string) []Widget {
		return []Widget{
			{Kind: "text", Name: label, X: 1200, Y: y, Text: label, Align: "left", Font: fHud, Size: 20, Color: "#9aa3c7"},
			{Kind: "sensor", Name: label + " value", X: 1540, Y: y, Sensor: key, Suffix: suffix, Align: "right", Font: fTech, Size: 28, Color: col},
			{Kind: "bar", Name: label + " bar", X: 1200, Y: y + 24, W: 340, H: 8, Radius: 4, Sensor: key, Max: max, Color: col, Color2: "#ffffff12", Glow: 3},
		}
	}
	dash.Widgets = append(dash.Widgets, row(110, "CPU LOAD", "cpu.usage", "%", 100, "#00e5ff")...)
	dash.Widgets = append(dash.Widgets, row(190, "GPU LOAD", "gpu.usage", "%", 100, "#ff4fd8")...)
	dash.Widgets = append(dash.Widgets, row(270, "MEMORY", "mem.usage", "%", 100, "#ffd000")...)
	dash.Widgets = append(dash.Widgets, row(350, "CPU POWER", "cpu.power", "W", 250, "#00ffa3")...)

	red, dim := "#ff2a4d", "#a0102a"
	cyber := &Theme{Name: "Wide - Cyber Bar", Background: Background{Kind: "color", Color: "#000000"}}
	cyber.Widgets = []Widget{
		{Kind: "rain", Name: "Digital rain", Size: 16, Color: "#ffd6dc", Color2: "#ff003c", Speed: 1, Sensor: "cpu.usage", Min: 0, Max: 100},
		{Kind: "rect", Name: "Panel", X: 60, Y: 90, W: 1480, H: 300, Radius: 6, Color: "#000000d8"},
		{Kind: "brackets", Name: "Frame", X: 60, Y: 90, W: 1480, H: 300, Color: red, Thickness: 3, Radius: 34, Glow: 5},
		{Kind: "text", Name: "Header", X: 800, Y: 128, Text: "// SYSTEM.CORE // ONLINE", Font: fHud, Size: 20, Color: red},
	}
	cols := []struct {
		x            float64
		label, key   string
		suffix, font string
	}{
		{230, "CPU", "cpu.temp", "°", fNumXL},
		{530, "GPU", "gpu.temp", "°", fNumXL},
		{830, "CPU LOAD", "cpu.usage", "%", fNumXL},
		{1130, "GPU LOAD", "gpu.usage", "%", fNumXL},
	}
	for _, c := range cols {
		cyber.Widgets = append(cyber.Widgets,
			Widget{Kind: "sensor", Name: c.label + " value", X: c.x, Y: 240, Sensor: c.key, Suffix: c.suffix, Font: c.font, Size: 72,
				Color: "#ffe3e8", Chroma: 2, Color2: "#ff003c", Color3: "#00f0ff", Glow: 3},
			Widget{Kind: "text", Name: c.label + " label", X: c.x, Y: 310, Text: c.label, Font: fHud, Size: 20, Color: dim})
	}
	cyber.Widgets = append(cyber.Widgets,
		Widget{Kind: "clock", Name: "Time", X: 1400, Y: 230, Format: "HH:mm", Font: fNum, Size: 52, Color: red, Glow: 4},
		Widget{Kind: "clock", Name: "Seconds", X: 1400, Y: 300, Format: "ss", Font: fHud, Size: 22, Color: dim},
		Widget{Kind: "scanlines", Name: "Scanlines", Color: "#00000050", Thickness: 3},
	)

	pink, cyan := "#ff2bd6", "#22e4ff"
	outrun := &Theme{Name: "Wide - Outrun", Background: Background{Kind: "gradient", Color: "#14002e", Color2: "#3a0057", Angle: 180}}
	outrun.Widgets = []Widget{
		{Kind: "sun", Name: "Sun", X: 800, Y: 272, W: 270, Gradient: []string{"#ffe259", "#ff8a00", "#ff2bd6"}, Count: 9, Spin: 0.15, Glow: 12},
		{Kind: "rect", Name: "Floor", X: 0, Y: 300, W: 1600, H: 180, Color: "#12002b"},
		{Kind: "grid", Name: "Grid", X: 0, Y: 300, W: 1600, H: 180, Color: pink, Count: 14, Thickness: 2, Spin: 0.35, Glow: 4},
		{Kind: "rect", Name: "Horizon", X: 0, Y: 299, W: 1600, H: 2, Color: pink, Glow: 6},
		{Kind: "clock", Name: "Time", X: 800, Y: 58, Format: "HH:mm", Font: fNeon, Size: 58, Color: "#ff9cf0", Glow: 8},
		{Kind: "text", Name: "CPU label", X: 260, Y: 150, Text: "CPU", Font: fSynth, Size: 30, Color: cyan, Glow: 4},
		{Kind: "sensor", Name: "CPU temp", X: 260, Y: 225, Sensor: "cpu.temp", Suffix: "°", Font: fSynth, Size: 90, Color: "#e8fbff", Glow: 8, Warn: 88, Color3: "#ff3355"},
		{Kind: "sensor", Name: "CPU load", X: 260, Y: 395, Sensor: "cpu.usage", Text: "LOAD ", Suffix: "%", Font: fSynth, Size: 28, Color: cyan, Glow: 4},
		{Kind: "text", Name: "GPU label", X: 1340, Y: 150, Text: "GPU", Font: fSynth, Size: 30, Color: pink, Glow: 4},
		{Kind: "sensor", Name: "GPU temp", X: 1340, Y: 225, Sensor: "gpu.temp", Suffix: "°", Font: fSynth, Size: 90, Color: "#ffe8fb", Glow: 8, Warn: 83, Color3: "#ff3355"},
		{Kind: "sensor", Name: "GPU load", X: 1340, Y: 395, Sensor: "gpu.usage", Text: "LOAD ", Suffix: "%", Font: fSynth, Size: 28, Color: pink, Glow: 4},
	}
	out := []*Theme{dash, cyber, outrun}
	for _, t := range out {
		t.Width, t.Height = 1600, 480
		t.Normalize()
	}
	return out
}
