//go:build windows

package sensors

import (
	"context"
	"fmt"
	"os/exec"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/Expos-AI/phosphor/internal/logx"
	"github.com/Expos-AI/phosphor/internal/secdir"
)

var (
	modPdh            = windows.NewLazySystemDLL("pdh.dll")
	procOpenQuery     = modPdh.NewProc("PdhOpenQueryW")
	procAddEnglish    = modPdh.NewProc("PdhAddEnglishCounterW")
	procCollect       = modPdh.NewProc("PdhCollectQueryData")
	procFormatted     = modPdh.NewProc("PdhGetFormattedCounterValue")
	procFormattedArr  = modPdh.NewProc("PdhGetFormattedCounterArrayW")
	modKernel         = windows.NewLazySystemDLL("kernel32.dll")
	procGlobalMemStat = modKernel.NewProc("GlobalMemoryStatusEx")
	procTick64        = modKernel.NewProc("GetTickCount64")
)

const (
	pdhFmtDouble = 0x00000200
	pdhMoreData  = 0x800007D2
)

type pdhValue struct {
	CStatus uint32
	_       uint32
	Double  float64
}

type pdhItem struct {
	Name  *uint16
	Value pdhValue
}

type counter struct {
	key, label, group, unit string
	path                    string
	sum                     bool // wildcard instance: sum all instances
	scale                   float64
	clamp                   float64
	handle                  uintptr
}

// Builtin reads what Windows itself knows (Performance Counters + memory),
// with no driver: CPU/GPU load, CPU effective clock, RAM, disk and network.
// It has no temperatures, those come from LibreHardwareMonitor.
type Builtin struct {
	mu       sync.Mutex
	query    uintptr
	counters []*counter
	freq     *counter
	perf     *counter
	status   string
	up, down float64 // bytes accumulated since start
	lastNet  time.Time
	memMTs   float64 // configured RAM speed (MT/s), read once
}

// readMemSpeed asks WMI for the RAM's configured speed once at start. WMI
// can hang, so the PowerShell that asks is given 20 seconds.
func (b *Builtin) readMemSpeed(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			logx.Error("sensors: reading the memory speed crashed: %v\n%s", r, debug.Stack())
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	ps := secdir.System("WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := exec.CommandContext(ctx, ps, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command",
		"$env:PSModulePath = $PSHOME + '\\Modules'; (Get-CimInstance Win32_PhysicalMemory | Measure-Object -Property ConfiguredClockSpeed -Maximum).Maximum")
	cmd.Env = psEnv(ps)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	cmd.WaitDelay = 3 * time.Second
	out, err := cmd.Output()
	if err != nil {
		logx.Debug("sensors: the memory speed could not be read: %v", err)
		return
	}
	if v, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64); err == nil && v > 0 {
		b.mu.Lock()
		b.memMTs = v
		b.mu.Unlock()
	}
}

func NewBuiltin() *Builtin { return &Builtin{} }

func (b *Builtin) Name() string { return "Windows counters" }

func (b *Builtin) Status() string { b.mu.Lock(); defer b.mu.Unlock(); return b.status }

func (b *Builtin) Start(ctx context.Context) error {
	go b.readMemSpeed(ctx)
	b.mu.Lock()
	defer b.mu.Unlock()
	if r, _, _ := procOpenQuery.Call(0, 0, uintptr(unsafe.Pointer(&b.query))); r != 0 {
		b.status = fmt.Sprintf("PdhOpenQuery failed (0x%x)", r)
		return fmt.Errorf("%s", b.status)
	}
	defs := []*counter{
		{key: "cpu.usage", label: "CPU usage", group: "CPU", unit: "%", path: `\Processor Information(_Total)\% Processor Utility`, clamp: 100},
		{key: "gpu.usage", label: "GPU usage (all GPUs)", group: "GPU", unit: "%", path: `\GPU Engine(*engtype_3D)\Utilization Percentage`, sum: true, clamp: 100},
		{key: "disk.activity", label: "Disk activity", group: "Storage", unit: "%", path: `\PhysicalDisk(_Total)\% Idle Time`, clamp: 100},
		{key: "disk.read", label: "Disk read", group: "Storage", unit: "MB/s", path: `\PhysicalDisk(_Total)\Disk Read Bytes/sec`, scale: 1.0 / (1 << 20)},
		{key: "disk.write", label: "Disk write", group: "Storage", unit: "MB/s", path: `\PhysicalDisk(_Total)\Disk Write Bytes/sec`, scale: 1.0 / (1 << 20)},
		{key: "net.down", label: "Download", group: "Network", unit: "KB/s", path: `\Network Interface(*)\Bytes Received/sec`, sum: true, scale: 1.0 / 1024},
		{key: "net.up", label: "Upload", group: "Network", unit: "KB/s", path: `\Network Interface(*)\Bytes Sent/sec`, sum: true, scale: 1.0 / 1024},
	}
	ok := 0
	for _, c := range defs {
		if b.add(c) {
			b.counters = append(b.counters, c)
			ok++
		}
	}
	// "% Processor Utility" is Windows 8+; fall back to the classic counter.
	if b.counters == nil || b.counters[0].key != "cpu.usage" {
		c := &counter{key: "cpu.usage", label: "CPU usage", group: "CPU", unit: "%", path: `\Processor Information(_Total)\% Processor Time`, clamp: 100}
		if b.add(c) {
			b.counters = append(b.counters, c)
			ok++
		}
	}
	b.freq = &counter{path: `\Processor Information(_Total)\Processor Frequency`}
	b.perf = &counter{path: `\Processor Information(_Total)\% Processor Performance`}
	if !b.add(b.freq) || !b.add(b.perf) {
		b.freq, b.perf = nil, nil
	}
	procCollect.Call(b.query)
	b.status = fmt.Sprintf("ok (%d counters)", ok)
	return nil
}

