//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/Expos-AI/phosphor/internal/logx"
	"github.com/Expos-AI/phosphor/internal/panel"
)

// taskName and taskArgs get a per-screen suffix for -device instances.
var (
	taskName = "Phosphor"
	taskArgs = "--tray"
)

// conflictCache remembers which vendor programs matter for the screens
// that are plugged in (TRCC for Thermalright, CAM for NZXT, iCUE for Corsair).
// Each driven screen has its own, since each sees only its own device.
type conflictCache struct {
	sync.Mutex
	at    time.Time
	names []string
}

func (w winPlatform) conflicting() []string {
	conflictCache := w.conflicts
	conflictCache.Lock()
	defer conflictCache.Unlock()
	if time.Since(conflictCache.at) < 5*time.Second && conflictCache.names != nil {
		return conflictCache.names
	}
	seen := map[string]bool{}
	var names []string
	if refs, err := w.backend.Find(); err == nil {
		for _, r := range refs {
			if r.Model == nil {
				continue
			}
			for _, c := range r.Model.Conflicts {
				if !seen[c] {
					seen[c] = true
					names = append(names, c)
				}
			}
		}
	}
	if len(names) == 0 { // nothing plugged in yet: assume Thermalright
		names = []string{"trcc.exe", "usblcdnew.exe", "usblcd.exe"}
	}
	conflictCache.at, conflictCache.names = time.Now(), names
	return names
}

type winPlatform struct {
	backend   panel.Backend
	auto      *autostartCache
	setup     *sensorSetup
	conflicts *conflictCache
}

func (w winPlatform) StartSensorSetup() error { return w.setup.StartSensorSetup() }
func (w winPlatform) SensorSetupStatus() any  { return w.setup.SensorSetupStatus() }

// autostartCache avoids running schtasks.exe on every UI poll.
type autostartCache struct {
	mu      sync.Mutex
	known   bool
	enabled bool
}

func (winPlatform) IsAdmin() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

func processes() map[uint32]string {
	out := map[uint32]string{}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return out
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		out[e.ProcessID] = windows.UTF16ToString(e.ExeFile[:])
	}
	return out
}

func (w winPlatform) ConflictingProcesses() []string {
	seen := map[string]bool{}
	var names []string
	conflicting := w.conflicting()
	for _, n := range processes() {
		for _, c := range conflicting {
			if strings.EqualFold(n, c) && !seen[c] {
				seen[c] = true
				names = append(names, n)
			}
		}
	}
	return names
}

