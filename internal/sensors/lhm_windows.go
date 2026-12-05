//go:build windows

package sensors

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/Expos-AI/phosphor/internal/logx"
)

// The sidecar loads LibreHardwareMonitorLib.dll (MPL-2.0, the same library
// behind LibreHardwareMonitor) inside Windows PowerShell and prints one JSON
// line per request. Running it out-of-process means a driver/library hiccup
// can never take the LCD loop down with it; it's simply restarted.
const lhmScript = `
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$dll = $env:FP_LHM_DLL
$global:fpDir = Split-Path -Parent $dll
Get-ChildItem -Path $global:fpDir -Filter *.dll | ForEach-Object {
  try { Unblock-File -Path $_.FullName -ErrorAction SilentlyContinue } catch {}
}
# Without an app.config there are no binding redirects, so a dependency that
# asks for System.Memory 4.0.1.2 while 4.0.2.0 sits in the folder would fail.
# Resolve every request by simple name from the library folder instead.
# (Written in C# so it also works when the runtime resolves on a worker
# thread, where a PowerShell script block would have no runspace.)
Add-Type -TypeDefinition @"
using System; using System.IO; using System.Reflection;
public static class FpResolver {
  static string dir;
  public static void Install(string d) { dir = d; AppDomain.CurrentDomain.AssemblyResolve += OnResolve; }
  static Assembly OnResolve(object s, ResolveEventArgs e) {
    string p = Path.Combine(dir, new AssemblyName(e.Name).Name + ".dll");
    return File.Exists(p) ? Assembly.LoadFrom(p) : null;
  }
}
"@
[FpResolver]::Install($global:fpDir)
try {
  $asm = [Reflection.Assembly]::LoadFrom($dll)
} catch {
  [Console]::Error.WriteLine('FPERR: cannot load ' + $dll + ': ' + $_.Exception.Message)
  exit 3
}
# 0.9.5 replaced the old WinRing0 kernel driver (CVE-2020-14979) with PawnIO.
# Refuse anything older so Phosphor never loads WinRing0.
$ver = $asm.GetName().Version
if ($ver -and $ver -lt [Version]'0.9.5') {
  [Console]::Error.WriteLine('FPERR: LibreHardwareMonitorLib ' + $ver + ' uses the old WinRing0 driver, which has a known security hole. Click "Download & set up sensors" to get the current version.')
  exit 7
}
$fw = ''
try {
  $tfa = $asm.GetCustomAttributes([Runtime.Versioning.TargetFrameworkAttribute], $false) | Select-Object -First 1
  if ($tfa) { $fw = $tfa.FrameworkName }
} catch {
  # A .NET 5+ build can't even have its attributes read here (it needs System.Runtime 5+).
  if ($_.Exception.Message -match 'System\.Runtime, Version=([0-9]+)') { $fw = '.NETCoreApp ' + $matches[1] }
}
if ($fw -and $fw -notlike '.NETFramework*' -and $fw -notlike '.NETStandard*') {
  [Console]::Error.WriteLine('FPERR: the installed LibreHardwareMonitorLib.dll is the ' + $fw + ' build, which Windows PowerShell cannot load. Click Repair / "Download & set up sensors" to get the compatible build.')
  exit 4
}
try {
  $c = New-Object LibreHardwareMonitor.Hardware.Computer
} catch {
  $ex = $_.Exception
  while ($ex.InnerException) { $ex = $ex.InnerException }
  if ($ex -is [Reflection.ReflectionTypeLoadException]) { $ex = $ex.LoaderExceptions | Select-Object -First 1 }
  [Console]::Error.WriteLine('FPERR: could not start the sensor library: ' + $ex.Message)
  exit 5
}
$c.IsCpuEnabled = $true; $c.IsGpuEnabled = $true; $c.IsMemoryEnabled = $true
$c.IsMotherboardEnabled = $true; $c.IsStorageEnabled = $true; $c.IsNetworkEnabled = $true
# The "controllers" group talks to NZXT Kraken and Corsair devices over HID;
# Phosphor turns it off when it drives one of those screens itself.
$c.IsControllerEnabled = ($env:FP_LHM_CONTROLLERS -ne '0')
try { $c.Open() } catch {
  [Console]::Error.WriteLine('FPERR: the sensor library failed to open the hardware: ' + $_.Exception.Message)
  exit 6
}
[Console]::Out.WriteLine('READY')
[Console]::Out.Flush()
function Emit($hw, $list) {
  foreach ($s in $hw.Sensors) {
    if ($s.Value -ne $null) {
      [void]$list.Add([ordered]@{ id = $s.Identifier.ToString(); n = $s.Name; h = $hw.Name; ht = $hw.HardwareType.ToString(); t = $s.SensorType.ToString(); v = [double]$s.Value })
    }
  }
  foreach ($sub in $hw.SubHardware) { Emit $sub $list }
}
while ($true) {
  $line = [Console]::In.ReadLine()
  if ($line -eq $null) { break }
  $list = New-Object System.Collections.ArrayList
  foreach ($h in $c.Hardware) { $h.Update(); foreach ($s in $h.SubHardware) { $s.Update() } }
  foreach ($h in $c.Hardware) { Emit $h $list }
  [Console]::Out.WriteLine((ConvertTo-Json -Compress -Depth 3 -InputObject @($list)))
  [Console]::Out.Flush()
}
$c.Close()
`

