package sensors

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// lhmSensor is one row emitted by the LibreHardwareMonitor sidecar.
type lhmSensor struct {
	ID     string  `json:"id"`
	Name   string  `json:"n"`
	HW     string  `json:"h"`
	HWType string  `json:"ht"`
	Type   string  `json:"t"`
	Value  float64 `json:"v"`
}

var nonFinite = regexp.MustCompile(`:\s*(NaN|-?Infinity)\b`)

// parseRows decodes one line of sidecar output. PowerShell's ConvertTo-Json
// writes NaN and Infinity as bare words, which isn't JSON; rows with such a
// value (or none) are dropped instead of failing the whole line.
func parseRows(line string) ([]lhmSensor, error) {
	line = strings.TrimPrefix(line, "\xef\xbb\xbf")
	if strings.Contains(line, "NaN") || strings.Contains(line, "Infinity") {
		line = nonFinite.ReplaceAllString(line, ":null")
	}
	var raw []struct {
		lhmSensor
		V *float64 `json:"v"`
	}
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		return nil, err
	}
	rows := make([]lhmSensor, 0, len(raw))
	for _, r := range raw {
		if r.V == nil {
			continue
		}
		r.lhmSensor.Value = *r.V
		rows = append(rows, r.lhmSensor)
	}
	return rows, nil
}

var unitFor = map[string]string{
	"Temperature": "°C", "Load": "%", "Clock": "MHz", "Power": "W", "Fan": "RPM",
	"Voltage": "V", "Control": "%", "Level": "%", "Data": "GB", "SmallData": "MB",
	"Throughput": "KB/s", "Current": "A", "Frequency": "Hz", "Flow": "L/h",
}

func groupFor(hwType string) string {
	switch {
	case hwType == "Cpu":
		return "CPU"
	case strings.HasPrefix(hwType, "Gpu"):
		return "GPU"
	case hwType == "Memory":
		return "Memory"
	case hwType == "Storage":
		return "Storage"
	case hwType == "Network":
		return "Network"
	case hwType == "Motherboard" || hwType == "SuperIO" || hwType == "EmbeddedController":
		return "Motherboard"
	case hwType == "Cooler":
		return "Fans"
	}
	return "Other"
}

var integratedGPU = regexp.MustCompile(`(?i)radeon\(tm\) graphics|radeon graphics|intel.*(uhd|iris|hd graphics)|vega \d+ graphics`)

