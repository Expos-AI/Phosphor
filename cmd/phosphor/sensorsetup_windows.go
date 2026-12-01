//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows/registry"

	"github.com/Expos-AI/phosphor/internal/lhmget"
	"github.com/Expos-AI/phosphor/internal/logx"
)

// sensorSetup downloads LibreHardwareMonitor and the PawnIO driver from their
// official GitHub releases when the user clicks the button. This is the only
// network access Phosphor ever makes, and only on request.
type sensorSetup struct {
	dir       string // %APPDATA%\Phosphor\lhm
	setLHMDir func(string)
	restart   func()     // restart the sensor sidecar so it sees the driver/library
	pause     func(bool) // stop the sidecar so its DLLs can be replaced

	mu sync.Mutex
	st setupStatus
}

type setupStatus struct {
	Running  bool    `json:"running"`
	Step     string  `json:"step"`
	Progress float64 `json:"progress"` // 0..1 for the current download, -1 unknown
	Error    string  `json:"error"`
	Done     bool    `json:"done"`
	PawnIO   bool    `json:"pawnio"`
}

type ghRelease struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
		Size int64  `json:"size"`
	} `json:"assets"`
}

var httpClient = &http.Client{Timeout: 10 * time.Minute}

func pawnIOInstalled() bool {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Services\PawnIO`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	k.Close()
	return true
}

func (s *sensorSetup) SensorSetupStatus() any {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.st
	st.PawnIO = pawnIOInstalled()
	return st
}

func (s *sensorSetup) set(f func(*setupStatus)) {
	s.mu.Lock()
	f(&s.st)
	s.mu.Unlock()
}

func (s *sensorSetup) StartSensorSetup() error {
	s.mu.Lock()
	if s.st.Running {
		s.mu.Unlock()
		return errors.New("setup is already running")
	}
	s.st = setupStatus{Running: true, Step: "Starting…", Progress: -1}
	s.mu.Unlock()
	go func() {
		err := s.run()
		s.set(func(st *setupStatus) {
			st.Running = false
			if err != nil {
				st.Error = err.Error()
				st.Step = "Failed"
				logx.Warn("sensor setup failed: %v", err)
			} else {
				st.Done = true
				st.Step = "Done: sensors will appear in a few seconds"
				logx.Info("sensor setup finished")
			}
		})
		if s.restart != nil {
			s.restart()
		}
	}()
	return nil
}

func (s *sensorSetup) run() error {
	// The library comes from NuGet: its package still carries the .NET
	// Framework build that Windows PowerShell loads (GitHub releases ship
	// only .NET 10 since v0.9.6).
	s.set(func(st *setupStatus) { st.Step = "Finding the latest LibreHardwareMonitor library…" })
	if s.pause != nil { // the running sidecar holds the DLLs open
		s.pause(true)
		defer s.pause(false)
		time.Sleep(1500 * time.Millisecond)
	}
	fetch := func(u string) ([]byte, error) { return s.fetch(u) }
	res, err := lhmget.Install(fetch, "LibreHardwareMonitorLib", "", s.dir, func(step string) {
		s.set(func(st *setupStatus) { st.Step = step; st.Progress = -1 })
	})
	if err != nil {
		return fmt.Errorf("couldn't download LibreHardwareMonitor from NuGet: %w", err)
	}
	logx.Info("sensor setup: LibreHardwareMonitorLib %s installed (%s)", res.Version, strings.Join(res.Packages, ", "))
	s.setLHMDir(res.Dir)

	if pawnIOInstalled() {
		return nil
	}
	s.set(func(st *setupStatus) { st.Step = "Finding the PawnIO driver (needed for CPU temperatures)…" })
	prel, err := latestRelease("namazso/PawnIO.Setup")
	if err != nil {
		return fmt.Errorf("LibreHardwareMonitor installed, but the PawnIO driver lookup failed: %w", err)
	}
	var exe string
	for _, a := range prel.Assets {
		if strings.HasSuffix(strings.ToLower(a.Name), ".exe") {
			exe = a.URL
			break
		}
	}
	if exe == "" {
		return fmt.Errorf("LibreHardwareMonitor installed, but no PawnIO installer was found")
	}
	ptmp := filepath.Join(os.TempDir(), "PawnIO_setup.exe")
	defer os.Remove(ptmp)
	if err := s.download(exe, ptmp, "Downloading PawnIO "+prel.TagName); err != nil {
		return err
	}
	s.set(func(st *setupStatus) {
		st.Step = "Installing PawnIO: follow the installer window that just opened"
		st.Progress = -1
	})
	cmd := exec.Command(ptmp)
	if err := cmd.Run(); err != nil && !pawnIOInstalled() {
		return fmt.Errorf("the PawnIO installer didn't finish (%v); CPU temperatures need it", err)
	}
	return nil
}

// fetch GETs a URL from a trusted host into memory.
func (s *sensorSetup) fetch(u string) ([]byte, error) {
	if !trustedHost(u) {
		return nil, fmt.Errorf("refusing to download from %s", u)
	}
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	req.Header.Set("User-Agent", "Phosphor")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("%s: %s", u, resp.Status)
	}
	if !trustedHost(resp.Request.URL.String()) {
		return nil, fmt.Errorf("redirected to an unexpected host")
	}
	return io.ReadAll(io.LimitReader(resp.Body, 128<<20))
}

func latestRelease(repo string) (*ghRelease, error) {
	req, _ := http.NewRequest(http.MethodGet, "https://api.github.com/repos/"+repo+"/releases/latest", nil)
	req.Header.Set("User-Agent", "Phosphor")
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("can't reach GitHub: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("GitHub answered %s for %s", resp.Status, repo)
	}
	var r ghRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&r); err != nil {
		return nil, err
	}
	return &r, nil
}

func trustedHost(u string) bool {
	p, err := url.Parse(u)
	if err != nil || p.Scheme != "https" {
		return false
	}
	h := strings.ToLower(p.Hostname())
	return h == "github.com" || strings.HasSuffix(h, ".github.com") || strings.HasSuffix(h, ".githubusercontent.com") ||
		h == "api.nuget.org" || strings.HasSuffix(h, ".nuget.org")
}

func (s *sensorSetup) download(link, dst, label string) error {
	if !trustedHost(link) {
		return fmt.Errorf("refusing to download from %s", link)
	}
	req, _ := http.NewRequest(http.MethodGet, link, nil)
	req.Header.Set("User-Agent", "Phosphor")
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("download failed: %s", resp.Status)
	}
	if !trustedHost(resp.Request.URL.String()) {
		return fmt.Errorf("download was redirected to an unexpected host")
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	total := resp.ContentLength
	var done int64
	buf := make([]byte, 64<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, err := f.Write(buf[:n]); err != nil {
				return err
			}
			done += int64(n)
			s.set(func(st *setupStatus) {
				st.Step = label
				if total > 0 {
					st.Progress = float64(done) / float64(total)
				} else {
					st.Progress = -1
				}
			})
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	return nil
}