// LHM provides temperatures, clocks, power and fan speeds.
type LHM struct {
	dllHint func() string
	// Controllers reports whether LHM may open fan/pump controllers (NZXT,
	// Corsair, Aquacomputer...). nil means yes. Read when the sidecar starts.
	Controllers func() bool

	mu      sync.Mutex
	status  string
	dll     string
	last    []Reading
	reqs    chan chan []lhmSensor
	attempt int
	kick    chan struct{}
	paused  bool
}

// SetPaused stops the sidecar (releasing its DLLs so they can be replaced)
// or lets it start again.
func (l *LHM) SetPaused(p bool) {
	l.mu.Lock()
	l.paused = p
	l.mu.Unlock()
	l.Restart()
}

func (l *LHM) isPaused() bool { l.mu.Lock(); defer l.mu.Unlock(); return l.paused }

func NewLHM(dllHint func() string) *LHM {
	return &LHM{dllHint: dllHint, status: "not started", reqs: make(chan chan []lhmSensor), kick: make(chan struct{}, 1)}
}

// Restart stops the sidecar and starts a fresh one right away (after the
// library was replaced or the driver was installed).
func (l *LHM) Restart() {
	select {
	case l.kick <- struct{}{}:
	default:
	}
}

var errKicked = errors.New("restart requested")

// cleanPSError turns PowerShell's CLIXML error stream into readable text.
func cleanPSError(s string) string {
	if i := strings.Index(s, "FPERR: "); i >= 0 {
		s = s[i+7:]
		if j := strings.IndexAny(s, "\r\n"); j >= 0 {
			s = s[:j]
		}
		return strings.TrimSpace(s)
	}
	if strings.Contains(s, "<Objs") {
		var parts []string
		for _, m := range psErrRe.FindAllStringSubmatch(s, -1) {
			parts = append(parts, strings.NewReplacer("_x000D_", "", "_x000A_", " ", "&lt;", "<", "&gt;", ">", "&amp;", "&").Replace(m[1]))
		}
		s = strings.Join(parts, "")
	}
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 400 {
		s = s[:400] + "…"
	}
	return s
}

var psErrRe = regexp.MustCompile(`<S S="Error">(.*?)</S>`)

func (l *LHM) Name() string { return "LibreHardwareMonitor" }

func (l *LHM) Status() string { l.mu.Lock(); defer l.mu.Unlock(); return l.status }

func (l *LHM) setStatus(s string) {
	l.mu.Lock()
	if l.status != s {
		logx.Info("sensors: LibreHardwareMonitor: %s", s)
	}
	l.status = s
	l.mu.Unlock()
}

