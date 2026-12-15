//go:build windows

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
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
	"github.com/Expos-AI/phosphor/internal/lowpriv"
	"github.com/Expos-AI/phosphor/internal/panel"
	"github.com/Expos-AI/phosphor/internal/secdir"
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
	c := w.conflicts
	c.Lock()
	if time.Since(c.at) < 5*time.Second && c.names != nil {
		names := c.names
		c.Unlock()
		return names
	}
	c.Unlock()
	// Listing USB devices can take a while: not under the lock, which every
	// UI poll takes. Two polls may both look; the later answer is kept.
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
	c.Lock()
	c.at, c.names = time.Now(), names
	c.Unlock()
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
	asking  bool      // a query is running; polls get the last answer meanwhile
	gen     int       // bumped when the task changes, so an answer asked before that is dropped
	retry   time.Time // schtasks failed: don't ask again before this
}

// set records what SetAutostart just did. When that failed (ok false) the
// task's state is unknown and the next poll asks.
func (c *autostartCache) set(on, ok bool) {
	c.mu.Lock()
	c.gen++
	c.known, c.retry = ok, time.Time{}
	if ok {
		c.enabled = on
	}
	c.mu.Unlock()
}

func (winPlatform) IsAdmin() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// inThisSession reports whether a process runs in Phosphor's own logon
// session. A program of the same name that another signed-in user runs is
// theirs: Phosphor's administrator rights could close it, but it must not.
func inThisSession(pid uint32) bool {
	var mine, theirs uint32
	if windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &mine) != nil ||
		windows.ProcessIdToSessionId(pid, &theirs) != nil {
		return false
	}
	return mine == theirs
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
			if !strings.EqualFold(n, c) || !inThisSession(pid) {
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

// schtasks runs schtasks.exe by its full path, without a window, and gives
// up after 15 seconds. The error says what schtasks printed.
func schtasks(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, secdir.System("schtasks.exe"), args...)
	cmd.Env = secdir.CleanEnv()
	cmd.WaitDelay = 2 * time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	b, err := cmd.CombinedOutput()
	out := strings.TrimSpace(string(b))
	switch {
	case err == nil:
		return out, nil
	case ctx.Err() != nil:
		return out, errors.New("schtasks: no answer after 15 seconds")
	case out == "":
		return out, fmt.Errorf("schtasks: %w", err)
	}
	return out, fmt.Errorf("schtasks: %s (%w)", out, err)
}

// taskExists reports whether a scheduled task is registered. The error is
// for schtasks not running or not answering, not for "no such task".
func taskExists(name string) (bool, error) {
	_, err := schtasks("/Query", "/TN", name)
	var said *exec.ExitError
	if err == nil || errors.As(err, &said) {
		return err == nil, nil
	}
	return false, err
}

func (w winPlatform) Autostart() bool {
	c := w.auto
	c.mu.Lock()
	if c.known || c.asking || time.Now().Before(c.retry) {
		on := c.enabled
		c.mu.Unlock()
		return on
	}
	c.asking = true
	gen := c.gen
	c.mu.Unlock()
	// Not under the lock: every UI poll of every screen comes through here
	// and schtasks can take seconds.
	on, err := taskExists(taskName)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asking = false
	switch {
	case err != nil:
		logx.Warn("can't tell whether Start with Windows is on: %v", err)
		c.retry = time.Now().Add(time.Minute)
	case c.gen == gen:
		c.enabled, c.known = on, true
	}
	return c.enabled
}

// self is the running exe, opened at start and kept open without sharing
// for write or delete. Windows lets a running exe be renamed, so a program
// without admin rights could otherwise put another file under its name
// before it is copied to the protected folder.
var self = func() *os.File {
	p, err := os.Executable()
	if err != nil {
		return nil
	}
	h, err := windows.CreateFile(u16(p), windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil
	}
	return os.NewFile(uintptr(h), p)
}()

// taskExe is the copy of Phosphor a logon task runs:
// <protected folder>\bin\Phosphor.exe, or bin\VVVV-PPPP\Phosphor.exe for a
// -device instance's task. The task has admin rights without a UAC prompt,
// so it must not run an exe from a folder any program can write.
func taskExe(name string) (string, error) {
	sub := []string{"bin"}
	if dev := strings.TrimPrefix(name, "Phosphor-"); dev != name {
		sub = append(sub, dev)
	}
	d, err := secdir.Sub(sub...)
	return filepath.Join(d, "Phosphor.exe"), err
}

