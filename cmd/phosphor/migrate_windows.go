//go:build windows

package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"github.com/Expos-AI/phosphor/internal/app"
	"github.com/Expos-AI/phosphor/internal/logx"
	"github.com/Expos-AI/phosphor/internal/lowpriv"
)

// The app used to be called FrostPanel. These carry an existing install over
// so a user who swaps the exe keeps their settings, themes and
// Start-with-Windows task.

const legacyName = "FrostPanel"

// stopLegacyInstance closes a still-running FrostPanel.exe, which would
// otherwise fight Phosphor for the panel and keep its files locked.
func stopLegacyInstance() {
	for pid, n := range processes() {
		if !strings.EqualFold(n, legacyName+".exe") || !inThisSession(pid) {
			continue
		}
		if h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, pid); err == nil {
			_ = windows.TerminateProcess(h, 0)
			_, _ = windows.WaitForSingleObject(h, 3000)
			windows.CloseHandle(h)
		}
	}
}

// migrateDataDir moves %APPDATA%\FrostPanel to %APPDATA%\Phosphor the first
// time Phosphor runs and reports whether it did. When that fails nothing is
// left half-copied: the user chooses between another try and a fresh start
// (which leaves the old folder alone).
//
// Both folders are in %APPDATA%, which the user (and any program they run)
// can change, so the file work is done with the user's rights.
func migrateDataDir(dataDir string) (bool, error) {
	old := filepath.Join(filepath.Dir(dataDir), legacyName)
	todo := false
	if err := lowpriv.AsUser(func() error {
		_, err := os.Lstat(dataDir)
		st, oerr := os.Lstat(old)
		todo = os.IsNotExist(err) && oerr == nil && st.IsDir()
		return nil
	}); err != nil || !todo {
		return false, nil
	}
	for {
		stopLegacyInstance()
		time.Sleep(300 * time.Millisecond)
		err := lowpriv.AsUser(func() error {
			if os.Rename(old, dataDir) == nil {
				return nil
			}
			// Something still holds a file: copy instead and leave the old folder.
			err := copyTree(old, dataDir)
			if err != nil {
				// A partial copy would pass for a finished one at the next start.
				_ = os.RemoveAll(dataDir)
			}
			return err
		})
		if err == nil {
			return true, nil
		}
		if !askYesNo("Phosphor", "Your FrostPanel settings and themes couldn't be carried over:\n\n"+err.Error()+
			"\n\nTry again? No starts Phosphor with fresh settings; the FrostPanel folder stays where it is ("+old+").") {
			return false, err
		}
	}
}

// copyTree stops at the first error. The sensor library (lhm) is left
// behind: it is only loaded from the protected folder now, where setup puts
// a fresh copy.
func copyTree(src, dst string) error {
	return filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			// Not the sensor library (only loaded from the protected folder
			// now), nor the browser profile and logs, which the old program
			// may still hold open and nobody needs.
			if strings.EqualFold(rel, "lhm") || strings.EqualFold(rel, "webview") || strings.EqualFold(rel, "logs") {
				return filepath.SkipDir
			}
			return os.MkdirAll(target, 0o755)
		}
		return copyFile(p, target)
	})
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

// migrateSettings fixes paths that still point into the old folder and moves
// the Start-with-Windows task to the new name.
func migrateSettings(a *app.App, plat winPlatform) {
	oldSeg := `\` + legacyName + `\`
	if c := a.Config(); strings.Contains(c.LHMPath, oldSeg) {
		_, _ = a.UpdateConfig(func(c *app.Config) {
			c.LHMPath = strings.Replace(c.LHMPath, oldSeg, `\Phosphor\`, 1)
		})
	}
	if _, err := schtasks("/Query", "/TN", legacyName); err == nil {
		logx.Info("migrating the Start-with-Windows task from %s to Phosphor", legacyName)
		_, _ = schtasks("/Delete", "/TN", legacyName, "/F")
		if err := plat.SetAutostart(true); err != nil {
			logx.Warn("autostart migration: %v", err)
		}
	}
}
