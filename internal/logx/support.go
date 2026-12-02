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

	size := fileSize(crashPath)
	if b, err := os.ReadFile(markerPath); err == nil {
		if was, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); err == nil && size > was {
			crashed, trace = true, lastTrace(crashPath, was)
		}
	}
	if f, err := os.OpenFile(crashPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		_ = rdebug.SetCrashOutput(f, rdebug.CrashOptions{})
		f.Close() // SetCrashOutput keeps its own duplicate
	}
	_ = os.WriteFile(markerPath, []byte(strconv.FormatInt(fileSize(crashPath), 10)), 0o644)
	return crashed, trace
}

// CleanExit removes the run marker.
func CleanExit() {
	if markerPath != "" {
		_ = os.Remove(markerPath)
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
	f, err := os.Open(p)
	if err != nil {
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

var userRe *regexp.Regexp

// Sanitize removes the Windows user name and profile path from log text so
// it can be shared.
func Sanitize(s string) string {
	if home, err := os.UserHomeDir(); err == nil && len(home) > 3 {
		s = replaceFold(s, home, "%USERPROFILE%")
	}
	if userRe == nil {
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
		if len(name) >= 2 {
			userRe = regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(name) + `\b`)
		} else {
			userRe = regexp.MustCompile(`$^`)
		}
	}
	return userRe.ReplaceAllString(s, "<user>")
}

func replaceFold(s, old, repl string) string {
	re := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(old))
	return re.ReplaceAllLiteralString(s, repl)
}
