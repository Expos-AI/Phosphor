package logx

import (
	"os"
	"path/filepath"
	rdebug "runtime/debug"
	"strconv"
	"strings"
	"testing"
	"time"
)

// start points the logger at a fresh folder and puts it back afterwards.
func start(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := Init(dir, false); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		mu.Lock()
		if file != nil {
			file.Close()
		}
		file, path, written, ring = nil, "", 0, nil
		mu.Unlock()
	})
	return dir
}

func TestSanitize(t *testing.T) {
	m := buildMasks(`C:\Users\Ada`, "ADA-PC", "ada")
	for _, c := range []struct{ in, want string }{
		{`opened C:\Users\Ada\AppData\x.log`, `opened %USERPROFILE%\AppData\x.log`},
		{`c:\users\ADA\x`, `%USERPROFILE%\x`},
		{`user Ada logged in`, `user <user> logged in`},
		{`adapter radar`, `adapter radar`}, // only whole words
		{`host ada-pc is up`, `host <computer> is up`},
		{`USB\VID_0416&PID_5302\ABC123456`, `USB\VID_0416&PID_5302\<serial>`},
		{`usb\vid_0416&pid_5302\abc123456 opened`, `usb\vid_0416&pid_5302\<serial> opened`},
		{`"USB\\VID_0416&PID_5302\\ABC123456"`, `"USB\\VID_0416&PID_5302\\<serial>"`},
		{`USB\VID_0416&PID_5302&MI_01\7&2a1b3c4d&0&0001: busy`, `USB\VID_0416&PID_5302&MI_01\<serial>: busy`},
		{`HID\VID_0416&PID_5302&MI_00&Col02\8&1f2e3d&0&0001`, `HID\VID_0416&PID_5302&MI_00&Col02\<serial>`},
		{`\\?\usb#vid_0416&pid_5302#abc123456#{a5dcbf10-6530-11d2-901f-00c04fb951ed}`, `\\?\usb#vid_0416&pid_5302#<serial>#{a5dcbf10-6530-11d2-901f-00c04fb951ed}`},
		{`\\?\HID#VID_0416&PID_5302&MI_00#8&1f2e3d&0&0000#{4d1e55b2-f16f-11cf-88cb-001111000030}`, `\\?\HID#VID_0416&PID_5302&MI_00#<serial>#{4d1e55b2-f16f-11cf-88cb-001111000030}`},
		{`two: USB\VID_1E71&PID_300C\A1, USB\VID_1E71&PID_3008\B2`, `two: USB\VID_1E71&PID_300C\<serial>, USB\VID_1E71&PID_3008\<serial>`},
		{`VID_0416&PID_5302 found`, `VID_0416&PID_5302 found`},
		{`USB\VID_0416&PID_5302\<serial>`, `USB\VID_0416&PID_5302\<serial>`}, // already masked
	} {
		if got := sanitize(c.in, m); got != c.want {
			t.Errorf("sanitize(%q)\n got %q\nwant %q", c.in, got, c.want)
		}
	}
	// Short or missing names mask nothing.
	if got := sanitize("a pc of x", buildMasks("", "pc", "x")); got != "a pc of x" {
		t.Errorf("short names were masked: %q", got)
	}
	Sanitize("the real one must not panic")
}

func TestMessagesStayOnOneLine(t *testing.T) {
	dir := start(t)
	Info("request for %s", "x\r\n2026-01-01 00:00:00.000 ERROR forged\nmore\rend\n")
	b, _ := os.ReadFile(filepath.Join(dir, "phosphor.log"))
	if n := strings.Count(string(b), "\n"); n != 1 || strings.Contains(string(b), "\r") {
		t.Fatalf("log has %d lines: %q", n, b)
	}
	want := `request for x\n2026-01-01 00:00:00.000 ERROR forged\nmore\nend`
	if !strings.HasSuffix(strings.TrimSpace(string(b)), want) {
		t.Fatalf("log line %q", b)
	}
	if r := Recent(); r[len(r)-1].Msg != want {
		t.Fatalf("in-memory line %q", r[len(r)-1].Msg)
	}
}