// mapLHM turns raw LHM rows into readings: every raw sensor under its own
// "lhm:" key, plus friendly keys (cpu.temp, gpu.temp, ...) picked from them.
func mapLHM(rows []lhmSensor) []Reading {
	out := make([]Reading, 0, len(rows)+24)
	for _, s := range rows {
		unit := unitFor[s.Type]
		v := s.Value
		if s.Type == "Throughput" {
			v /= 1024
		}
		label := fmt.Sprintf("%s · %s (%s)", s.HW, s.Name, strings.ToLower(s.Type))
		g := groupFor(s.HWType)
		if s.Type == "Fan" || (s.Type == "Control" && g == "Motherboard") {
			g = "Fans"
		}
		out = append(out, Reading{Key: "lhm:" + s.ID, Label: label, Group: g, Unit: unit, Value: v})
	}

	pick := func(hwTypePrefix, typ string, names ...string) (lhmSensor, bool) {
		for _, n := range names {
			for _, s := range rows {
				if strings.HasPrefix(s.HWType, hwTypePrefix) && s.Type == typ && strings.EqualFold(s.Name, n) {
					return s, true
				}
			}
		}
		return lhmSensor{}, false
	}
	add := func(key, label, group string, s lhmSensor, ok bool) {
		if ok {
			out = append(out, Reading{Key: key, Label: label, Group: group, Unit: unitFor[s.Type], Value: s.Value})
		}
	}

	s, ok := pick("Cpu", "Temperature", "Core (Tctl/Tdie)", "CPU Package", "Core (Tdie)", "Core (Tctl)", "Core Average", "CPU")
	if !ok {
		s, ok = firstOf(rows, "Cpu", "Temperature")
	}
	add("cpu.temp", "CPU temperature", "CPU", s, ok)
	s, ok = pick("Cpu", "Power", "Package", "CPU Package")
	add("cpu.power", "CPU power", "CPU", s, ok)
	s, ok = pick("Cpu", "Load", "CPU Total")
	add("cpu.usage", "CPU usage", "CPU", s, ok)
	if clk, ok := avgCoreClock(rows); ok {
		out = append(out, Reading{Key: "cpu.clock", Label: "CPU clock (avg core)", Group: "CPU", Unit: "MHz", Value: clk})
	}

	// GPU: prefer a discrete card over the CPU's integrated graphics.
	gpuHW := bestGPU(rows)
	if gpuHW != "" {
		g := func(typ string, names ...string) (lhmSensor, bool) {
			for _, n := range names {
				for _, s := range rows {
					if s.HW == gpuHW && s.Type == typ && strings.EqualFold(s.Name, n) {
						return s, true
					}
				}
			}
			for _, s := range rows {
				if s.HW == gpuHW && s.Type == typ && len(names) == 0 {
					return s, true
				}
			}
			return lhmSensor{}, false
		}
		s, ok = g("Temperature", "GPU Core", "GPU Hot Spot")
		add("gpu.temp", "GPU temperature", "GPU", s, ok)
		s, ok = g("Temperature", "GPU Hot Spot", "GPU Memory Junction")
		add("gpu.hotspot", "GPU hot spot", "GPU", s, ok)
		s, ok = g("Load", "GPU Core", "D3D 3D")
		add("gpu.usage", "GPU usage", "GPU", s, ok)
		s, ok = g("Clock", "GPU Core")
		add("gpu.clock", "GPU clock", "GPU", s, ok)
		s, ok = g("Power", "GPU Package", "GPU Power", "GPU Core", "GPU Board Power")
		add("gpu.power", "GPU power", "GPU", s, ok)
		s, ok = g("Fan")
		add("gpu.fan", "GPU fan", "Fans", s, ok)
		s, ok = g("SmallData", "GPU Memory Used", "D3D Dedicated Memory Used")
		add("gpu.memUsed", "GPU memory used (VRAM)", "GPU", s, ok)
		used, okU := s, ok
		s, ok = g("SmallData", "GPU Memory Total", "D3D Dedicated Memory Total")
		add("gpu.memTotal", "GPU memory total", "GPU", s, ok)
		if m, okM := g("Load", "GPU Memory", "GPU Memory Used"); okM {
			add("gpu.memUsage", "GPU memory usage", "GPU", m, true)
		} else if okU && ok && s.Value > 0 {
			out = append(out, Reading{Key: "gpu.memUsage", Label: "GPU memory usage", Group: "GPU", Unit: "%", Value: used.Value / s.Value * 100})
		}
		s, ok = g("Clock", "GPU Memory")
		add("gpu.memClock", "GPU memory clock", "GPU", s, ok)
		s, ok = g("Control", "GPU Fan", "GPU Fan 1")
		add("gpu.fanPct", "GPU fan duty", "Fans", s, ok)
		s, ok = g("Voltage", "GPU Core")
		add("gpu.voltage", "GPU core voltage", "GPU", s, ok)
	}

	// More CPU detail
	s, ok = pick("Cpu", "Voltage", "Core (SVI2 TFN)", "Core (SVI3 TFN)", "CPU Core", "Core #1 VID", "Core VID")
	if !ok {
		s, ok = pick("SuperIO", "Voltage", "Vcore", "CPU Core", "CPU VCore")
	}
	add("cpu.voltage", "CPU core voltage", "CPU", s, ok)
	if clk, ok := maxCoreClock(rows); ok {
		out = append(out, Reading{Key: "cpu.clockMax", Label: "CPU clock (fastest core)", Group: "CPU", Unit: "MHz", Value: clk})
	}
	for i, n := range []string{"CCD1 (Tdie)", "CCD2 (Tdie)"} {
		if s, ok := pick("Cpu", "Temperature", n, strings.Replace(n, " (Tdie)", "", 1)); ok {
			add(fmt.Sprintf("cpu.ccd%d", i+1), fmt.Sprintf("CPU CCD%d temperature", i+1), "CPU", s, true)
		}
	}
	s, ok = pick("Cpu", "Temperature", "Core (Tctl/Tdie)", "CPU Package", "Core Max")
	add("cpu.tempPackage", "CPU package temperature", "CPU", s, ok)

	// Motherboard / liquid
	s, ok = pick("SuperIO", "Temperature", "Motherboard", "System", "MB", "SYSTIN", "Mainboard")
	if !ok {
		s, ok = pick("Motherboard", "Temperature", "Motherboard", "System")
	}
	add("mb.temp", "Motherboard temperature", "Motherboard", s, ok)
	for _, sn := range rows {
		ln := strings.ToLower(sn.Name)
		if sn.Type == "Temperature" && (strings.Contains(ln, "liquid") || strings.Contains(ln, "coolant") || strings.Contains(ln, "water")) {
			add("cool.liquid", "Coolant temperature", "Fans", sn, true)
			break
		}
	}

	s, ok = firstOf(rows, "Storage", "Temperature")
	add("disk.temp", "Disk temperature", "Storage", s, ok)
	s, ok = pick("Storage", "Load", "Used Space")
	add("disk.used", "Disk space used", "Storage", s, ok)
	s, ok = pick("Storage", "Load", "Total Activity")
	add("disk.activity", "Disk activity", "Storage", s, ok)

	// Network: totals since boot, from the busiest adapter.
	var down, up lhmSensor
	for _, sn := range rows {
		if sn.HWType == "Network" && sn.Type == "Data" && sn.Name == "Data Downloaded" && sn.Value > down.Value {
			down = sn
		}
	}
	if down.HW != "" {
		out = append(out, Reading{Key: "net.totalDown", Label: "Downloaded (since boot)", Group: "Network", Unit: "MB", Value: down.Value * 1024})
		for _, sn := range rows {
			if sn.HW == down.HW && sn.Type == "Data" && sn.Name == "Data Uploaded" {
				up = sn
			}
		}
		if up.HW != "" {
			out = append(out, Reading{Key: "net.totalUp", Label: "Uploaded (since boot)", Group: "Network", Unit: "MB", Value: up.Value * 1024})
		}
	}
	s, ok = firstOf(rows, "Memory", "Temperature")
	add("mem.temp", "Memory temperature", "Memory", s, ok)

	// Motherboard fan headers. Boards that name their headers (ASUS boards
	// report "CPU Fan", "AIO Pump", "Chassis Fan 1", ...) get exact matches;
	// otherwise the first header is assumed to be CPU_FAN.
	var fanRows []lhmSensor
	for _, s := range rows {
		if s.Type == "Fan" && (s.HWType == "SuperIO" || s.HWType == "Motherboard" || s.HWType == "EmbeddedController" || s.HWType == "Cooler") {
			fanRows = append(fanRows, s)
		}
	}
	find := func(subs ...string) (lhmSensor, bool) {
		for _, s := range fanRows {
			ln := strings.ToLower(s.Name)
			for _, sub := range subs {
				if strings.Contains(ln, sub) {
					return s, true
				}
			}
		}
		return lhmSensor{}, false
	}
	if s, ok := find("cpu fan", "cpu_fan", "cpufan"); ok {
		add("fan.cpu", "CPU fan", "Fans", s, true)
	} else if len(fanRows) > 0 {
		add("fan.cpu", "CPU fan (first header)", "Fans", fanRows[0], true)
	}
	if s, ok := find("pump", "aio", "w_pump", "water"); ok {
		add("fan.pump", "AIO pump", "Fans", s, true)
	}
	if s, ok := find("chassis", "system fan", "sys_fan", "case"); ok {
		add("fan.case", "Case fan", "Fans", s, true)
	}
	for i, s := range fanRows {
		add(fmt.Sprintf("fan.%d", i+1), fmt.Sprintf("Fan %d (%s)", i+1, s.Name), "Fans", s, true)
	}
	return out
}

