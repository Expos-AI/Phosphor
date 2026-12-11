package app

import (
	"encoding/json"
	"fmt"
	"maps"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Expos-AI/phosphor/internal/logx"
	"github.com/Expos-AI/phosphor/internal/panel"
)

// Check is one line of the Diagnostics page.
type Check struct {
	Name   string `json:"name"`
	Status string `json:"status"` // "ok", "warn", "bad" or "info"
	Detail string `json:"detail"`
}

// ProcInfo is the app's own footprint.
type ProcInfo struct {
	HeapMB      float64 `json:"heapMb"`      // live Go heap
	GoSysMB     float64 `json:"goSysMb"`     // memory the Go runtime holds from Windows
	RSSMB       float64 `json:"rssMb"`       // working set, from the OS (0 = unknown)
	Handles     int     `json:"handles"`     // open OS handles (0 = unknown)
	Goroutines  int     `json:"goroutines"`  // threads of work inside Phosphor
	GCRuns      uint32  `json:"gcRuns"`      // garbage collections since start
	GCMaxMs     float64 `json:"gcMaxMs"`     // longest of the last 256 GC pauses
	GCPerMinute float64 `json:"gcPerMinute"` // since start
	Uptime      string  `json:"uptime"`
}

// Diagnostics is everything the Diagnostics page shows and exports.
type Diagnostics struct {
	Generated time.Time         `json:"generated"`
	Version   string            `json:"version"`
	Runtime   string            `json:"runtime"`
	Checks    []Check           `json:"checks"`
	Panel     panel.Status      `json:"panel"`
	Transport panel.Stats       `json:"transport"`
	Loop      LoopStats         `json:"loop"`
	Process   ProcInfo          `json:"process"`
	Sensors   map[string]string `json:"sensors"`
}

// diagPlatform is implemented by platforms that can inspect the system
// (Windows: power settings, drivers, process handles).
type diagPlatform interface {
	SystemChecks() []Check
	ProcessCounters() (rssMB float64, handles int)
}

var started = time.Now()

// Diagnose collects the Diagnostics report. It only reads local state; it
// never sends anything anywhere.
func (a *App) Diagnose() Diagnostics {
	d := Diagnostics{
		Generated: time.Now(),
		Version:   Version,
		Runtime:   runtime.Version() + " " + runtime.GOOS + "/" + runtime.GOARCH,
		Panel:     a.Link.Status(),
		Transport: a.Link.Stats(),
		Loop:      a.LoopStats(),
		Sensors:   a.Sensors.Statuses(),
	}
	d.Process = procInfo()
	if dp, ok := a.Plat.(diagPlatform); ok {
		d.Process.RSSMB, d.Process.Handles = dp.ProcessCounters()
	}
	d.Checks = append(d.Checks, a.appChecks(d)...)
	if dp, ok := a.Plat.(diagPlatform); ok {
		d.Checks = append(d.Checks, dp.SystemChecks()...)
	}
	return d
}

func procInfo() ProcInfo {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	var maxPause uint64
	n := min(int(m.NumGC), len(m.PauseNs))
	for i := 0; i < n; i++ {
		maxPause = max(maxPause, m.PauseNs[i])
	}
	up := time.Since(started)
	return ProcInfo{
		HeapMB:      float64(m.HeapAlloc) / (1 << 20),
		GoSysMB:     float64(m.Sys) / (1 << 20),
		Goroutines:  runtime.NumGoroutine(),
		GCRuns:      m.NumGC,
		GCMaxMs:     float64(maxPause) / 1e6,
		GCPerMinute: float64(m.NumGC) / max(up.Minutes(), 1.0/60),
		Uptime:      up.Truncate(time.Second).String(),
	}
}

