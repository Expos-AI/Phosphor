//go:build windows

package sensors

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/Expos-AI/phosphor/internal/logx"
	"github.com/Expos-AI/phosphor/internal/secdir"
)

// The sidecar loads LibreHardwareMonitorLib.dll (MPL-2.0, the same library
// behind LibreHardwareMonitor) inside Windows PowerShell and prints one JSON
// line per request. Running it out-of-process means a driver/library hiccup
// can never take the LCD loop down with it; it's simply restarted.
const lhmScript = `
# Modules only from PowerShell's own folder: one planted in the user's
# Documents must not be able to stand in for a cmdlet used below.
$env:PSModulePath = $PSHOME + '\Modules'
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
    string n = new AssemblyName(e.Name).Name;
    if (n != Path.GetFileName(n)) return null; // only files directly in the library folder
    string p = Path.Combine(dir, n + ".dll");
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
      # ConvertTo-Json writes NaN and Infinity as bare words, which isn't JSON.
      $v = [double]$s.Value
      if ([double]::IsNaN($v) -or [double]::IsInfinity($v)) { continue }
      [void]$list.Add([ordered]@{ id = $s.Identifier.ToString(); n = $s.Name; h = $hw.Name; ht = $hw.HardwareType.ToString(); t = $s.SensorType.ToString(); v = $v })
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
	lastAt  time.Time     // when last was read
	took    time.Duration // how long the sidecar needed for it
	fresh   chan struct{} // closed and replaced whenever last is updated
	wake    chan struct{} // closed and replaced by Restart and SetPaused
	exited  chan struct{} // closed once the running sidecar is gone; nil when none runs
	ready   bool          // the sidecar is up and takes requests
	paused  bool
	reqs    chan struct{}
	attempt int
}

const (
	// staleAfter is how long the last readings are shown without a new
	// answer. After that a stopped or paused sidecar shows nothing rather
	// than a frozen temperature that looks live.
	staleAfter = 15 * time.Second
	// pollWait is how long Poll holds the hub up for a fresh answer.
	pollWait = 1500 * time.Millisecond
	// badLines is how many unreadable answers in a row restart the sidecar.
	badLines = 3
)

// SetPaused stops the sidecar (releasing its DLLs so they can be replaced)
// or lets it start again. Pausing returns once the sidecar process is gone,
// so the caller can replace the library straight away.
func (l *LHM) SetPaused(p bool) {
	l.mu.Lock()
	l.paused = p
	l.wakeLocked()
	exited := l.exited
	l.mu.Unlock()
	if !p || exited == nil {
		return
	}
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		logx.Warn("sensors: the sensor helper was still running 10 s after it was paused; its files may still be in use")
	}
}

func NewLHM(dllHint func() string) *LHM {
	return &LHM{dllHint: dllHint, status: "not started", reqs: make(chan struct{}, 1),
		fresh: make(chan struct{}), wake: make(chan struct{})}
}

// Restart stops the sidecar and starts a fresh one right away (after the
// library was replaced or the driver was installed).
func (l *LHM) Restart() {
	l.mu.Lock()
	l.wakeLocked()
	l.mu.Unlock()
}

// wakeLocked interrupts whatever the supervisor is waiting for. The channel
// is replaced each time, so a request made before a sidecar was started
// can't restart that one again.
func (l *LHM) wakeLocked() {
	close(l.wake)
	l.wake = make(chan struct{})
}

func (l *LHM) state() (wake chan struct{}, paused bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.wake, l.paused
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

func (l *LHM) Status() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.status == "ok" && !l.lastAt.IsZero() && time.Since(l.lastAt) > staleAfter {
		return "starting: waiting for the sensor helper to answer (the old readings are stale and hidden)"
	}
	return l.status
}

func (l *LHM) setStatus(s string) {
	l.mu.Lock()
	if l.status != s {
		logx.Info("sensors: LibreHardwareMonitor: %s", s)
	}
	l.status = s
	l.mu.Unlock()
}

// FindLHM looks for LibreHardwareMonitorLib.dll: the folder set in
// Settings, then the copy the one-click setup installed in the protected
// folder, then a LibreHardwareMonitor install in Program Files. Phosphor
// runs as administrator, so a copy anywhere a program can write without
// elevation (%APPDATA%, next to the exe) is never loaded. Copies older than
// 0.9.5 are skipped: those load the WinRing0 driver (CVE-2020-14979).
func FindLHM(hint string) string {
	p, _, _ := findLHM(hint)
	return p
}

// minLHM is the first LibreHardwareMonitorLib that uses PawnIO instead of
// WinRing0.
var minLHM = [3]uint16{0, 9, 5}

const lhmDLL = "LibreHardwareMonitorLib.dll"

// findLHM also returns, for the status line, the newest too-old copy it
// skipped and a copy it ignored because of where it sits.
func findLHM(hint string) (dll, tooOld, untrusted string) {
	var cands []string
	if hint != "" {
		if st, err := os.Stat(hint); (err == nil && st.IsDir()) || filepath.Ext(hint) == "" {
			hint = filepath.Join(hint, lhmDLL)
		}
		cands = append(cands, hint)
	}
	// Where the one-click setup puts it. Not created here: setup swaps the
	// whole folder in, and one made in between would be in its way.
	if dir, err := secdir.Dir(); err == nil {
		base := filepath.Join(dir, "lhm")
		cands = append(cands, filepath.Join(base, lhmDLL))
		if subs, err := os.ReadDir(base); err == nil {
			for _, d := range subs {
				if d.IsDir() {
					cands = append(cands, filepath.Join(base, d.Name(), lhmDLL))
				}
			}
		}
	}
	// The known-folder API, not %ProgramFiles%: the user can set that variable.
	for _, id := range []*windows.KNOWNFOLDERID{windows.FOLDERID_ProgramFiles, windows.FOLDERID_ProgramFilesX86} {
		if v, err := windows.KnownFolderPath(id, 0); err == nil {
			cands = append(cands, filepath.Join(v, "LibreHardwareMonitor", lhmDLL))
		}
	}
	for _, c := range cands {
		st, err := os.Stat(c)
		if err != nil || st.IsDir() {
			continue
		}
		if !secdir.Trusted(c) {
			if untrusted == "" {
				untrusted = c
			}
			continue
		}
		if v, ok := fileVersion(c); ok && versionLess(v, minLHM) {
			logx.Debug("sensors: skipping %s (version %d.%d.%d uses WinRing0)", c, v[0], v[1], v[2])
			if tooOld == "" {
				tooOld = c
			}
			continue
		}
		dll = c
		break
	}
	// Installs made before the protected folder existed are left where they
	// are, unused.
	if dll == "" && untrusted == "" {
		if v := os.Getenv("APPDATA"); v != "" {
			if old := filepath.Join(v, "Phosphor", "lhm", lhmDLL); isFile(old) {
				untrusted = old
			}
		}
	}
	if untrusted != "" {
		if _, dup := untrustedWarned.LoadOrStore(strings.ToLower(untrusted), true); !dup {
			logx.Warn("sensors: not using %s. Phosphor runs as administrator and now loads the sensor library only from a protected folder, which other programs can't write to. Set sensors up again: Settings, \"Download & set up sensors\"", untrusted)
		}
	}
	return dll, tooOld, untrusted
}

// untrustedWarned keeps the warning above to once per copy: findLHM runs
// every few seconds while nothing is found.
var untrustedWarned sync.Map

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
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
	if err := windows.VerQueryValue(unsafe.Pointer(&buf[0]), `\`, unsafe.Pointer(&fi), &n); err != nil || fi == nil ||
		uintptr(n) < unsafe.Sizeof(*fi) { // a short block would be read past its end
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

// Start runs the supervisor. It is outside the app's crash wrapper, so a
// panic in it is logged and it is started again, waiting longer each time.
func (l *LHM) Start(ctx context.Context) error {
	go func() {
		delay := 5 * time.Second
		for !l.supervise(ctx) {
			if !sleep(ctx, delay) {
				return
			}
			if delay < 5*time.Minute {
				delay *= 2
			}
		}
	}()
	return nil
}

// shells lists the PowerShells to try, by full path so neither PATH nor the
// current folder is searched. Windows PowerShell loads the .NET Framework
// build; PowerShell 7, if installed in Program Files, is tried for the
// .NET 8+ builds.
func shells() []string {
	out := []string{secdir.System("WindowsPowerShell", "v1.0", "powershell.exe")}
	if pf, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0); err == nil {
		if p := filepath.Join(pf, "PowerShell", "7", "pwsh.exe"); isFile(p) && secdir.Trusted(p) {
			out = append(out, p)
		}
	}
	return out
}

// psEnv is the environment for a PowerShell child: no profiler hooks, and
// modules only from PowerShell's own folder, so one planted in the user's
// Documents can't stand in for a cmdlet.
func psEnv(shell string, extra ...string) []string {
	env := append(secdir.CleanEnv(), "PSModulePath="+filepath.Join(filepath.Dir(shell), "Modules"))
	// Add-Type compiles through the temp folder and loads the result; the
	// user's own Temp can be written by any program.
	if tmp, err := secdir.Sub("tmp"); err == nil {
		env = append(env, "TEMP="+tmp, "TMP="+tmp)
	}
	return append(env, extra...)
}

// supervise keeps a sidecar running until ctx ends. It reports false if it
// stopped because of a panic.
func (l *LHM) supervise(ctx context.Context) (finished bool) {
	defer func() {
		if r := recover(); r != nil {
			logx.Error("sensors: the LibreHardwareMonitor supervisor crashed: %v\n%s", r, debug.Stack())
			l.setStatus(fmt.Sprintf("stopped: internal error: %v (restarting)", r))
		}
	}()
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		wake, paused := l.state()
		if paused {
			l.setStatus("paused while the sensor library is updated")
			select {
			case <-ctx.Done():
			case <-wake:
			}
			continue
		}
		dll, tooOld, untrusted := findLHM(l.dllHint())
		if dll == "" {
			switch {
			case tooOld != "":
				l.setStatus("the LibreHardwareMonitor copy found (" + tooOld + ") is older than 0.9.5 and uses the insecure WinRing0 driver, so Phosphor won't load it. Click \"Download & set up sensors\" in Settings")
			case untrusted != "":
				l.setStatus("sensors need to be set up again: the sensor library now lives in a protected folder, and the copy at " + untrusted + " is no longer used. Click \"Download & set up sensors\" in Settings")
			default:
				l.setStatus("LibreHardwareMonitorLib.dll not found, so temperatures, clocks and fan speeds are unavailable (see Settings)")
			}
			select {
			case <-ctx.Done():
			case <-wake:
			case <-time.After(5 * time.Second):
			}
			continue
		}
		l.mu.Lock()
		l.dll = dll
		l.mu.Unlock()
		started := time.Now()
		sh := shells()
		err := l.runOnce(ctx, wake, dll, sh[l.attempt%len(sh)])
		if ctx.Err() != nil {
			break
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
		select {
		case <-ctx.Done():
		case <-wake: // Restart or SetPaused: don't sit out the rest of the wait
			backoff = 2 * time.Second
			continue
		case <-time.After(backoff):
		}
		if backoff < time.Minute {
			backoff *= 2
		}
	}
	return true
}

func encodePS(s string) string {
	u := utf16.Encode([]rune(s))
	b := make([]byte, len(u)*2)
	for i, c := range u {
		b[2*i], b[2*i+1] = byte(c), byte(c>>8)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// sidecarArgs runs the sensor script from a readable .ps1 file in the
// protected folder. A hidden PowerShell started with -EncodedCommand is
// exactly what malware does, and Windows Defender's behaviour monitoring
// flags it; a plain -File with the script on disk is transparent and doesn't
// trip it. Falls back to the encoded form only if the file can't be written.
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

// writeSidecarScript writes lhmScript to phosphor-sensors.ps1 in the
// protected folder (only when it differs) and returns the path. The elevated
// PowerShell runs this file, so it must not sit where another program of the
// same user could rewrite it between the write and the start.
func writeSidecarScript() (string, error) {
	dir, err := secdir.Dir()
	if err != nil {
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

// runOnce runs one sidecar until it fails, ctx ends, or wake is closed
// (errKicked).
func (l *LHM) runOnce(ctx context.Context, wake chan struct{}, dll, shell string) error {
	// Register the run, unless a restart or pause arrived since the
	// supervisor last looked: SetPaused either sees this sidecar and waits
	// for it, or stops it here before it starts.
	exited := make(chan struct{})
	l.mu.Lock()
	if l.paused || l.wake != wake {
		l.mu.Unlock()
		return errKicked
	}
	l.exited = exited
	l.mu.Unlock()
	defer func() { // runs last, after the process is gone
		l.mu.Lock()
		l.ready, l.exited = false, nil
		l.mu.Unlock()
		close(exited)
	}()

	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(cctx, shell, sidecarArgs()...)
	controllers := "1"
	if l.Controllers != nil && !l.Controllers() {
		controllers = "0"
	}
	cmd.Env = psEnv(shell, "FP_LHM_DLL="+dll, "FP_LHM_CONTROLLERS="+controllers)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	// Once the process is gone, don't wait on a pipe a descendant still holds.
	cmd.WaitDelay = 3 * time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return err
	}
	var stderr limitedBuf
	cmd.Stderr = &stderr
	l.setStatus("starting (" + dll + ")")
	if err := cmd.Start(); err != nil {
		stdin.Close()
		stdout.Close()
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
			return
		case <-time.After(3 * time.Second):
		}
		cancel()
		select {
		case <-done:
		case <-time.After(cmd.WaitDelay + 2*time.Second):
			logx.Warn("sensors: the sensor helper did not exit after being killed")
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
	case <-wake:
		return errKicked
	case <-ctx.Done():
		return ctx.Err()
	}
	l.mu.Lock()
	l.ready = true
	l.mu.Unlock()
	l.setStatus("ok")
	bad := 0
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wake:
			return errKicked
		case _, ok := <-lines: // nothing was asked
			if !ok {
				return fmt.Errorf("sidecar exited: %s", cleanPSError(stderr.String()))
			}
			continue
		case <-l.reqs:
		}
		asked := time.Now()
		if _, err := io.WriteString(stdin, "\n"); err != nil {
			return err
		}
		// The answer is stored here, not by Poll: on a slow PC it arrives
		// after Poll has given up waiting, and would otherwise be lost.
		select {
		case ln, ok := <-lines:
			if !ok {
				return fmt.Errorf("sidecar exited: %s", cleanPSError(stderr.String()))
			}
			rows, err := parseRows(ln)
			if err != nil {
				// One odd line isn't worth a restart (which takes seconds).
				if bad++; bad >= badLines {
					return fmt.Errorf("bad sidecar output: %v", err)
				}
				logx.Debug("sensors: skipping an unreadable line from the sensor helper: %v", err)
				continue
			}
			bad = 0
			l.store(mapLHM(rows), time.Since(asked))
		case <-time.After(10 * time.Second):
			return fmt.Errorf("sidecar stopped answering")
		case <-wake:
			return errKicked
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (l *LHM) store(r []Reading, took time.Duration) {
	l.mu.Lock()
	l.last, l.lastAt, l.took = r, time.Now(), took
	close(l.fresh)
	l.fresh = make(chan struct{})
	l.mu.Unlock()
}

// Poll asks the sidecar for fresh values without ever blocking the hub for
// long; if it's busy or down, the previous values are reused briefly.
func (l *LHM) Poll() []Reading {
	l.mu.Lock()
	ready, fresh, slow := l.ready, l.fresh, l.took > pollWait/2
	l.mu.Unlock()
	if !ready {
		return l.cached()
	}
	select {
	case l.reqs <- struct{}{}:
	default: // one is already waiting
	}
	// A sidecar that takes long to answer isn't waited for: every tick would
	// stall. Its answers still land in l.last, one tick late.
	if !slow {
		select {
		case <-fresh:
		case <-time.After(pollWait):
		}
	}
	return l.cached()
}

func (l *LHM) cached() []Reading {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.last != nil && time.Since(l.lastAt) > staleAfter {
		l.last = nil
	}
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
