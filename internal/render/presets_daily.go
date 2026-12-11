package render

// "Daily" themes: the cooler screen as a glanceable desk display, with the
// time, the date, a calendar and the weather next to the temperatures.
// The weather widgets show a dimmed placeholder until weather is turned on
// in Settings.
func dailyPresets() []*Theme {
	const ui, num = "Rajdhani", fTech

	chip := func(x, y float64, label, key, col string) []Widget {
		return []Widget{
			{Kind: "rect", Name: label + " chip", X: x, Y: y, W: 128, H: 76, Radius: 18, Color: "#ffffff10"},
			{Kind: "text", Name: label + " label", X: x + 64, Y: y + 22, Text: label, Font: ui, Size: 17, Color: col},
			{Kind: "sensor", Name: label + " value", X: x + 64, Y: y + 50, Sensor: key, Suffix: "°", Font: num, Size: 34, Color: "#ffffff",
				Warn: 85, Color3: "#ff5252"},
		}
	}

	glass := &Theme{Name: "Daily - Glass", Background: Background{Kind: "gradient", Color: "#0d1b3e", Color2: "#2b0f3a", Angle: 145}}
	glass.Widgets = []Widget{
		{Kind: "clock", Name: "Time", X: 240, Y: 92, Format: "HH:mm", Font: num, Size: 108, Color: "#ffffff", Shadow: true},
		{Kind: "clock", Name: "Date", X: 240, Y: 162, Format: "dddd, d MMMM", Font: ui, Size: 25, Color: "#c3cbe8"},
		{Kind: "rect", Name: "Weather panel", X: 28, Y: 196, W: 424, H: 150, Radius: 24, Color: "#ffffff12"},
		{Kind: "weather", Name: "Weather", X: 52, Y: 211, W: 380, H: 120, Size: 56, Font: num, Color: "#ffffff", Color2: "#c3cbe8"},
	}
	glass.Widgets = append(glass.Widgets, chip(28, 368, "CPU", "cpu.temp", "#7fd8ff")...)
	glass.Widgets = append(glass.Widgets, chip(176, 368, "GPU", "gpu.temp", "#d1a6ff")...)
	glass.Widgets = append(glass.Widgets,
		Widget{Kind: "rect", Name: "Load chip", X: 324, Y: 368, W: 128, H: 76, Radius: 18, Color: "#ffffff10"},
		Widget{Kind: "text", Name: "Load label", X: 388, Y: 390, Text: "LOAD", Font: ui, Size: 17, Color: "#8ff0c8"},
		Widget{Kind: "sensor", Name: "Load value", X: 388, Y: 418, Sensor: "cpu.usage", Suffix: "%", Font: num, Size: 34, Color: "#ffffff"},
	)

	cal := &Theme{Name: "Daily - Calendar", Background: Background{Kind: "gradient", Color: "#0b0d13", Color2: "#1a1422", Angle: 160}}
	cal.Widgets = []Widget{
		{Kind: "clock", Name: "Time", X: 36, Y: 58, Format: "HH:mm", Align: "left", Font: num, Size: 64, Color: "#ffffff"},
		{Kind: "clock", Name: "Day", X: 444, Y: 44, Format: "dddd", Align: "right", Font: ui, Size: 24, Color: "#ff8a7a"},
		{Kind: "clock", Name: "Date", X: 444, Y: 74, Format: "d MMMM", Align: "right", Font: ui, Size: 22, Color: "#9a9fb5"},
		{Kind: "rect", Name: "Calendar panel", X: 24, Y: 108, W: 432, H: 266, Radius: 22, Color: "#ffffff0c"},
		{Kind: "calendar", Name: "Calendar", X: 40, Y: 116, W: 400, H: 250, Size: 21, Font: num, Color: "#eef0f7", Color2: "#ffffff66",
			Gradient: []string{"#ff6b6b", "#ff8e53"}},
		{Kind: "weather", Name: "Weather", X: 30, Y: 392, W: 200, H: 64, Size: 38, Font: num, Format: "compact", Color: "#ffffff"},
		{Kind: "sensor", Name: "CPU", X: 450, Y: 408, Sensor: "cpu.temp", Text: "CPU ", Suffix: "°", Align: "right", Font: num, Size: 26, Color: "#ffffff", Warn: 85, Color3: "#ff5252"},
		{Kind: "sensor", Name: "GPU", X: 450, Y: 442, Sensor: "gpu.temp", Text: "GPU ", Suffix: "°", Align: "right", Font: num, Size: 26, Color: "#9a9fb5", Warn: 85, Color3: "#ff5252"},
	}

	aurora := []string{"#00ffa3", "#00d0ff", "#7b61ff", "#ff4fd8"}
	aur := &Theme{Name: "Daily - Aurora", Background: Background{Kind: "color", Color: "#03050c"}}
	aur.Widgets = []Widget{
		{Kind: "rect", Name: "Aurora wash", X: 0, Y: 0, W: 480, H: 480, Gradient: aurora, Spin: 0.03, Opacity: 0.1},
		{Kind: "rect", Name: "Core", X: 50, Y: 50, W: 380, H: 380, Radius: 190, Color: "#03050ce0"},
		{Kind: "ring", Name: "CPU temp ring", X: 240, Y: 240, W: 420, Thickness: 14, Sensor: "cpu.temp", Min: 25, Max: 95, StartAngle: -135, Sweep: 270,
			Gradient: aurora, Spin: 0.08, Color2: "#ffffff10", Glow: 8, Warn: 88, Color3: "#ff1744"},
		{Kind: "ring", Name: "Orbit", X: 240, Y: 240, W: 372, Thickness: 2, Segments: 3, Gap: 70, StartAngle: 0, Sweep: 360, Color: "#9fe8ff55", Rotate: 12},
		{Kind: "clock", Name: "Time", X: 240, Y: 178, Format: "HH:mm", Font: num, Size: 92, Gradient: aurora, Spin: 0.05, Glow: 4},
		{Kind: "clock", Name: "Date", X: 240, Y: 236, Format: "ddd d MMM", Font: ui, Size: 24, Color: "#b8c4e6"},
		{Kind: "weather", Name: "Weather", X: 172, Y: 262, W: 190, H: 64, Size: 40, Font: num, Format: "compact", Color: "#ffffff"},
		{Kind: "sensor", Name: "CPU", X: 182, Y: 362, Sensor: "cpu.temp", Text: "CPU ", Suffix: "°", Font: num, Size: 24, Color: "#7fffd4", Warn: 88, Color3: "#ff1744"},
		{Kind: "sensor", Name: "GPU", X: 298, Y: 362, Sensor: "gpu.temp", Text: "GPU ", Suffix: "°", Font: num, Size: 24, Color: "#d6a8ff", Warn: 85, Color3: "#ff1744"},
		{Kind: "sensor", Name: "Load", X: 240, Y: 452, Sensor: "cpu.usage", Text: "LOAD ", Suffix: "%", Font: fHud, Size: 16, Color: "#6f7fa8"},
	}

	return []*Theme{glass, cal, aur}
}

