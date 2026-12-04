//go:build !windows

package main

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Expos-AI/phosphor/internal/app"
	"github.com/Expos-AI/phosphor/internal/panel"
)

// soak runs the app against the simulated screen and prints one CSV line
// every 10 s plus a summary: the numbers the v1.0 soak test checks.
func soak(a *app.App, link *panel.Link, d, powerEvery time.Duration) {
	cpu := func() time.Duration {
		var ru syscall.Rusage
		_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
		return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
	}
	rss := func() float64 {
		b, _ := os.ReadFile("/proc/self/status")
		for _, ln := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(ln, "VmRSS:") {
				f := strings.Fields(ln)
				kb, _ := strconv.ParseFloat(f[1], 64)
				return kb / 1024
			}
		}
		return 0
	}
	time.Sleep(5 * time.Second) // connect + boot animation
	fmt.Println("t_s,rss_mb,heap_mb,gc_runs,gc_max_pause_ms,cpu_pct_1core,frames_sent,frames_drawn,frames_skipped,goroutines")
	start, cpu0 := time.Now(), cpu()
	var m0 runtime.MemStats
	runtime.ReadMemStats(&m0)
	lastCPU, lastT := cpu0, start
	peakRSS, peakHeap, maxPause := 0.0, 0.0, uint64(0)
	off := false
	lastPower := start
	for time.Since(start) < d {
		time.Sleep(time.Second)
		if powerEvery > 0 && time.Since(lastPower) >= powerEvery {
			off = !off
			a.SetDisplayOff(off)
			lastPower = time.Now()
		}
		if int(time.Since(start).Seconds())%10 != 0 {
			continue
		}
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		for i := 0; i < min(int(m.NumGC-m0.NumGC), len(m.PauseNs)); i++ {
			maxPause = max(maxPause, m.PauseNs[(int(m.NumGC)-1-i+len(m.PauseNs))%len(m.PauseNs)])
		}
		now, c := time.Now(), cpu()
		pct := float64(c-lastCPU) / float64(now.Sub(lastT)) * 100
		lastCPU, lastT = c, now
		r, h := rss(), float64(m.HeapAlloc)/(1<<20)
		peakRSS, peakHeap = max(peakRSS, r), max(peakHeap, h)
		ls := a.LoopStats()
		fmt.Printf("%.0f,%.1f,%.1f,%d,%.2f,%.1f,%d,%d,%d,%d\n", time.Since(start).Seconds(), r, h, m.NumGC-m0.NumGC,
			float64(maxPause)/1e6, pct, link.Stats().FramesSent, ls.Frames, ls.Skipped, runtime.NumGoroutine())
	}
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	el := time.Since(start)
	fmt.Printf("# summary: %v, peak RSS %.1f MB, peak heap %.1f MB, %d GCs (%.1f/min), longest GC pause %.2f ms, avg CPU %.1f%% of one core, %.1f MB allocated/s\n",
		el.Truncate(time.Second), peakRSS, peakHeap, m.NumGC-m0.NumGC, float64(m.NumGC-m0.NumGC)/el.Minutes(),
		float64(maxPause)/1e6, float64(cpu()-cpu0)/float64(el)*100, float64(m.TotalAlloc-m0.TotalAlloc)/(1<<20)/el.Seconds())
}