func fill(t *testing.T) {
	t.Helper()
	line := strings.Repeat("x", 4096)
	for i := 0; i <= maxFileBytes/4096; i++ {
		Info("%s", line)
	}
}

func TestRotation(t *testing.T) {
	dir := start(t)
	p := filepath.Join(dir, "phosphor.log")
	fill(t)
	if fileSize(p+".1") < maxFileBytes {
		t.Fatalf("no rotated file (%d bytes)", fileSize(p+".1"))
	}
	Info("after")
	if b, _ := os.ReadFile(p); !strings.Contains(string(b), "after") || len(b) > maxFileBytes/2 {
		t.Fatalf("new file has %d bytes", len(b))
	}
}

func TestRotationFailureKeepsLogging(t *testing.T) {
	dir := start(t)
	p := filepath.Join(dir, "phosphor.log")
	// A non-empty folder in the way makes the rename fail.
	if err := os.MkdirAll(filepath.Join(p+".1", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	fill(t)
	Info("still here")
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), "still here") {
		t.Fatal("logging stopped after a failed rotation")
	}
	mu.Lock()
	w, wait := written, retryAt
	mu.Unlock()
	if w != int64(len(b)) {
		t.Fatalf("size counter %d, file has %d", w, len(b))
	}
	if !wait.After(time.Now()) {
		t.Fatal("no retry was scheduled")
	}
	seen := false
	for _, e := range Recent() {
		seen = seen || strings.Contains(e.Msg, "log rotation failed")
	}
	if !seen {
		t.Fatal("the failure isn't in the in-memory lines")
	}
	// Once the way is clear and the wait is over, the next write rotates.
	os.RemoveAll(p + ".1")
	mu.Lock()
	retryAt = time.Time{}
	mu.Unlock()
	Info("rotate now")
	if fileSize(p+".1") < maxFileBytes || fileSize(p) != 0 {
		t.Fatalf("not rotated on retry: %d / %d", fileSize(p), fileSize(p+".1"))
	}
}

func TestReopenAfterFailure(t *testing.T) {
	dir := start(t)
	// As after a failed reopen: no file, and a path that can't be opened yet.
	mu.Lock()
	file.Close()
	file = nil
	path = filepath.Join(dir, "gone", "phosphor.log")
	mu.Unlock()
	Info("lost")
	mu.Lock()
	f, wait := file, retryAt
	mu.Unlock()
	if f != nil || !wait.After(time.Now()) {
		t.Fatal("expected no file and a scheduled retry")
	}
	os.MkdirAll(filepath.Join(dir, "gone"), 0o755)
	Info("too early") // within the wait: no attempt
	if fileSize(filepath.Join(dir, "gone", "phosphor.log")) != 0 {
		t.Fatal("reopened before the wait was over")
	}
	mu.Lock()
	retryAt = time.Time{}
	mu.Unlock()
	Info("back")
	b, _ := os.ReadFile(filepath.Join(dir, "gone", "phosphor.log"))
	if !strings.Contains(string(b), "back") {
		t.Fatalf("file logging didn't resume: %q", b)
	}
}

func TestCrashLogTrimmed(t *testing.T) {
	dir := start(t)
	p := filepath.Join(dir, "crash.log")
	t.Cleanup(func() { rdebug.SetCrashOutput(nil, rdebug.CrashOptions{}) }) // lets go of the file
	old := strings.Repeat(strings.Repeat("a", 99)+"\n", crashMaxBytes/100+10)
	os.WriteFile(p, []byte(old+"last line\n"), 0o644)
	if crashed, _ := CrashSetup(); crashed {
		t.Fatal("no marker, so no crash to report")
	}
	b, _ := os.ReadFile(p)
	if len(b) > crashKeepBytes || !strings.HasSuffix(string(b), "last line\n") || !strings.HasPrefix(string(b), "aaa") {
		t.Fatalf("crash.log has %d bytes after trimming", len(b))
	}
	if m, _ := os.ReadFile(filepath.Join(dir, "running.marker")); string(m) != strconv.Itoa(len(b)) {
		t.Fatalf("marker %q, crash.log has %d bytes", m, len(b))
	}
	CleanExit()
}
