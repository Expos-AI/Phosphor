//go:build windows

package sensors

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/Expos-AI/phosphor/internal/logx"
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
	devs   []uintptr
	name   string

	init, shutdown, count, handle, temp, util, clock, power, fan, mem, devName *windows.LazyProc
}

func NewNVML() *NVML { return &NVML{status: "not started"} }

func (n *NVML) Name() string { return "NVIDIA (NVML)" }

func (n *NVML) Status() string { n.mu.Lock(); defer n.mu.Unlock(); return n.status }

const nvmlSuccess = 0

func nvmlPath() string {
	// The driver puts nvml.dll in System32; older drivers used NVSMI.
	sys := filepath.Join(os.Getenv("WINDIR"), "System32", "nvml.dll")
	if _, err := os.Stat(sys); err == nil {
		return sys
	}
	if pf := os.Getenv("ProgramW6432"); pf != "" {
		p := filepath.Join(pf, "NVIDIA Corporation", "NVSMI", "nvml.dll")
		if _, err := os.Stat(p); err == nil {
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

func (n *NVML) start(ctx context.Context) {
	n.mu.Lock()
	defer n.mu.Unlock()
	p := nvmlPath()
	if p == "" {
		n.status = "no NVIDIA driver found"
		return
	}
	// Absolute path only: never let the DLL search order pick up a planted copy.
	dll := windows.NewLazyDLL(p)
	if err := dll.Load(); err != nil {
		n.status = "nvml.dll could not be loaded: " + err.Error()
		return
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
			n.status = "nvml.dll is missing " + p.Name
			return
		}
	}
	if r, _, _ := n.init.Call(); r != nvmlSuccess {
		n.status = fmt.Sprintf("NVML init failed (code %d)", r)
		return
	}
	var cnt uint32
	if r, _, _ := n.count.Call(uintptr(unsafe.Pointer(&cnt))); r != nvmlSuccess || cnt == 0 {
		n.status = "no NVIDIA GPU"
		n.shutdown.Call()
		return
	}
	for i := uint32(0); i < cnt; i++ {
		var h uintptr
		if r, _, _ := n.handle.Call(uintptr(i), uintptr(unsafe.Pointer(&h))); r == nvmlSuccess {
			n.devs = append(n.devs, h)
		}
	}
	if len(n.devs) == 0 {
		n.status = "no NVIDIA GPU"
		n.shutdown.Call()
		return
	}
	if n.devName.Find() == nil {
		buf := make([]byte, 96)
		if r, _, _ := n.devName.Call(n.devs[0], uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))); r == nvmlSuccess {
			n.name = windows.ByteSliceToString(buf)
		}
	}
	n.ok = true
	n.status = "ok"
	if n.name != "" {
		n.status = "ok (" + n.name + ")"
	}
	logx.Info("sensors: NVML found %d NVIDIA GPU(s) %s", len(n.devs), n.name)
	go func() {
		<-ctx.Done()
		n.mu.Lock()
		defer n.mu.Unlock()
		if n.ok {
			n.ok = false
			n.shutdown.Call()
		}
	}()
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
