// Package logx is a small logger that writes to a size-capped file and keeps
// the most recent lines in memory so the UI can show them.
package logx

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	maxFileBytes = 2 << 20 // rotate at 2 MB, keep one previous file
	ringSize     = 400
)

type Entry struct {
	Time  time.Time `json:"time"`
	Level string    `json:"level"`
	Msg   string    `json:"msg"`
}

var (
	mu      sync.Mutex
	file    *os.File
	path    string
	written int64
	ring    []Entry
	debug   bool
)

// Init opens (or creates) the log file in dir.
func Init(dir string, verbose bool) error {
	mu.Lock()
	defer mu.Unlock()
	debug = verbose
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	path = filepath.Join(dir, "phosphor.log")
	return openLocked()
}

func openLocked() error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	st, _ := f.Stat()
	if st != nil {
		written = st.Size()
	}
	file = f
	return nil
}

// Path returns the current log file path ("" before Init).
func Path() string { mu.Lock(); defer mu.Unlock(); return path }

func write(level, format string, args ...any) {
	e := Entry{Time: time.Now(), Level: level, Msg: fmt.Sprintf(format, args...)}
	line := fmt.Sprintf("%s %-5s %s\n", e.Time.Format("2006-01-02 15:04:05.000"), level, e.Msg)
	mu.Lock()
	defer mu.Unlock()
	ring = append(ring, e)
	if len(ring) > ringSize {
		ring = ring[len(ring)-ringSize:]
	}
	if file == nil {
		fmt.Fprint(os.Stderr, line)
		return
	}
	n, _ := file.WriteString(line)
	written += int64(n)
	if written > maxFileBytes {
		file.Close()
		_ = os.Rename(path, path+".1")
		_ = openLocked()
		written = 0
	}
}

func Debug(format string, args ...any) {
	if debug {
		write("DEBUG", format, args...)
	}
}
func Info(format string, args ...any)  { write("INFO", format, args...) }
func Warn(format string, args ...any)  { write("WARN", format, args...) }
func Error(format string, args ...any) { write("ERROR", format, args...) }

// Recent returns a copy of the in-memory log lines, oldest first.
func Recent() []Entry {
	mu.Lock()
	defer mu.Unlock()
	out := make([]Entry, len(ring))
	copy(out, ring)
	return out
}
