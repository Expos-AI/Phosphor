//go:build windows

package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/windows"

	"github.com/Expos-AI/phosphor/internal/logx"
	"github.com/Expos-AI/phosphor/internal/secdir"
)

// Phosphor runs as administrator, so nothing it executes, loads or trusts may
// come from a place a program without elevation can write: %APPDATA%, %TEMP%,
// the exe's own folder, the user's environment. The helpers here keep to
// that.

// crashTray is the icon safeGo removes before a crash.
var crashTray atomic.Pointer[Tray]

// safeGo runs f on its own goroutine. A panic there would kill the process:
// remove the tray icon first so no ghost icon is left, then let it crash
// (the trace goes to crash.log and the next start offers to report it).
func safeGo(name string, f func()) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				logx.Error("%s crashed: %v\n%s", name, r, debug.Stack())
				if t := crashTray.Load(); t != nil {
					t.RemoveIcon()
				}
				panic(r)
			}
		}()
		f()
	}()
}

// roamingDir is %APPDATA%, asked from the shell: a process started by the
// logon task inherits HKCU\Environment, which any program can edit.
var roamingDir = sync.OnceValues(func() (string, error) {
	return windows.KnownFolderPath(windows.FOLDERID_RoamingAppData, 0)
})

// fontDirs are the system's fonts and the ones installed for this user only.
func fontDirs() []string {
	var dirs []string
	if d, err := windows.KnownFolderPath(windows.FOLDERID_Fonts, 0); err == nil {
		dirs = append(dirs, d)
	}
	if d, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0); err == nil {
		dirs = append(dirs, filepath.Join(d, `Microsoft\Windows\Fonts`))
	}
	return dirs
}

// uiURLFile is where an instance leaves its address and token for a second
// launch (suffix is "" or "-VVVV-PPPP"). It is in the protected folder: the
// token is all that stands between a program without elevation and the UI of
// an elevated process.
func uiURLFile(suffix string) (string, error) {
	d, err := secdir.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "ui"+suffix+".url"), nil
}

// writeUIURL returns the file it wrote, or "" (logged) when it couldn't; a
// second launch then says Phosphor isn't answering.
func writeUIURL(suffix, addr string) string {
	f, err := uiURLFile(suffix)
	if err == nil {
		err = os.WriteFile(f, []byte(addr), 0o600)
	}
	if err != nil {
		logx.Warn("couldn't save the window's address, so starting Phosphor again won't bring this window up: %v", err)
		return ""
	}
	return f
}

// showRunning asks the instance that is already running to show its window.
func showRunning(suffix string) error {
	f, err := uiURLFile(suffix)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(f)
	if err != nil {
		return err
	}
	u, err := url.Parse(strings.TrimSpace(string(b)))
	if err != nil {
		return err
	}
	// Only ever a request to this PC, whatever the file says.
	if u.Scheme != "http" || u.User != nil || u.Port() == "" || u.Host != "127.0.0.1:"+u.Port() {
		return fmt.Errorf("%s doesn't hold a local address", f)
	}
	show := url.URL{Scheme: "http", Host: u.Host, Path: "/api/show", RawQuery: url.Values{"t": {u.Query().Get("t")}}.Encode()}
	c := http.Client{
		Timeout:       3 * time.Second, // the first instance may be busy or hung
		Transport:     &http.Transport{Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := c.Get(show.String())
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New("it answered " + resp.Status)
	}
	return nil
}

// plantedLoader returns the path of a WebView2Loader.dll that the WebView2
// binding would load instead of its built-in copy (it asks for the DLL by
// name, and Windows looks next to the exe, in the current folder and on PATH)
// from a folder that isn't protected. "" when there is none.
func plantedLoader() string {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return ""
	}
	var dirs []string
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Dir(exe))
	}
	if wd, err := os.Getwd(); err == nil {
		dirs = append(dirs, wd)
	}
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		if d != "" {
			dirs = append(dirs, d)
		}
	}
	for _, d := range dirs {
		p := filepath.Join(d, "WebView2Loader.dll")
		if _, err := os.Stat(p); err == nil && !secdir.Trusted(p) {
			return p
		}
	}
	return ""
}