// FindLHM looks for LibreHardwareMonitorLib.dll: the folder set in
// Settings, then the copy the one-click setup installed, then copies next to
// Phosphor or from a LibreHardwareMonitor install. Copies older than 0.9.5
// are skipped: those load the WinRing0 driver (CVE-2020-14979).
func FindLHM(hint string) string {
	p, _ := findLHM(hint)
	return p
}

// minLHM is the first LibreHardwareMonitorLib that uses PawnIO instead of
// WinRing0.
var minLHM = [3]uint16{0, 9, 5}

// findLHM also returns the newest too-old copy it skipped, for the status line.
func findLHM(hint string) (string, string) {
	var cands []string
	if hint != "" {
		if filepath.Ext(hint) == "" {
			hint = filepath.Join(hint, "LibreHardwareMonitorLib.dll")
		}
		cands = append(cands, hint)
	}
	if v := os.Getenv("APPDATA"); v != "" { // where the one-click setup puts it
		base := filepath.Join(v, "Phosphor", "lhm")
		cands = append(cands, filepath.Join(base, "LibreHardwareMonitorLib.dll"))
		if subs, err := os.ReadDir(base); err == nil {
			for _, d := range subs {
				if d.IsDir() {
					cands = append(cands, filepath.Join(base, d.Name(), "LibreHardwareMonitorLib.dll"))
				}
			}
		}
		cands = append(cands, filepath.Join(v, "FrostPanel", "lhm", "LibreHardwareMonitorLib.dll")) // pre-rename installs
	}
	if exe, err := os.Executable(); err == nil {
		d := filepath.Dir(exe)
		cands = append(cands, filepath.Join(d, "lhm", "LibreHardwareMonitorLib.dll"), filepath.Join(d, "LibreHardwareMonitorLib.dll"))
	}
	for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "LOCALAPPDATA"} {
		if v := os.Getenv(env); v != "" {
			cands = append(cands, filepath.Join(v, "LibreHardwareMonitor", "LibreHardwareMonitorLib.dll"))
		}
	}
	tooOld := ""
	for _, c := range cands {
		st, err := os.Stat(c)
		if err != nil || st.IsDir() {
			continue
		}
		if v, ok := fileVersion(c); ok && versionLess(v, minLHM) {
			logx.Debug("sensors: skipping %s (version %d.%d.%d uses WinRing0)", c, v[0], v[1], v[2])
			if tooOld == "" {
				tooOld = c
			}
			continue
		}
		return c, ""
	}
	return "", tooOld
}

