package render

// Showcase themes built on the motion widgets (digital rain, warp
// starfield, rotating rings) and alert pulses.
func showcasePresets() []*Theme {
	rainPanel := func(name, rainHead, rainTrail, accent, dim, num string, chroma float64) *Theme {
		t := &Theme{Name: name, Background: Background{Kind: "color", Color: "#000000"}}
		t.Widgets = []Widget{
			{Kind: "rain", Name: "Digital rain", Size: 16, Color: rainHead, Color2: rainTrail, Speed: 1, Sensor: "cpu.usage", Min: 0, Max: 100},
			{Kind: "rect", Name: "Panel", X: 56, Y: 126, W: 368, H: 228, Radius: 4, Color: "#000000dc"},
			{Kind: "brackets", Name: "Panel frame", X: 56, Y: 126, W: 368, H: 228, Color: accent, Thickness: 2, Radius: 28, Glow: 4},
			{Kind: "text", Name: "Header", X: 240, Y: 156, Text: "// SYSTEM.CORE //", Font: fHud, Size: 18, Color: accent},
			{Kind: "sensor", Name: "CPU temp", X: 148, Y: 228, Sensor: "cpu.temp", Suffix: "°", Font: num, Size: 64, Color: rainHead, Glow: 4,
				Chroma: chroma, Color2: rainTrail, Color3: "#00f0ff"},
			{Kind: "text", Name: "CPU label", X: 148, Y: 280, Text: "CPU", Font: fHud, Size: 18, Color: dim},
			{Kind: "sensor", Name: "GPU temp", X: 332, Y: 228, Sensor: "gpu.temp", Suffix: "°", Font: num, Size: 64, Color: rainHead, Glow: 4,
				Chroma: chroma, Color2: rainTrail, Color3: "#00f0ff"},
			{Kind: "text", Name: "GPU label", X: 332, Y: 280, Text: "GPU", Font: fHud, Size: 18, Color: dim},
			{Kind: "clock", Name: "Time", X: 240, Y: 322, Format: "HH:mm:ss", Font: fHud, Size: 18, Color: accent},
		}
		return t
	}
	matrix := rainPanel("Matrix - Digital Rain", "#d6ffe0", "#00ff66", "#00ff66", "#00b84a", fHud, 0)
	cyber := rainPanel("Cyber Red - Rain", "#ffd6dc", "#ff003c", "#ff3355", "#c4002e", fNumXL, 2)
	for i := range cyber.Widgets {
		if cyber.Widgets[i].Kind == "sensor" {
			cyber.Widgets[i].Size = 52
			cyber.Widgets[i].Glow = 0
		}
	}

	hyper := &Theme{Name: "Hyperdrive", Background: Background{Kind: "color", Color: "#000000"}}
	hyper.Widgets = []Widget{
		{Kind: "warp", Name: "Warp stars (speed = GPU load)", Count: 260, Speed: 0.45, Sensor: "gpu.usage", Min: 0, Max: 100,
			Gradient: []string{"#3d4bff", "#00d0ff", "#ffffff"}},
		{Kind: "rect", Name: "Core disc", X: 110, Y: 110, W: 260, H: 260, Radius: 130, Color: "#000000c8"},
		{Kind: "ring", Name: "CPU temp ring", X: 240, Y: 240, W: 300, Thickness: 12, Sensor: "cpu.temp", Min: 25, Max: 95,
			StartAngle: 0, Sweep: 360, Gradient: gSpectrum, Spin: 0.15, Color2: "#ffffff14", Glow: 7},
		{Kind: "ring", Name: "Orbit", X: 240, Y: 240, W: 340, Thickness: 2, Segments: 4, Gap: 50, StartAngle: 0, Sweep: 360,
			Color: "#7fdcff88", Rotate: 30},
		{Kind: "text", Name: "CPU label", X: 240, Y: 180, Text: "CPU", Font: fHud, Size: 18, Color: "#8fd3ff"},
		{Kind: "sensor", Name: "CPU temp", X: 240, Y: 236, Sensor: "cpu.temp", Suffix: "°", Font: fNumXL, Size: 76, Glow: 3,
			Warn: 85, Color3: "#ff3355"},
		{Kind: "sensor", Name: "GPU", X: 240, Y: 298, Sensor: "gpu.temp", Text: "GPU ", Suffix: "°", Font: fHud, Size: 22, Color: "#b8c7ff"},
		{Kind: "clock", Name: "Time", X: 240, Y: 444, Format: "HH:mm", Font: fNum, Size: 26, Color: "#cfe8ff", Glow: 3},
		{Kind: "sensor", Name: "GPU load", X: 240, Y: 36, Sensor: "gpu.usage", Text: "WARP ", Suffix: "%", Font: fHud, Size: 16, Color: "#6f86b8"},
	}

	reactor := &Theme{Name: "Reactor Core", Background: Background{Kind: "gradient", Color: "#03101c", Color2: "#000000", Angle: 180}}
	reactor.Widgets = []Widget{
		{Kind: "ring", Name: "Outer ticks", X: 240, Y: 240, W: 452, Thickness: 6, Segments: 90, Gap: 2, StartAngle: 0, Sweep: 360,
			Color: "#00e5ff44", Rotate: 6},
		{Kind: "ring", Name: "Shield", X: 240, Y: 240, W: 414, Thickness: 10, Segments: 12, Gap: 9, StartAngle: 0, Sweep: 360,
			Color: "#00e5ff", Rotate: -18, Glow: 5},
		{Kind: "ring", Name: "Core temp", X: 240, Y: 240, W: 360, Thickness: 20, Sensor: "cpu.temp", Min: 25, Max: 95,
			StartAngle: -135, Sweep: 270, Segments: 32, Gap: 2.2,
			Gradient: []string{"#00e5ff", "#00ffa3", "#ffd000", "#ff3d00"}, Color2: "#00e5ff1c", Warn: 88, Color3: "#ff1744", Glow: 6},
		{Kind: "ring", Name: "Inner arcs", X: 240, Y: 240, W: 292, Thickness: 3, Segments: 3, Gap: 50, StartAngle: 0, Sweep: 360,
			Color: "#ffffff55", Rotate: 45},
		{Kind: "ring", Name: "Load", X: 240, Y: 240, W: 270, Thickness: 4, Sensor: "cpu.usage", StartAngle: -135, Sweep: 270,
			Color: "#00ffa3", Color2: "#ffffff10"},
		{Kind: "text", Name: "Label", X: 240, Y: 176, Text: "CORE TEMP", Font: fHud, Size: 18, Color: "#5fd8ff"},
		{Kind: "sensor", Name: "CPU temp", X: 240, Y: 236, Sensor: "cpu.temp", Suffix: "°", Font: fNumXL, Size: 84, Color: "#e0f7ff",
			Glow: 4, Warn: 88, Color3: "#ff1744"},
		{Kind: "sensor", Name: "CPU load", X: 240, Y: 296, Sensor: "cpu.usage", Text: "LOAD ", Suffix: "%", Font: fTech, Size: 24, Color: "#7fffd4"},
		{Kind: "sensor", Name: "GPU", X: 120, Y: 452, Sensor: "gpu.temp", Text: "GPU ", Suffix: "°", Align: "left", Font: fHud, Size: 18, Color: "#5fd8ff"},
		{Kind: "clock", Name: "Time", X: 360, Y: 452, Format: "HH:mm", Align: "right", Font: fHud, Size: 18, Color: "#5fd8ff"},
	}
	return []*Theme{matrix, cyber, hyper, reactor}
}