// sameAsSelf reports whether the file at path is the running exe or has the
// same content.
func sameAsSelf(path string) bool {
	if self == nil {
		return false
	}
	si, err := self.Stat()
	if err != nil {
		return false
	}
	di, err := os.Stat(path)
	if err != nil {
		return false
	}
	if os.SameFile(si, di) {
		return true // started from the copy
	}
	if di.Size() != si.Size() {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	a, b := sha256.New(), sha256.New()
	_, aerr := io.Copy(a, io.NewSectionReader(self, 0, si.Size()))
	_, berr := io.Copy(b, f)
	return aerr == nil && berr == nil && bytes.Equal(a.Sum(nil), b.Sum(nil))
}

// protectExe makes the protected copy match the running exe (the one the
// user approved at the UAC prompt) and returns the copy's path.
func protectExe() (string, error) {
	dst, err := taskExe(taskName)
	if err != nil {
		return "", err
	}
	if self == nil {
		return "", errors.New("can't read the running Phosphor.exe")
	}
	si, err := self.Stat()
	if err != nil {
		return "", err
	}
	src := func() io.Reader { return io.NewSectionReader(self, 0, si.Size()) }
	if sameAsSelf(dst) {
		return dst, nil
	}
	// Written under another name and renamed over, so the task never finds
	// half an exe.
	tmp, err := os.CreateTemp(filepath.Dir(dst), "Phosphor-*.tmp")
	if err != nil {
		return "", err
	}
	_, err = io.Copy(tmp, src())
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), dst)
	}
	if err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	// Where it came from, so the copy still finds an ffmpeg.exe kept there.
	if err := os.WriteFile(filepath.Join(filepath.Dir(dst), originFile), []byte(filepath.Dir(self.Name())), 0o600); err != nil {
		logx.Warn("couldn't note where Phosphor was started from: %v", err)
	}
	logx.Info("copied this Phosphor.exe to %s for Start with Windows", dst)
	return dst, nil
}

const originFile = "origin.txt"

// originDir is the folder the protected copy was made from, when the copy is
// what is running; "" otherwise.
func originDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if d, err := secdir.Dir(); err != nil || !strings.HasPrefix(strings.ToLower(exe), strings.ToLower(d)+`\`) {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(filepath.Dir(exe), originFile))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// checkAutostart runs at every start with the task on. It brings the
// protected copy up to date with the exe that is running, and moves a task
// from an older build (which ran the exe where it was unzipped) to the copy.
func (w winPlatform) checkAutostart() {
	// Asked directly: the cached answer is "off" while a UI poll's own
	// query is still running.
	if on, err := taskExists(taskName); err != nil || !on {
		return
	}
	dst, err := protectExe()
	if err != nil {
		logx.Warn("couldn't update the copy of Phosphor that Start with Windows runs: %v", err)
		return
	}
	xml, err := schtasks("/Query", "/TN", taskName, "/XML")
	if err != nil {
		logx.Warn("couldn't check the Start with Windows task: %v", err)
		return
	}
	if strings.Contains(strings.ToLower(xml), strings.ToLower(xmlEsc(dst))) {
		return
	}
	logx.Info("the Start with Windows task ran Phosphor from a folder any program can write; pointing it at %s", dst)
	if err := w.SetAutostart(true); err != nil {
		logx.Warn("couldn't update the Start with Windows task: %v", err)
	}
}

// taskUser is the account the task is for, DOMAIN\name, from the process
// token rather than the environment.
func taskUser() (string, error) {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}
	name, domain, _, err := tu.User.Sid.LookupAccount("")
	if err != nil {
		return tu.User.Sid.String(), nil // the task XML takes a SID too
	}
	return domain + `\` + name, nil
}

// SetAutostart registers a logon task with "run with highest privileges", so
// Phosphor starts elevated at logon without a UAC prompt. The task never
// times out and ignores battery state (Task Scheduler's defaults would kill a
// long-running app after 3 days).
func (w winPlatform) SetAutostart(on bool) (err error) {
	defer func() { w.auto.set(on, err == nil) }()
	if !on {
		if _, err := schtasks("/Delete", "/TN", taskName, "/F"); err != nil {
			return err
		}
		// The copy the task ran. It stays if it is the one running now.
		if dst, err := taskExe(taskName); err == nil {
			_ = os.Remove(dst)
			_ = os.Remove(filepath.Dir(dst)) // a -device task's own folder
		}
		logx.Info("autostart disabled")
		return nil
	}
	exe, err := protectExe()
	if err != nil {
		return fmt.Errorf("couldn't put a protected copy of Phosphor in place for the task to run: %w", err)
	}
	user, err := taskUser()
	if err != nil {
		return err
	}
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
	u := utf16.Encode([]rune(xml))
	b := []byte{0xFF, 0xFE}
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	// schtasks reads the task from a file; in %TEMP% it could be swapped
	// between the write and the read.
	dir, err := secdir.Sub("tmp")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "task-*.xml")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if _, err := schtasks("/Create", "/TN", taskName, "/XML", f.Name(), "/F"); err != nil {
		return err
	}
	logx.Info("autostart enabled (scheduled task %q runs %s)", taskName, exe)
	return nil
}

func xmlEsc(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(s)
}

// OpenPath shows a folder in Explorer, started by its full path and without
// admin rights (an elevated Explorer loads this user's shell extensions).
func (winPlatform) OpenPath(p string) error {
	win, err := windows.KnownFolderPath(windows.FOLDERID_Windows, 0)
	if err != nil {
		if win, err = windows.GetSystemWindowsDirectory(); err != nil {
			return err
		}
	}
	cmd := exec.Command(filepath.Join(win, "explorer.exe"), p)
	if err := lowpriv.Apply(cmd); err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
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