// wideDaily is the desk-display layout for long bar screens (1600x480).
func wideDaily() *Theme {
	const ui, num = "Rajdhani", fTech
	t := &Theme{Name: "Wide - Daily", Width: 1600, Height: 480, Background: Background{Kind: "gradient", Color: "#0a1024", Color2: "#22102e", Angle: 90}}
	t.Widgets = []Widget{
		{Kind: "clock", Name: "Time", X: 240, Y: 200, Format: "HH:mm", Font: num, Size: 150, Color: "#ffffff", Shadow: true},
		{Kind: "clock", Name: "Date", X: 240, Y: 300, Format: "dddd, d MMMM", Font: ui, Size: 32, Color: "#b9c2e3"},
		{Kind: "rect", Name: "Divider 1", X: 480, Y: 70, W: 2, H: 340, Color: "#ffffff18"},
		{Kind: "weather", Name: "Weather", X: 540, Y: 70, W: 520, H: 180, Size: 84, Font: num, Color: "#ffffff", Color2: "#b9c2e3"},
		{Kind: "rect", Name: "Week panel", X: 530, Y: 290, W: 600, H: 120, Radius: 24, Color: "#ffffff0e"},
		{Kind: "calendar", Name: "Week", X: 540, Y: 300, W: 580, H: 100, Format: "week", Size: 34, Font: num, Color: "#ffffff", Color2: "#ffffff70",
			Gradient: []string{"#4f7cff", "#b14fff"}},
		{Kind: "rect", Name: "Divider 2", X: 1180, Y: 70, W: 2, H: 340, Color: "#ffffff18"},
		{Kind: "ring", Name: "CPU ring", X: 1290, Y: 240, W: 190, Thickness: 12, Sensor: "cpu.temp", Min: 25, Max: 95,
			Gradient: []string{"#00e5ff", "#00ffa3"}, Color2: "#ffffff14", Glow: 5, Warn: 88, Color3: "#ff1744"},
		{Kind: "sensor", Name: "CPU temp", X: 1290, Y: 236, Sensor: "cpu.temp", Suffix: "°", Font: num, Size: 46, Color: "#ffffff"},
		{Kind: "text", Name: "CPU label", X: 1290, Y: 362, Text: "CPU", Font: ui, Size: 24, Color: "#7fd8ff"},
		{Kind: "ring", Name: "GPU ring", X: 1490, Y: 240, W: 190, Thickness: 12, Sensor: "gpu.temp", Min: 25, Max: 90,
			Gradient: []string{"#b388ff", "#ff4fd8"}, Color2: "#ffffff14", Glow: 5, Warn: 83, Color3: "#ff1744"},
		{Kind: "sensor", Name: "GPU temp", X: 1490, Y: 236, Sensor: "gpu.temp", Suffix: "°", Font: num, Size: 46, Color: "#ffffff"},
		{Kind: "text", Name: "GPU label", X: 1490, Y: 362, Text: "GPU", Font: ui, Size: 24, Color: "#d1a6ff"},
	}
	t.Normalize()
	return t
}
