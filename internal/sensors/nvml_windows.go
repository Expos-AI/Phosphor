//go:build windows

package sensors

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/Expos-AI/phosphor/internal/logx"
	"github.com/Expos-AI/phosphor/internal/secdir"
)

// NVML reads NVIDIA GPU sensors through nvml.dll, the user-mode management
// library every NVIDIA driver installs. It needs no admin rights and no
// kernel driver, so GPU temperature works even before LibreHardwareMonitor
// is set up. LibreHardwareMonitor's values override these when both exist.
//
// AMD has no equivalent Phosphor can call without cgo (ADLX is a C++ COM-style
// SDK), so AMD GPU temperatures still come from LibreHardwareMonitor.
type NVML struct {
	mu     sync.Mutex
	status string
	ok     bool
	nvmlLib
}

// nvmlLib is the loaded library and the GPUs it found.
type nvmlLib struct {
	devs []uintptr
	name string

	init, shutdown, count, handle, temp, util, clock, power, fan, mem, devName *windows.LazyProc
}

func NewNVML() *NVML { return &NVML{status: "not started"} }

func (n *NVML) Name() string { return "NVIDIA (NVML)" }

func (n *NVML) Status() string { n.mu.Lock(); defer n.mu.Unlock(); return n.status }

const nvmlSuccess = 0

func nvmlPath() string {
	// The driver puts nvml.dll in System32; older drivers used NVSMI. Both
	// folders are asked from Windows, not read from %WINDIR% and friends: the
	// user's own environment can set those.
	sys := secdir.System("nvml.dll")
	if _, err := os.Stat(sys); err == nil {
		return sys
	}
	if pf, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0); err == nil {
		p := filepath.Join(pf, "NVIDIA Corporation", "NVSMI", "nvml.dll")
		if _, err := os.Stat(p); err == nil && secdir.Trusted(p) {
			return p
		}
	}
	return ""
}

// Start loads NVML in the background: nvmlInit can take a second or two,
// and the hub shouldn't wait for it.
func (n *NVML) Start(ctx context.Context) error {
	n.mu.Lock()
	n.status = "starting"
	n.mu.Unlock()
	go n.start(ctx)
	return nil
}

// start loads and initialises NVML without holding the mutex: Poll and
// Status take it on every tick, and a slow or hung nvmlInit must not stall
// the hub. Until the result is published they report "starting".
func (n *NVML) start(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			logx.Error("sensors: NVML start crashed: %v\n%s", r, debug.Stack())
			n.mu.Lock()
			n.ok, n.status = false, fmt.Sprintf("error: %v", r)
			n.mu.Unlock()
		}
	}()
	lib, status, ok := loadNVML()
	n.mu.Lock()
	n.nvmlLib, n.status, n.ok = lib, status, ok
	n.mu.Unlock()
	if !ok {
		return
	}
	logx.Info("sensors: NVML found %d NVIDIA GPU(s) %s", len(lib.devs), lib.name)
	<-ctx.Done()
	n.mu.Lock()
	defer n.mu.Unlock()
	n.ok = false
	n.shutdown.Call()
}