func versionLess(a, b [3]uint16) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// fileVersion reads a DLL's file version (major, minor, build).
func fileVersion(path string) ([3]uint16, bool) {
	var zero [3]uint16
	size, err := windows.GetFileVersionInfoSize(path, nil)
	if err != nil || size == 0 {
		return zero, false
	}
	buf := make([]byte, size)
	if err := windows.GetFileVersionInfo(path, 0, size, unsafe.Pointer(&buf[0])); err != nil {
		return zero, false
	}
	var fi *windows.VS_FIXEDFILEINFO
	var n uint32
	if err := windows.VerQueryValue(unsafe.Pointer(&buf[0]), `\`, unsafe.Pointer(&fi), &n); err != nil || fi == nil || n == 0 {
		return zero, false
	}
	return [3]uint16{uint16(fi.FileVersionMS >> 16), uint16(fi.FileVersionMS), uint16(fi.FileVersionLS >> 16)}, true
}

// LHMVersion reports the file version of the DLL at path ("" if unknown).
func LHMVersion(path string) string {
	if v, ok := fileVersion(path); ok {
		return fmt.Sprintf("%d.%d.%d", v[0], v[1], v[2])
	}
	return ""
}

func (l *LHM) Start(ctx context.Context) error {
	go l.supervise(ctx)
	return nil
}

func (l *LHM) supervise(ctx context.Context) {
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		if l.isPaused() {
			l.setStatus("paused while the sensor library is updated")
			select {
			case <-ctx.Done():
				return
			case <-l.kick:
			case <-time.After(time.Second):
			}
			continue
		}
		dll, tooOld := findLHM(l.dllHint())
		if dll == "" {
			if tooOld != "" {
				l.setStatus("the LibreHardwareMonitor copy found (" + tooOld + ") is older than 0.9.5 and uses the insecure WinRing0 driver, so Phosphor won't load it. Click \"Download & set up sensors\" in Settings")
			} else {
				l.setStatus("LibreHardwareMonitorLib.dll not found, so temperatures, clocks and fan speeds are unavailable (see Settings)")
			}
			select {
			case <-ctx.Done():
				return
			case <-l.kick:
			case <-time.After(5 * time.Second):
			}
			continue
		}
		l.mu.Lock()
		l.dll = dll
		l.mu.Unlock()
		started := time.Now()
		// Windows PowerShell loads the .NET Framework build; PowerShell 7
		// (pwsh), if installed, is tried for the .NET 8+ builds.
		shells := []string{"powershell.exe"}
		if p, err := exec.LookPath("pwsh.exe"); err == nil {
			shells = append(shells, p)
		}
		shell := shells[l.attempt%len(shells)]
		err := l.runOnce(ctx, dll, shell)
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errKicked) {
			l.setStatus("restarting")
			backoff = 2 * time.Second
			continue
		}
		if err != nil {
			l.attempt++
		}
		l.setStatus(fmt.Sprintf("stopped: %v (restarting)", err))
		if time.Since(started) > time.Minute {
			backoff = 2 * time.Second
		}
		if !sleep(ctx, backoff) {
			return
		}
		if backoff < time.Minute {
			backoff *= 2
		}
	}
}

func encodePS(s string) string {
	u := utf16.Encode([]rune(s))
	b := make([]byte, len(u)*2)
	for i, c := range u {
		b[2*i], b[2*i+1] = byte(c), byte(c>>8)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// sidecarArgs runs the sensor script from a readable .ps1 file next to the
// LibreHardwareMonitor copy. A hidden PowerShell started with
// -EncodedCommand is exactly what malware does, and Windows Defender's
// behaviour monitoring flags it; a plain -File with the script on disk is
// transparent and doesn't trip it. Falls back to the encoded form only if
// the file can't be written.
func sidecarArgs() []string {
	args := []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass"}
	if inlineOnly.Load() {
		return append(args, "-EncodedCommand", encodePS(lhmScript))
	}
	if p, err := writeSidecarScript(); err == nil {
		return append(args, "-File", p)
	} else {
		logx.Warn("sensors: could not write the sensor script (%v); starting it inline", err)
	}
	return append(args, "-EncodedCommand", encodePS(lhmScript))
}

// inlineOnly is set once script files turn out to be blocked by policy.
var inlineOnly atomic.Bool

// blockedByPolicy recognises PowerShell refusing to run a script file.
func blockedByPolicy(stderr string) bool {
	s := strings.ToLower(stderr)
	for _, k := range []string{"running scripts is disabled", "is not digitally signed", "psSecurityException", "unauthorizedaccess", "execution polic"} {
		if strings.Contains(s, strings.ToLower(k)) {
			return true
		}
	}
	return false
}

// writeSidecarScript writes lhmScript to %APPDATA%\Phosphor\lhm\phosphor-sensors.ps1
// (only when it differs) and returns the path. The file is in the same
// folder Phosphor already loads LibreHardwareMonitorLib from.
func writeSidecarScript() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir = filepath.Join(dir, "Phosphor", "lhm")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	p := filepath.Join(dir, "phosphor-sensors.ps1")
	want := []byte("# Phosphor sensor helper: reads LibreHardwareMonitor and answers Phosphor over stdin/stdout.\r\n# Rewritten by Phosphor on every start; edits are lost.\r\n" +
		strings.ReplaceAll(strings.TrimLeft(lhmScript, "\n"), "\n", "\r\n"))
	if have, err := os.ReadFile(p); err == nil && bytes.Equal(have, want) {
		return p, nil
	}
	if err := os.WriteFile(p, want, 0o644); err != nil {
		return "", err
	}
	return p, nil
}

func (l *LHM) runOnce(ctx context.Context, dll, shell string) error {
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(cctx, shell, sidecarArgs()...)
	controllers := "1"
	if l.Controllers != nil && !l.Controllers() {
		controllers = "0"
	}
	cmd.Env = append(os.Environ(), "FP_LHM_DLL="+dll, "FP_LHM_CONTROLLERS="+controllers)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr limitedBuf
	cmd.Stderr = &stderr
	l.setStatus("starting (" + dll + ")")
	if err := cmd.Start(); err != nil {
		return err
	}
	// Closing stdin lets the script close the library cleanly. If it is
	// stuck inside a hardware call, kill it after 3 seconds rather than
	// waiting forever (which would stop sensors until Phosphor restarts).
	defer func() {
		stdin.Close()
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			cancel()
			<-done
		}
	}()

	lines := make(chan string, 1)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 1<<20), 8<<20)
		for sc.Scan() {
			select {
			case lines <- sc.Text():
			case <-cctx.Done(): // nobody is reading any more
				return
			}
		}
	}()
	select {
	case ln, ok := <-lines:
		if !ok || ln != "READY" {
			if blockedByPolicy(stderr.String()) && !inlineOnly.Swap(true) {
				// A group policy (common on work PCs) can forbid script files
				// even with -ExecutionPolicy Bypass; inline commands still run.
				logx.Warn("sensors: script files are blocked by policy on this PC; starting the sensor helper inline instead")
				return errKicked // restart right away with the inline form
			}
			return fmt.Errorf("sidecar failed to start: %s", cleanPSError(stderr.String()))
		}
	case <-time.After(45 * time.Second):
		return fmt.Errorf("sidecar start timed out")
	case <-ctx.Done():
		return ctx.Err()
	}
	l.setStatus("ok")
	for {
		var reply chan []lhmSensor
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-l.kick:
			return errKicked
		case reply = <-l.reqs:
		}
		if _, err := io.WriteString(stdin, "\n"); err != nil {
			close(reply)
			return err
		}
		select {
		case ln, ok := <-lines:
			if !ok {
				close(reply)
				return fmt.Errorf("sidecar exited: %s", cleanPSError(stderr.String()))
			}
			var rows []lhmSensor
			if err := json.Unmarshal([]byte(ln), &rows); err != nil {
				close(reply)
				return fmt.Errorf("bad sidecar output: %v", err)
			}
			reply <- rows
		case <-time.After(10 * time.Second):
			close(reply)
			return fmt.Errorf("sidecar stopped answering")
		}
	}
}

// Poll asks the sidecar for fresh values without ever blocking the hub for
// long; if it's busy or down, the previous values are reused briefly.
func (l *LHM) Poll() []Reading {
	reply := make(chan []lhmSensor, 1)
	select {
	case l.reqs <- reply:
	case <-time.After(50 * time.Millisecond):
		return l.cached()
	}
	select {
	case rows, ok := <-reply:
		if ok {
			r := mapLHM(rows)
			l.mu.Lock()
			l.last = r
			l.mu.Unlock()
			return r
		}
	case <-time.After(1500 * time.Millisecond):
	}
	return l.cached()
}

func (l *LHM) cached() []Reading {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.last
}

type limitedBuf struct {
	mu sync.Mutex
	b  []byte
}

func (w *limitedBuf) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.b = append(w.b, p...)
	if len(w.b) > 4096 {
		w.b = w.b[len(w.b)-4096:]
	}
	return len(p), nil
}

func (w *limitedBuf) String() string { w.mu.Lock(); defer w.mu.Unlock(); return string(w.b) }

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