func firstOf(rows []lhmSensor, hwPrefix, typ string) (lhmSensor, bool) {
	for _, s := range rows {
		if strings.HasPrefix(s.HWType, hwPrefix) && s.Type == typ {
			return s, true
		}
	}
	return lhmSensor{}, false
}

func maxCoreClock(rows []lhmSensor) (float64, bool) {
	best := 0.0
	for _, s := range rows {
		if s.HWType == "Cpu" && s.Type == "Clock" && strings.HasPrefix(s.Name, "Core #") && s.Value > best {
			best = s.Value
		}
	}
	return best, best > 0
}

func avgCoreClock(rows []lhmSensor) (float64, bool) {
	sum, n := 0.0, 0
	for _, s := range rows {
		if s.HWType == "Cpu" && s.Type == "Clock" && strings.HasPrefix(s.Name, "Core #") && s.Value > 0 {
			sum += s.Value
			n++
		}
	}
	if n == 0 {
		return 0, false
	}
	return sum / float64(n), true
}

func bestGPU(rows []lhmSensor) string {
	type cand struct {
		name  string
		score int
	}
	seen := map[string]*cand{}
	for _, s := range rows {
		if !strings.HasPrefix(s.HWType, "Gpu") {
			continue
		}
		c := seen[s.HW]
		if c == nil {
			c = &cand{name: s.HW, score: 1}
			if !integratedGPU.MatchString(s.HW) {
				c.score += 10
			}
			seen[s.HW] = c
		}
		if s.Type == "Temperature" {
			c.score++
		}
	}
	var list []*cand
	for _, c := range seen {
		list = append(list, c)
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].score > list[j].score || (list[i].score == list[j].score && list[i].name < list[j].name)
	})
	if len(list) == 0 {
		return ""
	}
	return list[0].name
}
