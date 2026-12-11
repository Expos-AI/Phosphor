//go:build windows

package main

import (
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/Expos-AI/phosphor/internal/app"
	"github.com/Expos-AI/phosphor/internal/sensors"
)

var (
	powrprof              = windows.NewLazySystemDLL("powrprof.dll")
	pPowerGetActiveScheme = powrprof.NewProc("PowerGetActiveScheme")
	pPowerReadACValue     = powrprof.NewProc("PowerReadACValueIndex")
	pPowerReadDCValue     = powrprof.NewProc("PowerReadDCValueIndex")
	pGetProcessHandles    = kernel32.NewProc("GetProcessHandleCount")
	pGetSystemPowerStatus = kernel32.NewProc("GetSystemPowerStatus")
	pK32GetProcessMemInfo = kernel32.NewProc("K32GetProcessMemoryInfo")
)

// USB settings > USB selective suspend setting, in the active power plan.
var (
	guidUSBSubgroup         = windows.GUID{Data1: 0x2a737441, Data2: 0x1930, Data3: 0x4402, Data4: [8]byte{0x8d, 0x77, 0xb2, 0xbe, 0xbb, 0xa3, 0x08, 0xa3}}
	guidUSBSelectiveSuspend = windows.GUID{Data1: 0x48e6b7a6, Data2: 0x50f5, Data3: 0x4782, Data4: [8]byte{0xa5, 0xd4, 0x53, 0xbb, 0x8f, 0x07, 0xe2, 0x26}}
)

// rgbSoftware are programs that can open cooler screens or their HID
// interfaces exclusively. They are reported as suspects, never closed.
var rgbSoftware = []string{"SignalRgb.exe", "OpenRGB.exe", "iCUE.exe", "NZXT CAM.exe", "FanControl.exe", "LightingService.exe"}

// RGBSoftware lists running RGB/fan suites other than the screen's own app
// (that one is handled as a conflict).
func (w winPlatform) RGBSoftware() []string {
	own := map[string]bool{}
	for _, c := range w.conflicting() {
		own[strings.ToLower(c)] = true
	}
	var out []string
	seen := map[string]bool{}
	for _, n := range processes() {
		for _, c := range rgbSoftware {
			if strings.EqualFold(n, c) && !own[strings.ToLower(c)] && !seen[c] {
				seen[c] = true
				out = append(out, strings.TrimSuffix(n, ".exe"))
			}
		}
	}
	return out
}

// selectiveSuspend reads the active power plan's USB selective suspend
// setting for AC and battery (1 = enabled).
func selectiveSuspend() (ac, dc uint32, ok bool) {
	var scheme *windows.GUID
	if r, _, _ := pPowerGetActiveScheme.Call(0, uintptr(unsafe.Pointer(&scheme))); r != 0 || scheme == nil {
		return 0, 0, false
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(scheme)))
	r1, _, _ := pPowerReadACValue.Call(0, uintptr(unsafe.Pointer(scheme)), uintptr(unsafe.Pointer(&guidUSBSubgroup)), uintptr(unsafe.Pointer(&guidUSBSelectiveSuspend)), uintptr(unsafe.Pointer(&ac)))
	r2, _, _ := pPowerReadDCValue.Call(0, uintptr(unsafe.Pointer(scheme)), uintptr(unsafe.Pointer(&guidUSBSubgroup)), uintptr(unsafe.Pointer(&guidUSBSelectiveSuspend)), uintptr(unsafe.Pointer(&dc)))
	return ac, dc, r1 == 0 && r2 == 0
}

// hasBattery reports whether the PC has a battery. A desktop's power plan
// still carries an "on battery" value for every setting, which Windows
// doesn't show and which never applies.
func hasBattery() bool {
	var st struct {
		ACLine, BatteryFlag, BatteryPercent, Flags byte
		LifeTime, FullLifeTime                     uint32
	}
	if r, _, _ := pGetSystemPowerStatus.Call(uintptr(unsafe.Pointer(&st))); r == 0 {
		return true // unknown: report both values
	}
	return st.BatteryFlag&128 == 0 && st.BatteryFlag != 255
}

func serviceInstalled(name string) bool {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Services\`+name, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	k.Close()
	return true
}

// SystemChecks inspects Windows for things that break the screen or the
// sensors. Read-only: nothing is changed and nothing leaves the PC.
func (w winPlatform) SystemChecks() []app.Check {
	var out []app.Check
	add := func(name, status, detail string) {
		out = append(out, app.Check{Name: name, Status: status, Detail: detail})
	}

	if w.IsAdmin() {
		add("Administrator", "ok", "running elevated, so every sensor is readable")
	} else {
		add("Administrator", "warn", "not elevated: CPU temperature, power and motherboard sensors need admin rights. Turn on Start with Windows (it starts Phosphor elevated without a UAC prompt) or run Phosphor as administrator.")
	}

	if ac, dc, ok := selectiveSuspend(); ok {
		const fix = " (Windows may power down idle USB devices). Phosphor keeps its own connection awake, but if the screen drops out: Control Panel > Power Options > Change plan settings > Change advanced power settings > USB settings > USB selective suspend setting > Disabled."
		battery := hasBattery()
		switch {
		case ac == 0 && (dc == 0 || !battery):
			add("USB selective suspend", "ok", "off in the active power plan")
		case ac == 0:
			add("USB selective suspend", "warn", "off when plugged in, but on when running on battery"+fix)
		case battery && dc == 0:
			add("USB selective suspend", "warn", "off on battery, but on when plugged in"+fix)
		default:
			add("USB selective suspend", "warn", "on in the active power plan"+fix)
		}
	}

	if serviceInstalled("PawnIO") {
		add("PawnIO driver", "ok", "installed (LibreHardwareMonitor uses it for CPU and motherboard sensors)")
	} else {
		add("PawnIO driver", "warn", "not installed: CPU temperature and motherboard sensors are unavailable. Click \"Download & set up sensors\" in Settings.")
	}

	var ring0 []string
	for _, n := range []string{"WinRing0_1_2_0", "WinRing0x64", "WinRing0_1_2", "R0LibreHardwareMonitor", "R0FanControl"} {
		if serviceInstalled(n) {
			ring0 = append(ring0, n)
		}
	}
	if len(ring0) > 0 {
		add("WinRing0 driver", "warn", fmt.Sprintf("installed by another program (%s). Phosphor never loads it, but it has a known security hole (CVE-2020-14979): update or remove the program that installed it (older LibreHardwareMonitor, OpenHardwareMonitor, FanControl and some RGB tools).", strings.Join(ring0, ", ")))
	} else {
		add("WinRing0 driver", "ok", "not installed")
	}

	if dll := sensors.FindLHM(""); dll != "" {
		add("LibreHardwareMonitor", "ok", "version "+sensors.LHMVersion(dll)+" at "+dll)
	}
	return out
}

type processMemoryCounters struct {
	Cb                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
}

// ProcessCounters returns Phosphor's working set and open handle count.
func (winPlatform) ProcessCounters() (float64, int) {
	self := windows.CurrentProcess()
	var handles uint32
	pGetProcessHandles.Call(uintptr(self), uintptr(unsafe.Pointer(&handles)))
	var pmc processMemoryCounters
	pmc.Cb = uint32(unsafe.Sizeof(pmc))
	rss := 0.0
	if r, _, _ := pK32GetProcessMemInfo.Call(uintptr(self), uintptr(unsafe.Pointer(&pmc)), uintptr(pmc.Cb)); r != 0 {
		rss = float64(pmc.WorkingSetSize) / (1 << 20)
	}
	return rss, int(handles)
}