func (w winPlatform) CloseConflicting() error {
	var errs []string
	conflicting := w.conflicting()
	for pid, n := range processes() {
		for _, c := range conflicting {
			if !strings.EqualFold(n, c) {
				continue
			}
			h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid)
			if err != nil {
				errs = append(errs, fmt.Sprintf("%s: %v", n, err))
				continue
			}
			if err := windows.TerminateProcess(h, 0); err != nil {
				errs = append(errs, fmt.Sprintf("%s: %v", n, err))
			} else {
				logx.Info("closed %s (pid %d)", n, pid)
			}
			windows.CloseHandle(h)
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

func schtasks(args ...string) (string, error) {
	cmd := exec.Command("schtasks.exe", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (w winPlatform) Autostart() bool {
	w.auto.mu.Lock()
	defer w.auto.mu.Unlock()
	if !w.auto.known {
		_, err := schtasks("/Query", "/TN", taskName)
		w.auto.enabled, w.auto.known = err == nil, true
	}
	return w.auto.enabled
}

// SetAutostart registers a logon task with "run with highest privileges", so
// Phosphor starts elevated at logon without a UAC prompt. The task never
// times out and ignores battery state (Task Scheduler's defaults would kill a
// long-running app after 3 days).
func (w winPlatform) SetAutostart(on bool) error {
	defer func() { w.auto.mu.Lock(); w.auto.known = false; w.auto.mu.Unlock() }()
	if !on {
		if out, err := schtasks("/Delete", "/TN", taskName, "/F"); err != nil {
			return fmt.Errorf("schtasks: %s", strings.TrimSpace(out))
		}
		logx.Info("autostart disabled")
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	user := os.Getenv("USERDOMAIN") + `\` + os.Getenv("USERNAME")
	xml := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo><Description>Drives the cooler's LCD screen.</Description></RegistrationInfo>
  <Triggers><LogonTrigger><Enabled>true</Enabled><UserId>%s</UserId><Delay>PT10S</Delay></LogonTrigger></Triggers>
  <Principals><Principal id="Author"><UserId>%s</UserId><LogonType>InteractiveToken</LogonType><RunLevel>HighestAvailable</RunLevel></Principal></Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <AllowHardTerminate>true</AllowHardTerminate>
    <StartWhenAvailable>true</StartWhenAvailable>
    <IdleSettings><StopOnIdleEnd>false</StopOnIdleEnd><RestartOnIdle>false</RestartOnIdle></IdleSettings>
    <AllowStartOnDemand>true</AllowStartOnDemand>
    <Enabled>true</Enabled>
    <Hidden>false</Hidden>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <Priority>5</Priority>
  </Settings>
  <Actions Context="Author"><Exec><Command>%s</Command><Arguments>%s</Arguments><WorkingDirectory>%s</WorkingDirectory></Exec></Actions>
</Task>`, xmlEsc(user), xmlEsc(user), xmlEsc(exe), xmlEsc(taskArgs), xmlEsc(filepath.Dir(exe)))
	tmp := filepath.Join(os.TempDir(), "phosphor-task.xml")
	u := utf16.Encode([]rune(xml))
	b := []byte{0xFF, 0xFE}
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	defer os.Remove(tmp)
	if out, err := schtasks("/Create", "/TN", taskName, "/XML", tmp, "/F"); err != nil {
		return fmt.Errorf("schtasks: %s", strings.TrimSpace(out))
	}
	logx.Info("autostart enabled (scheduled task %q)", taskName)
	return nil
}

func xmlEsc(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(s)
}

func (winPlatform) OpenPath(p string) error {
	cmd := exec.Command("explorer.exe", p)
	return cmd.Start()
}

// RestartPresent repairs the screen's USB device (the "Repair USB device"
// button) and says what it did, for the toast in the UI.
func (w winPlatform) RestartPresent() (string, error) {
	refs, err := w.backend.Find()
	if err != nil {
		return "", err
	}
	if len(refs) == 0 {
		return w.repairMissing()
	}
	reinstalled := false
	for _, r := range refs {
		if !r.Broken() {
			if err := w.backend.RestartDevice(r); err == nil {
				logx.Info("restarted %s", r.InstanceID)
				continue
			} else {
				logx.Warn("restart of %s failed (%v); reinstalling", r.InstanceID, err)
			}
		}
		if err := w.backend.Reinstall(r); err != nil {
			return "", fmt.Errorf("couldn't repair the screen's USB device: %w", err)
		}
		logx.Info("reinstalled %s", r.InstanceID)
		reinstalled = true
	}
	if reinstalled {
		return "Reinstalled the screen's USB device. Reconnecting…", nil
	}
	return "Restarted the screen's USB device. Reconnecting…", nil
}

// repairMissing handles the button when Windows doesn't list the screen. If
// the screen's port holds an "Unknown USB Device" (it failed to enumerate),
// that node is reinstalled; either way USB is rescanned.
func (w winPlatform) repairMissing() (string, error) {
	type failedPorts interface {
		FailedPorts() ([]panel.DeviceRef, error)
	}
	var fixed int
	if fp, ok := w.backend.(failedPorts); ok {
		failed, err := fp.FailedPorts()
		if err != nil {
			logx.Warn("looking for failed USB ports: %v", err)
		}
		for _, r := range failed {
			logx.Info("screen's port has %s (problem %d); reinstalling it", r.InstanceID, r.Problem)
			if err := w.backend.Reinstall(r); err != nil {
				logx.Warn("reinstall of %s failed: %v", r.InstanceID, err)
				continue
			}
			fixed++
		}
	}
	if fixed == 0 {
		logx.Info("no panel visible; asking Windows to rescan USB instead")
	}
	if err := w.backend.Rescan(); err != nil {
		logx.Warn("USB rescan: %v", err)
	}
	if fixed > 0 {
		return "Windows had the screen as an \"Unknown USB Device\"; reinstalled it and rescanned USB. If it doesn't come back, shut down and switch the PSU off for 30 seconds.", nil
	}
	return "", errors.New("Windows doesn't see the screen at all, so there's nothing to restart (rescanned USB anyway). Its controller is probably hung: shut down, switch the PSU off for 30 seconds, then boot.")
}