func (b *Builtin) add(c *counter) bool {
	p, _ := windows.UTF16PtrFromString(c.path)
	r, _, _ := procAddEnglish.Call(b.query, uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&c.handle)))
	return r == 0
}

func (b *Builtin) value(c *counter) (float64, bool) {
	if !c.sum {
		var v pdhValue
		r, _, _ := procFormatted.Call(c.handle, pdhFmtDouble, 0, uintptr(unsafe.Pointer(&v)))
		if r != 0 || v.CStatus > 1 {
			return 0, false
		}
		return v.Double, true
	}
	var size, count uint32
	r, _, _ := procFormattedArr.Call(c.handle, pdhFmtDouble, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), 0)
	if r != pdhMoreData || size == 0 {
		return 0, r == 0
	}
	buf := make([]byte, size)
	r, _, _ = procFormattedArr.Call(c.handle, pdhFmtDouble, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&buf[0])))
	if r != 0 {
		return 0, false
	}
	items := unsafe.Slice((*pdhItem)(unsafe.Pointer(&buf[0])), count)
	total := 0.0
	for _, it := range items {
		if it.Value.CStatus <= 1 {
			total += it.Value.Double
		}
	}
	return total, true
}

type memStatus struct {
	Length                                     uint32
	MemoryLoad                                 uint32
	TotalPhys, AvailPhys, TotalPage, AvailPage uint64
	TotalVirtual, AvailVirtual, AvailExtended  uint64
}

func (b *Builtin) Poll() []Reading {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []Reading
	if b.query != 0 {
		procCollect.Call(b.query)
		for _, c := range b.counters {
			v, ok := b.value(c)
			if !ok {
				continue
			}
			if c.key == "disk.activity" {
				v = 100 - v
			}
			if c.scale != 0 {
				v *= c.scale
			}
			if c.clamp != 0 {
				v = max(0, min(v, c.clamp))
			}
			out = append(out, Reading{Key: c.key, Label: c.label, Group: c.group, Unit: c.unit, Value: v})
			now := time.Now()
			if !b.lastNet.IsZero() {
				dt := now.Sub(b.lastNet).Seconds()
				switch c.key {
				case "net.down":
					b.down += v * 1024 * dt
				case "net.up":
					b.up += v * 1024 * dt
				}
			}
		}
		b.lastNet = time.Now()
		out = append(out,
			Reading{Key: "net.totalDown", Label: "Downloaded (session)", Group: "Network", Unit: "MB", Value: b.down / (1 << 20)},
			Reading{Key: "net.totalUp", Label: "Uploaded (session)", Group: "Network", Unit: "MB", Value: b.up / (1 << 20)},
		)
		if b.freq != nil {
			f, ok1 := b.value(b.freq)
			p, ok2 := b.value(b.perf)
			if ok1 && ok2 {
				out = append(out, Reading{Key: "cpu.clock", Label: "CPU clock (effective)", Group: "CPU", Unit: "MHz", Value: f * p / 100})
			}
		}
	}
	ms := memStatus{Length: uint32(unsafe.Sizeof(memStatus{}))}
	if r, _, _ := procGlobalMemStat.Call(uintptr(unsafe.Pointer(&ms))); r != 0 {
		gb := float64(1 << 30)
		out = append(out,
			Reading{Key: "mem.usage", Label: "Memory usage", Group: "Memory", Unit: "%", Value: float64(ms.MemoryLoad)},
			Reading{Key: "mem.used", Label: "Memory used", Group: "Memory", Unit: "GB", Value: float64(ms.TotalPhys-ms.AvailPhys) / gb},
			Reading{Key: "mem.available", Label: "Memory available", Group: "Memory", Unit: "GB", Value: float64(ms.AvailPhys) / gb},
			Reading{Key: "mem.total", Label: "Memory total", Group: "Memory", Unit: "GB", Value: float64(ms.TotalPhys) / gb},
			Reading{Key: "mem.availableMB", Label: "Memory available", Group: "Memory", Unit: "MB", Value: float64(ms.AvailPhys) / (1 << 20)},
		)
	}
	if b.memMTs > 0 {
		out = append(out,
			Reading{Key: "mem.speed", Label: "Memory speed", Group: "Memory", Unit: "MT/s", Value: b.memMTs},
			Reading{Key: "mem.clock", Label: "Memory clock", Group: "Memory", Unit: "MHz", Value: b.memMTs / 2},
		)
	}
	if r, _, _ := procTick64.Call(); r != 0 {
		out = append(out, Reading{Key: "sys.uptime", Label: "Uptime", Group: "Other", Unit: "h", Value: float64(r) / 3.6e6})
	}
	return out
}
