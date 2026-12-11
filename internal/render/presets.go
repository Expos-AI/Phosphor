package render

// Presets are the built-in themes. They only use bundled fonts so they look
// the same on every PC.
func Presets() []*Theme {
	const disp = "Rajdhani Bold"
	const ui = "Rajdhani"

	dual := &Theme{Name: "Dual Rings", Background: Background{Kind: "gradient", Color: "#0a1220", Color2: "#141a2e", Angle: 160}}
	dual.Widgets = []Widget{
		{Kind: "ring", Name: "CPU ring", X: 125, Y: 190, W: 210, Thickness: 16, Sensor: "cpu.temp", Min: 25, Max: 95, Warn: 80, Color: "#4fc3f7", Color2: "#ffffff22", Color3: "#ff5252"},
		{Kind: "ring", Name: "GPU ring", X: 355, Y: 190, W: 210, Thickness: 16, Sensor: "gpu.temp", Min: 25, Max: 90, Warn: 78, Color: "#b388ff", Color2: "#ffffff22", Color3: "#ff5252"},
		{Kind: "text", Name: "CPU label", X: 125, Y: 140, Text: "CPU", Size: 24, Font: ui, Color: "#8fb8d8"},
		{Kind: "sensor", Name: "CPU temp", X: 125, Y: 192, Sensor: "cpu.temp", ShowUnit: true, Size: 54, Font: disp},
		{Kind: "sensor", Name: "CPU load", X: 125, Y: 245, Sensor: "cpu.usage", ShowUnit: true, Size: 22, Font: ui, Color: "#8fb8d8"},
		{Kind: "text", Name: "GPU label", X: 355, Y: 140, Text: "GPU", Size: 24, Font: ui, Color: "#c6b3e6"},
		{Kind: "sensor", Name: "GPU temp", X: 355, Y: 192, Sensor: "gpu.temp", ShowUnit: true, Size: 54, Font: disp},
		{Kind: "sensor", Name: "GPU load", X: 355, Y: 245, Sensor: "gpu.usage", ShowUnit: true, Size: 22, Font: ui, Color: "#c6b3e6"},
		{Kind: "rect", Name: "Divider", X: 40, Y: 330, W: 400, H: 2, Color: "#ffffff22"},
		{Kind: "clock", Name: "Time", X: 240, Y: 385, Format: "HH:mm", Size: 64, Font: disp},
		{Kind: "clock", Name: "Date", X: 240, Y: 437, Format: "dddd, d MMMM", Size: 22, Font: ui, Color: "#9aa7bd"},
	}

	big := &Theme{Name: "Big Temp", Background: Background{Kind: "color", Color: "#05070b"}}
	big.Widgets = []Widget{
		{Kind: "ring", Name: "Temp ring", X: 240, Y: 250, W: 400, Thickness: 26, Sensor: "cpu.temp", Min: 25, Max: 95, Warn: 80, Color: "#00e5ff", Color2: "#ffffff18", Color3: "#ff3d00", StartAngle: -135, Sweep: 270},
		{Kind: "clock", Name: "Time", X: 240, Y: 38, Format: "HH:mm", Size: 34, Font: disp, Color: "#cfd8dc"},
		{Kind: "sensor", Name: "Temp", X: 240, Y: 240, Sensor: "cpu.temp", Size: 150, Font: disp, Suffix: "°"},
		{Kind: "text", Name: "Label", X: 240, Y: 335, Text: "CPU", Size: 30, Font: ui, Color: "#80deea"},
		{Kind: "sensor", Name: "Load", X: 175, Y: 440, Sensor: "cpu.usage", ShowUnit: true, Size: 24, Font: ui, Color: "#b0bec5"},
		{Kind: "sensor", Name: "Clock", X: 305, Y: 440, Sensor: "cpu.clock", ShowUnit: true, Size: 24, Font: ui, Color: "#b0bec5"},
	}

	grid := &Theme{Name: "Stats Grid", Background: Background{Kind: "color", Color: "#101317"}}
	row := func(y float64, label, key, col string, max float64) []Widget {
		return []Widget{
			{Kind: "text", Name: label + " label", X: 32, Y: y, Text: label, Align: "left", Size: 22, Font: ui, Color: "#9aa4b2"},
			{Kind: "sensor", Name: label + " value", X: 448, Y: y, Sensor: key, ShowUnit: true, Align: "right", Size: 26, Font: disp, Color: col},
			{Kind: "bar", Name: label + " bar", X: 32, Y: y + 20, W: 416, H: 6, Radius: 3, Sensor: key, Max: max, Color: col, Color2: "#ffffff14"},
		}
	}
	grid.Widgets = append(grid.Widgets,
		Widget{Kind: "text", Name: "CPU header", X: 32, Y: 30, Text: "CPU", Align: "left", Size: 28, Font: disp, Color: "#4fc3f7"},
		Widget{Kind: "clock", Name: "Time", X: 448, Y: 30, Format: "HH:mm", Align: "right", Size: 28, Font: disp, Color: "#e0e0e0"},
	)
	grid.Widgets = append(grid.Widgets, row(78, "Temperature", "cpu.temp", "#4fc3f7", 100)...)
	grid.Widgets = append(grid.Widgets, row(128, "Usage", "cpu.usage", "#4fc3f7", 100)...)
	grid.Widgets = append(grid.Widgets, Widget{Kind: "text", Name: "GPU header", X: 32, Y: 190, Text: "GPU", Align: "left", Size: 28, Font: disp, Color: "#69f0ae"})
	grid.Widgets = append(grid.Widgets, row(238, "Temperature", "gpu.temp", "#69f0ae", 100)...)
	grid.Widgets = append(grid.Widgets, row(288, "Usage", "gpu.usage", "#69f0ae", 100)...)
	grid.Widgets = append(grid.Widgets, Widget{Kind: "text", Name: "System header", X: 32, Y: 350, Text: "SYSTEM", Align: "left", Size: 28, Font: disp, Color: "#ffb74d"})
	grid.Widgets = append(grid.Widgets, row(398, "Memory", "mem.usage", "#ffb74d", 100)...)
	grid.Widgets = append(grid.Widgets,
		Widget{Kind: "sensor", Name: "Download", X: 32, Y: 448, Sensor: "net.down", Decimals: 0, ShowUnit: true, Text: "DOWN ", Align: "left", Size: 20, Font: ui, Color: "#9aa4b2"},
		Widget{Kind: "sensor", Name: "Upload", X: 448, Y: 448, Sensor: "net.up", Decimals: 0, ShowUnit: true, Text: "UP ", Align: "right", Size: 20, Font: ui, Color: "#9aa4b2"},
	)

	graph := &Theme{Name: "History", Background: Background{Kind: "gradient", Color: "#0d1117", Color2: "#161b22", Angle: 180}}
	graph.Widgets = []Widget{
		{Kind: "text", Name: "CPU label", X: 30, Y: 40, Text: "CPU", Align: "left", Size: 26, Font: disp, Color: "#58a6ff"},
		{Kind: "sensor", Name: "CPU temp", X: 450, Y: 40, Sensor: "cpu.temp", ShowUnit: true, Align: "right", Size: 34, Font: disp},
		{Kind: "graph", Name: "CPU graph", X: 30, Y: 70, W: 420, H: 140, Sensor: "cpu.temp", Min: 20, Max: 100, Radius: 10, Color: "#58a6ff", Color2: "#ffffff0d", History: 90, Thickness: 12},
		{Kind: "text", Name: "GPU label", X: 30, Y: 270, Text: "GPU", Align: "left", Size: 26, Font: disp, Color: "#f778ba"},
		{Kind: "sensor", Name: "GPU temp", X: 450, Y: 270, Sensor: "gpu.temp", ShowUnit: true, Align: "right", Size: 34, Font: disp},
		{Kind: "graph", Name: "GPU graph", X: 30, Y: 300, W: 420, H: 140, Sensor: "gpu.temp", Min: 20, Max: 100, Radius: 10, Color: "#f778ba", Color2: "#ffffff0d", History: 90, Thickness: 12},
		{Kind: "clock", Name: "Time", X: 240, Y: 462, Format: "HH:mm:ss", Size: 20, Font: ui, Color: "#8b949e"},
	}

	clock := &Theme{Name: "Clock", Background: Background{Kind: "gradient", Color: "#1a1036", Color2: "#0b3a53", Angle: 135}}
	clock.Widgets = []Widget{
		{Kind: "clock", Name: "Time", X: 240, Y: 200, Format: "HH:mm", Size: 140, Font: disp, Shadow: true},
		{Kind: "clock", Name: "Date", X: 240, Y: 300, Format: "dddd d MMMM", Size: 30, Font: ui, Color: "#d1c4e9"},
		{Kind: "sensor", Name: "CPU", X: 150, Y: 410, Sensor: "cpu.temp", ShowUnit: true, Text: "CPU ", Size: 28, Font: ui, Color: "#80deea"},
		{Kind: "sensor", Name: "GPU", X: 330, Y: 410, Sensor: "gpu.temp", ShowUnit: true, Text: "GPU ", Size: 28, Font: ui, Color: "#f48fb1"},
	}

	out := []*Theme{dual, big, grid, graph, clock}
	out = append(out, cyberpunkPresets()...)
	out = append(out, spectrumPresets()...)
	out = append(out, vaporPresets()...)
	out = append(out, showcasePresets()...)
	out = append(out, dailyPresets()...)
	for _, t := range out {
		t.Width, t.Height = 480, 480
		t.Normalize()
	}
	out = append(out, widePresets()...)
	return append(out, wideDaily())
}