func loadNVML() (n nvmlLib, status string, ok bool) {
	p := nvmlPath()
	if p == "" {
		return n, "no NVIDIA driver found", false
	}
	// Absolute path only: never let the DLL search order pick up a planted copy.
	dll := windows.NewLazyDLL(p)
	if err := dll.Load(); err != nil {
		return n, "nvml.dll could not be loaded: " + err.Error(), false
	}
	n.init = dll.NewProc("nvmlInit_v2")
	n.shutdown = dll.NewProc("nvmlShutdown")
	n.count = dll.NewProc("nvmlDeviceGetCount_v2")
	n.handle = dll.NewProc("nvmlDeviceGetHandleByIndex_v2")
	n.temp = dll.NewProc("nvmlDeviceGetTemperature")
	n.util = dll.NewProc("nvmlDeviceGetUtilizationRates")
	n.clock = dll.NewProc("nvmlDeviceGetClockInfo")
	n.power = dll.NewProc("nvmlDeviceGetPowerUsage")
	n.fan = dll.NewProc("nvmlDeviceGetFanSpeed")
	n.mem = dll.NewProc("nvmlDeviceGetMemoryInfo")
	n.devName = dll.NewProc("nvmlDeviceGetName")
	for _, p := range []*windows.LazyProc{n.init, n.shutdown, n.count, n.handle, n.temp} {
		if p.Find() != nil {
			return n, "nvml.dll is missing " + p.Name, false
		}
	}
	if r, _, _ := n.init.Call(); r != nvmlSuccess {
		return n, fmt.Sprintf("NVML init failed (code %d)", r), false
	}
	var cnt uint32
	if r, _, _ := n.count.Call(uintptr(unsafe.Pointer(&cnt))); r != nvmlSuccess || cnt == 0 {
		n.shutdown.Call()
		return n, "no NVIDIA GPU", false
	}
	for i := uint32(0); i < cnt; i++ {
		var h uintptr
		if r, _, _ := n.handle.Call(uintptr(i), uintptr(unsafe.Pointer(&h))); r == nvmlSuccess {
			n.devs = append(n.devs, h)
		}
	}
	if len(n.devs) == 0 {
		n.shutdown.Call()
		return n, "no NVIDIA GPU", false
	}
	if n.devName.Find() == nil {
		buf := make([]byte, 96)
		if r, _, _ := n.devName.Call(n.devs[0], uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))); r == nvmlSuccess {
			n.name = windows.ByteSliceToString(buf)
		}
	}
	if n.name != "" {
		return n, "ok (" + n.name + ")", true
	}
	return n, "ok", true
}

func (n *NVML) Poll() []Reading {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.ok {
		return nil
	}
	d := n.devs[0] // the first GPU; LHM covers multi-GPU systems in detail
	out := make([]Reading, 0, 9)
	add := func(key, label, group, unit string, v float64) {
		out = append(out, Reading{Key: key, Label: label, Group: group, Unit: unit, Value: v})
	}
	var u uint32
	if r, _, _ := n.temp.Call(d, 0 /*NVML_TEMPERATURE_GPU*/, uintptr(unsafe.Pointer(&u))); r == nvmlSuccess {
		add("gpu.temp", "GPU temperature", "GPU", "°C", float64(u))
	}
	var ut struct{ GPU, Mem uint32 }
	if n.util.Find() == nil {
		if r, _, _ := n.util.Call(d, uintptr(unsafe.Pointer(&ut))); r == nvmlSuccess {
			add("gpu.usage", "GPU usage", "GPU", "%", float64(ut.GPU))
		}
	}
	if n.clock.Find() == nil {
		if r, _, _ := n.clock.Call(d, 0 /*NVML_CLOCK_GRAPHICS*/, uintptr(unsafe.Pointer(&u))); r == nvmlSuccess {
			add("gpu.clock", "GPU clock", "GPU", "MHz", float64(u))
		}
		if r, _, _ := n.clock.Call(d, 2 /*NVML_CLOCK_MEM*/, uintptr(unsafe.Pointer(&u))); r == nvmlSuccess {
			add("gpu.memClock", "GPU memory clock", "GPU", "MHz", float64(u))
		}
	}
	if n.power.Find() == nil {
		if r, _, _ := n.power.Call(d, uintptr(unsafe.Pointer(&u))); r == nvmlSuccess {
			add("gpu.power", "GPU power", "GPU", "W", float64(u)/1000)
		}
	}
	if n.fan.Find() == nil {
		if r, _, _ := n.fan.Call(d, uintptr(unsafe.Pointer(&u))); r == nvmlSuccess {
			add("gpu.fanPct", "GPU fan duty", "Fans", "%", float64(u))
		}
	}
	var mi struct{ Total, Free, Used uint64 }
	if n.mem.Find() == nil {
		if r, _, _ := n.mem.Call(d, uintptr(unsafe.Pointer(&mi))); r == nvmlSuccess && mi.Total > 0 {
			add("gpu.memUsed", "GPU memory used (VRAM)", "GPU", "MB", float64(mi.Used)/(1<<20))
			add("gpu.memTotal", "GPU memory total", "GPU", "MB", float64(mi.Total)/(1<<20))
			add("gpu.memUsage", "GPU memory usage", "GPU", "%", float64(mi.Used)/float64(mi.Total)*100)
		}
	}
	return out
}
