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
)

// The app used to be called FrostPanel. These carry an existing install over
// so a user who swaps the exe keeps their settings, themes, sensor library
// and Start-with-Windows task.

const legacyName = "FrostPanel"

// stopLegacyInstance closes a still-running FrostPanel.exe, which would
// otherwise fight Phosphor for the panel and keep its files locked.
func stopLegacyInstance() {
	for pid, n := range processes() {
		if !strings.EqualFold(n, legacyName+".exe") {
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
// time Phosphor runs. Returns true if anything was migrated.
func migrateDataDir(dataDir string) bool {
	if _, err := os.Stat(dataDir); err == nil {
		return false
	}
	old := filepath.Join(filepath.Dir(dataDir), legacyName)
	if st, err := os.Stat(old); err != nil || !st.IsDir() {
		return false
	}
	stopLegacyInstance()
	time.Sleep(300 * time.Millisecond)
	if err := os.Rename(old, dataDir); err == nil {
		return true
	}
	// Something still holds a file: copy instead and leave the old folder.
	_ = copyTree(old, dataDir)
	return true
}

func copyTree(src, dst string) error {
	return filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		in, err := os.Open(p)
		if err != nil {
			return nil
		}
		defer in.Close()
		out, err := os.Create(target)
		if err != nil {
			return nil
		}
		defer out.Close()
		_, _ = io.Copy(out, in)
		return nil
	})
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
