package logx

import (
	"bytes"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	rdebug "runtime/debug"
	"strconv"
	"strings"
	"sync"

	"github.com/Expos-AI/phosphor/internal/lowpriv"
)

// Crash capture. Phosphor has no console window, so a Go panic would vanish.
// CrashSetup sends fatal panic traces to logs/crash.log, and a marker file
// remembers the crash log's size at start: if it grew by the next launch,
// the previous run crashed (a normal Windows shutdown doesn't count).

var crashPath, markerPath string

// CrashSetup must be called after Init. It reports whether the previous run
// crashed, with the trace it left.
func CrashSetup() (crashed bool, trace string) {
	mu.Lock()
	dir := filepath.Dir(path)
	mu.Unlock()
	if dir == "." || dir == "" {
		return false, ""
	}
	crashPath = filepath.Join(dir, "crash.log")
	markerPath = filepath.Join(dir, "running.marker")
	// The logs folder is the user's to change: see openLocked.
	if err := lowpriv.AsUser(func() error { crashed, trace = crashSetup(); return nil }); err != nil {
		Warn("crash log: %v", err)
	}
	return crashed, trace
}

func crashSetup() (crashed bool, trace string) {
	size := fileSize(crashPath)
	if b, err := os.ReadFile(markerPath); err == nil {
		if was, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); err == nil && size > was {
			crashed, trace = true, lastTrace(crashPath, was)
		}
	}
	// After the trace was read and before the marker records the size.
	if size > crashMaxBytes {
		if err := keepTail(crashPath, crashKeepBytes); err != nil {
			Warn("crash log: could not trim %s: %v", crashPath, err)
		}
	}
	// Said out loud when it fails: otherwise a later crash leaves no trace
	// and nobody knows why.
	if f, err := os.OpenFile(crashPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err != nil {
		Warn("crash log: could not open %s, so a crash won't be recorded: %v", crashPath, err)
	} else {
		if err := rdebug.SetCrashOutput(f, rdebug.CrashOptions{}); err != nil {
			Warn("crash log: could not be set up, so a crash won't be recorded: %v", err)
		}
		f.Close() // SetCrashOutput keeps its own duplicate
	}
	if err := os.WriteFile(markerPath, []byte(strconv.FormatInt(fileSize(crashPath), 10)), 0o644); err != nil {
		Warn("crash log: could not write %s, so a crash won't be noticed at the next start: %v", markerPath, err)
	}
	return crashed, trace
}

const (
	crashMaxBytes  = 1 << 20   // trim crash.log at start once it is larger than this
	crashKeepBytes = 256 << 10 // down to its most recent part
)

// keepTail cuts a file down to its last n bytes, starting at a line.
func keepTail(p string, n int64) error {
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err == nil && st.Size() > n {
		_, err = f.Seek(st.Size()-n, io.SeekStart)
	}
	var b []byte
	if err == nil {
		b, err = io.ReadAll(f)
	}
	f.Close()
	if err != nil {
		return err
	}
	if i := bytes.IndexByte(b, '\n'); i >= 0 {
		b = b[i+1:]
	}
	return os.WriteFile(p, b, 0o644)
}

// CleanExit removes the run marker.
func CleanExit() {
	if markerPath != "" {
		_ = lowpriv.AsUser(func() error { return os.Remove(markerPath) })
	}
}

func fileSize(p string) int64 {
	if st, err := os.Stat(p); err == nil {
		return st.Size()
	}
	return 0
}

// lastTrace returns what was appended to the crash log after offset,
// trimmed to the useful top of the trace.
func lastTrace(p string, offset int64) string {
	f, err := os.Open(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return ""
	}
	b, _ := io.ReadAll(io.LimitReader(f, 64<<10))
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) > 40 {
		lines = lines[:40]
	}
	return Sanitize(strings.Join(lines, "\n"))
}

// Tail returns the last n lines of the log file.
func Tail(n int) []string {
	mu.Lock()
	p := path
	mu.Unlock()
	var f *os.File
	if lowpriv.AsUser(func() (err error) { f, err = os.Open(p); return err }) != nil {
		return nil
	}
	defer f.Close()
	st, _ := f.Stat()
	const max = 512 << 10
	start := int64(0)
	if st != nil && st.Size() > max {
		start = st.Size() - max
	}
	_, _ = f.Seek(start, io.SeekStart)
	b, _ := io.ReadAll(f)
	b = bytes.TrimRight(b, "\n")
	lines := strings.Split(string(b), "\n")
	if start > 0 && len(lines) > 0 {
		lines = lines[1:] // first line is probably cut
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

// mask is one replacement Sanitize makes.
type mask struct {
	re   *regexp.Regexp
	repl string
}

// A USB serial number identifies one physical device. It is the last part
// of a device instance id (USB\VID_0416&PID_5302\SERIAL) and the part after
// the ids in an interface path (\\?\usb#vid_0416&pid_5302#serial#{guid},
// \\?\hid#vid_0416&pid_5302&mi_00#serial#{guid}). VID, PID, the interface
// number and the GUID say only what kind of device it is and are kept.
var (
	instanceIDRe = regexp.MustCompile(`(?i)\b((?:USB|HID)\\+VID_[0-9A-F]{4}&PID_[0-9A-F]{4}(?:&[0-9A-Z_]+)*\\+)[^\\\s"'#:,;)\]]+`)
	devPathRe    = regexp.MustCompile(`(?i)\b((?:usb|hid)#vid_[0-9a-f]{4}&pid_[0-9a-f]{4}(?:&[0-9a-z_]+)*#)[^#\\\s"',;)\]]+`)
)

// buildMasks lists what Sanitize hides: the profile folder, USB serial
// numbers, the computer's name and the user's.
func buildMasks(home, host, name string) []mask {
	var m []mask
	if len(home) > 3 {
		m = append(m, mask{regexp.MustCompile(`(?i)` + regexp.QuoteMeta(home)), "%USERPROFILE%"})
	}
	m = append(m, mask{instanceIDRe, "${1}<serial>"}, mask{devPathRe, "${1}<serial>"})
	// The computer name before the user name: it often contains it.
	// Not a short or everyday name: a PC called "USB" or "Screen" would
	// blank that word out of every line.
	if len(host) >= 4 && !commonWord[strings.ToLower(host)] {
		m = append(m, mask{regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(host) + `\b`), "<computer>"})
	}
	if len(name) >= 2 {
		m = append(m, mask{regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(name) + `\b`), "<user>"})
	}
	return m
}

// Built once: Sanitize is called from concurrent HTTP handlers.
var commonWord = map[string]bool{"user": true, "admin": true, "screen": true, "panel": true, "phosphor": true,
	"windows": true, "desktop": true, "device": true, "theme": true, "sensor": true, "error": true}

var masks = sync.OnceValue(func() []mask {
	home, _ := os.UserHomeDir()
	host, _ := os.Hostname()
	if host == "" {
		host = os.Getenv("COMPUTERNAME")
	}
	name := ""
	if u, err := user.Current(); err == nil {
		name = u.Username
		if i := strings.LastIndexAny(name, `\/`); i >= 0 {
			name = name[i+1:]
		}
	}
	if name == "" {
		name = os.Getenv("USERNAME")
	}
	return buildMasks(home, host, name)
})

// Sanitize removes the Windows user name, the profile path, the computer
// name and USB serial numbers from log text so it can be shared.
func Sanitize(s string) string { return sanitize(s, masks()) }

func sanitize(s string, masks []mask) string {
	for _, m := range masks {
		s = m.re.ReplaceAllString(s, m.repl)
	}
	return s
}
