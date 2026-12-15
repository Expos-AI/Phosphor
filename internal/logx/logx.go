// Package logx is a small logger that writes to a size-capped file and keeps
// the most recent lines in memory so the UI can show them.
package logx

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Expos-AI/phosphor/internal/lowpriv"
)

const (
	maxFileBytes = 2 << 20 // rotate at 2 MB, keep one previous file
	hardMaxBytes = 8 << 20 // if rotating keeps failing, start the file over at this size
	ringSize     = 400
	retryEvery   = 30 * time.Second // between attempts to rotate or reopen after a failure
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
	retryAt time.Time // no rotation or reopen attempt before this
)

// Init opens (or creates) the log file in dir.
func Init(dir string, verbose bool) error {
	mu.Lock()
	defer mu.Unlock()
	debug = verbose
	retryAt = time.Time{}
	if err := lowpriv.AsUser(func() error { return os.MkdirAll(dir, 0o755) }); err != nil {
		return err
	}
	path = filepath.Join(dir, "phosphor.log")
	return openLocked()
}

// The log lives in a folder the user can change, so it is opened, rotated
// and emptied with the user's rights: a link planted in its place must not
// make Phosphor append to, move or empty a file of someone's choosing.
func openLocked() error {
	var f *os.File
	err := lowpriv.AsUser(func() (err error) {
		f, err = os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		return err
	})
	if err != nil {
		return err
	}
	written = 0
	if st, _ := f.Stat(); st != nil {
		written = st.Size()
	}
	file = f
	return nil
}

// Path returns the current log file path ("" before Init).
func Path() string { mu.Lock(); defer mu.Unlock(); return path }

// oneLine keeps a message on one line of the log. Messages carry text from
// outside (request values, ffmpeg's output); a line break in one would let
// it write what looks like further log lines.
var oneLine = strings.NewReplacer("\r\n", `\n`, "\n", `\n`, "\r", `\n`)

func write(level, format string, args ...any) {
	e := Entry{Time: time.Now(), Level: level, Msg: oneLine.Replace(strings.TrimRight(fmt.Sprintf(format, args...), "\r\n"))}
	line := fmt.Sprintf("%s %-5s %s\n", e.Time.Format("2006-01-02 15:04:05.000"), level, e.Msg)
	mu.Lock()
	defer mu.Unlock()
	keepLocked(e)
	if file == nil && path != "" && e.Time.After(retryAt) {
		// The file couldn't be opened earlier: try again now and then.
		if err := openLocked(); err != nil {
			retryAt = e.Time.Add(retryEvery)
		} else {
			keepLocked(Entry{Time: e.Time, Level: "INFO", Msg: "log file is being written again"})
		}
	}
	if file == nil {
		fmt.Fprint(os.Stderr, line)
		return
	}
	n, _ := file.WriteString(line)
	written += int64(n)
	if written > maxFileBytes && e.Time.After(retryAt) {
		rotateLocked(e.Time)
	}
}

// keepLocked adds an entry to the in-memory lines the Activity log shows.
func keepLocked(e Entry) {
	ring = append(ring, e)
	if len(ring) > ringSize {
		ring = ring[len(ring)-ringSize:]
	}
}

// rotateLocked moves the full log to .1 and starts a new one. Failures go to
// the in-memory lines only, since the file is what failed.
func rotateLocked(now time.Time) {
	file.Close() // Windows won't rename an open file
	file = nil
	if err := lowpriv.AsUser(func() error { return os.Rename(path, path+".1") }); err != nil {
		// Typically the .1 file is open in another program. Keep appending
		// to this one and try again later; past the hard limit, start it over
		// rather than let it grow without end.
		retryAt = now.Add(retryEvery)
		keepLocked(Entry{Time: now, Level: "WARN", Msg: "log rotation failed, will retry: " + err.Error()})
		if written > hardMaxBytes {
			if err := lowpriv.AsUser(func() error { return os.Truncate(path, 0) }); err != nil {
				keepLocked(Entry{Time: now, Level: "WARN", Msg: "the log file could not be emptied: " + err.Error()})
			}
		}
	}
	if err := openLocked(); err != nil {
		retryAt = now.Add(retryEvery)
		keepLocked(Entry{Time: now, Level: "ERROR", Msg: "the log file could not be reopened, so nothing is written to it for now: " + err.Error()})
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