func (a *App) appChecks(d Diagnostics) []Check {
	var out []Check
	add := func(name, status, detail string) { out = append(out, Check{name, status, detail}) }

	switch d.Panel.State {
	case panel.StateStreaming:
		add("Screen", "ok", fmt.Sprintf("%s, %.0f frames/s", d.Panel.ProfileText, d.Panel.FPS))
	case panel.StatePaused:
		add("Screen", "info", "paused from the tray menu")
	case panel.StateSearching:
		add("Screen", "warn", "no supported screen found on USB")
	default:
		detail := string(d.Panel.State)
		if d.Panel.LastError != "" {
			detail += ": " + d.Panel.LastError
		}
		add("Screen", "warn", detail)
	}

	a.mu.Lock()
	blocking, suspects := a.blocking, a.suspects
	a.mu.Unlock()
	switch {
	case blocking != "":
		add("Other programs", "bad", blocking+" is running and fights Phosphor for the screen. Close it (and turn off its startup entry).")
	case suspects != "":
		add("Other programs", "warn", suspects+" is running. RGB suites can open cooler screens exclusively; if the screen won't connect, exclude the cooler in that program or close it.")
	default:
		add("Other programs", "ok", "no cooler or RGB software that could hold the screen is running")
	}

	t := d.Transport
	if t.DropOffs > 0 {
		add("USB drop-outs", "warn", fmt.Sprintf("the screen fell off USB by itself %d time(s). Usually the cable, a front-panel or hub port, or power saving. Try a rear motherboard USB 2.0 header.", t.DropOffs))
	} else if t.Sessions > 0 {
		add("USB drop-outs", "ok", "none since Phosphor started")
	}
	if t.LatencyP95Ms > 0 {
		st := "ok"
		if t.LatencyP95Ms > 150 {
			st = "warn"
		}
		add("Frame writes", st, fmt.Sprintf("avg %.1f ms, 95%% under %.1f ms, worst %.1f ms over the last 256 frames; %d failed, %d replaced before sending, %d identical skipped",
			t.LatencyAvgMs, t.LatencyP95Ms, t.LatencyMaxMs, t.WriteFailures, t.Superseded, t.Duplicates))
	}
	if t.BusyWaits > 0 {
		add("Access denied", "warn", fmt.Sprintf("Windows refused access to the screen %d time(s) because another program had it open", t.BusyWaits))
	}

	// In name order: a map is walked in a different order every time, which
	// made these rows swap places on each refresh of the page.
	for _, name := range slices.Sorted(maps.Keys(d.Sensors)) {
		st := d.Sensors[name]
		status := "ok"
		low := strings.ToLower(st)
		if !strings.HasPrefix(low, "ok") {
			status = "warn"
			if strings.Contains(low, "no nvidia") {
				status = "info"
			}
		}
		add("Sensors: "+name, status, st)
	}

	if mm := d.Process; mm.GCMaxMs > 50 {
		add("Memory", "warn", fmt.Sprintf("a garbage collection paused for %.0f ms", mm.GCMaxMs))
	} else {
		add("Memory", "ok", fmt.Sprintf("Go heap %.1f MB, %.1f collections/min, longest pause %.2f ms", mm.HeapMB, mm.GCPerMinute, mm.GCMaxMs))
	}
	return out
}

// DiagnosticsText is the exported report: the checks, the numbers and the
// recent log, with the Windows user name removed.
func (a *App) DiagnosticsText() string {
	d := a.Diagnose()
	var b strings.Builder
	fmt.Fprintf(&b, "Phosphor %s diagnostics, %s (%s)\n\n", d.Version, d.Generated.Format(time.RFC3339), d.Runtime)
	for _, c := range d.Checks {
		fmt.Fprintf(&b, "[%-4s] %s: %s\n", strings.ToUpper(c.Status), c.Name, c.Detail)
	}
	b.WriteString("\n")
	d.Panel.Device = usbID(d.Panel.Device) // the full id ends in the serial number
	js, _ := json.MarshalIndent(struct {
		Panel     panel.Status `json:"panel"`
		Transport panel.Stats  `json:"transport"`
		Loop      LoopStats    `json:"loop"`
		Process   ProcInfo     `json:"process"`
	}{d.Panel, d.Transport, d.Loop, d.Process}, "", "  ")
	b.Write(js)
	b.WriteString("\n\nRecent log:\n")
	for _, ln := range logx.Tail(200) {
		b.WriteString(ln)
		b.WriteString("\n")
	}
	return logx.Sanitize(b.String())
}
