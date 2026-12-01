// Package lhmget installs LibreHardwareMonitorLib and its dependencies from
// NuGet, picking the .NET Framework build that Windows PowerShell can load.
//
// GitHub releases of LibreHardwareMonitor ship only a .NET 10 build since
// v0.9.6, but the NuGet package still carries net472 binaries.
package lhmget

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const Feed = "https://api.nuget.org/v3-flatcontainer/"

// Fetch downloads a URL; injected so tests can run offline.
type Fetch func(url string) ([]byte, error)

// libPrefs is the order lib/ folders are tried for .NET Framework 4.8.
var libPrefs = []string{"net48", "net472", "net471", "net47", "net462", "net461", "net46", "net452", "net451", "net45", "netstandard2.0", "netstandard1.6", "netstandard1.3", "netstandard1.1", "netstandard1.0", "net40", "net35"}

type nuspec struct {
	Metadata struct {
		ID           string `xml:"id"`
		Version      string `xml:"version"`
		Dependencies struct {
			Groups []struct {
				TFM  string `xml:"targetFramework,attr"`
				Deps []dep  `xml:"dependency"`
			} `xml:"group"`
			Flat []dep `xml:"dependency"`
		} `xml:"dependencies"`
	} `xml:"metadata"`
}

type dep struct {
	ID      string `xml:"id,attr"`
	Version string `xml:"version,attr"`
	Exclude string `xml:"exclude,attr"`
}

// normTFM turns ".NETFramework4.7.2" / "net472" / ".NETStandard2.0" into the
// short folder form ("net472", "netstandard2.0").
func normTFM(t string) string {
	t = strings.ToLower(strings.TrimSpace(t))
	switch {
	case strings.HasPrefix(t, ".netframework"):
		return "net" + strings.ReplaceAll(strings.TrimPrefix(t, ".netframework"), ".", "")
	case strings.HasPrefix(t, ".netstandard"):
		return "netstandard" + strings.TrimPrefix(t, ".netstandard")
	}
	return t
}

func rank(tfm string) int {
	n := normTFM(tfm)
	for i, p := range libPrefs {
		if p == n {
			return i
		}
	}
	return -1
}

// minVersion extracts the lower bound of a NuGet version range.
func minVersion(r string) string {
	r = strings.TrimSpace(r)
	r = strings.TrimLeft(r, "[(")
	if i := strings.IndexAny(r, ",])"); i >= 0 {
		r = r[:i]
	}
	return NormalizeVersion(strings.TrimSpace(r))
}

// NormalizeVersion applies NuGet's normalisation (lower-case, drop a 4th
// ".0" part, drop build metadata) used in flat-container URLs.
func NormalizeVersion(v string) string {
	v = strings.ToLower(v)
	if i := strings.IndexByte(v, '+'); i >= 0 {
		v = v[:i]
	}
	core, pre := v, ""
	if i := strings.IndexByte(v, '-'); i >= 0 {
		core, pre = v[:i], v[i:]
	}
	parts := strings.Split(core, ".")
	for len(parts) < 3 {
		parts = append(parts, "0")
	}
	if len(parts) == 4 && parts[3] == "0" {
		parts = parts[:3]
	}
	for i, p := range parts {
		if n, err := strconv.Atoi(p); err == nil {
			parts[i] = strconv.Itoa(n)
		}
	}
	return strings.Join(parts, ".") + pre
}

var preRe = regexp.MustCompile(`-`)

// LatestStable returns the newest non-prerelease version of id.
func LatestStable(fetch Fetch, id string) (string, error) {
	b, err := fetch(Feed + strings.ToLower(id) + "/index.json")
	if err != nil {
		return "", err
	}
	var idx struct {
		Versions []string `json:"versions"`
	}
	if err := json.Unmarshal(b, &idx); err != nil {
		return "", err
	}
	for i := len(idx.Versions) - 1; i >= 0; i-- {
		if !preRe.MatchString(idx.Versions[i]) {
			return idx.Versions[i], nil
		}
	}
	return "", fmt.Errorf("no stable version of %s", id)
}

// Result describes what was installed.
type Result struct {
	Dir      string
	Version  string
	Packages []string
}

// Install downloads id@version (or the latest stable) plus its .NET Framework
// dependency tree and copies every managed DLL into dir (flat).
func Install(fetch Fetch, id, version, dir string, progress func(string)) (*Result, error) {
	if version == "" {
		v, err := LatestStable(fetch, id)
		if err != nil {
			return nil, err
		}
		version = v
	}
	// The previous copy may still be held for a moment by an exiting process.
	var rmErr error
	for i := 0; i < 6; i++ {
		if rmErr = os.RemoveAll(dir); rmErr == nil {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if rmErr != nil {
		return nil, rmErr
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	res := &Result{Dir: dir, Version: version}
	seen := map[string]bool{}
	var walk func(id, ver string, depth int) error
	walk = func(id, ver string, depth int) error {
		key := strings.ToLower(id)
		if seen[key] || depth > 8 || frameworkProvided(key) {
			return nil
		}
		seen[key] = true
		ver = NormalizeVersion(ver)
		if progress != nil {
			progress(fmt.Sprintf("Downloading %s %s", id, ver))
		}
		u := Feed + key + "/" + ver + "/" + key + "." + ver + ".nupkg"
		data, err := fetch(u)
		if err != nil {
			return fmt.Errorf("%s %s: %w", id, ver, err)
		}
		spec, files, err := readPackage(data)
		if err != nil {
			return fmt.Errorf("%s %s: %w", id, ver, err)
		}
		n, err := copyBestLib(files, dir)
		if err != nil {
			return err
		}
		res.Packages = append(res.Packages, fmt.Sprintf("%s %s (%d dll)", id, ver, n))
		for _, d := range pickDeps(spec) {
			if err := walk(d.ID, minVersion(d.Version), depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(id, version, 0); err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(dir, id+".dll")); err != nil {
		return nil, fmt.Errorf("%s.dll missing after install (installed: %s)", id, strings.Join(res.Packages, ", "))
	}
	sort.Strings(res.Packages)
	return res, nil
}

// frameworkProvided lists packages whose .NET Framework build is just a
// placeholder for an assembly already in the framework (or analyzers only).
func frameworkProvided(id string) bool {
	switch {
	case strings.HasPrefix(id, "microsoft.windows.cswin32"), strings.HasPrefix(id, "microsoft.netcore."),
		strings.HasPrefix(id, "netstandard.library"), id == "microsoft.net.illink.tasks":
		return true
	}
	return false
}

func readPackage(data []byte) (*nuspec, map[string]*zip.File, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, nil, err
	}
	files := map[string]*zip.File{}
	var spec *nuspec
	for _, f := range zr.File {
		name := strings.ReplaceAll(f.Name, `\`, "/")
		files[name] = f
		if !strings.Contains(name, "/") && strings.HasSuffix(strings.ToLower(name), ".nuspec") {
			rc, err := f.Open()
			if err != nil {
				return nil, nil, err
			}
			b, _ := io.ReadAll(io.LimitReader(rc, 1<<20))
			rc.Close()
			spec = &nuspec{}
			if err := xml.Unmarshal(b, spec); err != nil {
				return nil, nil, fmt.Errorf("bad nuspec: %w", err)
			}
		}
	}
	if spec == nil {
		return nil, nil, fmt.Errorf("no nuspec in package")
	}
	return spec, files, nil
}

// pickDeps chooses the dependency group that best matches .NET Framework.
func pickDeps(s *nuspec) []dep {
	best, bestRank := -1, 1<<30
	for i, g := range s.Metadata.Dependencies.Groups {
		if g.TFM == "" {
			if bestRank == 1<<30 {
				best = i
				bestRank = 1<<30 - 1
			}
			continue
		}
		if r := rank(g.TFM); r >= 0 && r < bestRank {
			best, bestRank = i, r
		}
	}
	if best >= 0 {
		return s.Metadata.Dependencies.Groups[best].Deps
	}
	return s.Metadata.Dependencies.Flat
}

// copyBestLib copies the DLLs from the best lib/<tfm>/ folder. Runtime-
// specific folders (runtimes/win-x64/lib/<tfm>/, as LibreHardwareMonitorLib
// uses) win over the portable lib/ folder, like NuGet itself does. A folder
// that only holds "_._" means the framework already provides the assembly.
func copyBestLib(files map[string]*zip.File, dir string) (int, error) {
	for _, root := range []string{"runtimes/win-x64/lib/", "runtimes/win/lib/", "lib/"} {
		n, found, err := copyFrom(files, root, dir)
		if err != nil || found {
			return n, err
		}
	}
	return 0, nil // no compatible lib (tools/analyzer package): nothing to copy
}

func copyFrom(files map[string]*zip.File, root, dir string) (int, bool, error) {
	byTFM := map[string][]*zip.File{}
	for name, f := range files {
		lname := strings.ToLower(name)
		if !strings.HasPrefix(lname, root) || strings.HasSuffix(lname, "/") {
			continue
		}
		rest := strings.Split(lname[len(root):], "/")
		if len(rest) >= 2 {
			byTFM[rest[0]] = append(byTFM[rest[0]], f)
		}
	}
	chosen, bestRank := "", 1<<30
	for t := range byTFM {
		if r := rank(t); r >= 0 && r < bestRank {
			chosen, bestRank = t, r
		}
	}
	if chosen == "" {
		return 0, false, nil
	}
	n := 0
	for _, f := range byTFM[chosen] {
		base := path.Base(strings.ReplaceAll(f.Name, `\`, "/"))
		if !strings.EqualFold(path.Ext(base), ".dll") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return n, true, err
		}
		out, err := os.Create(filepath.Join(dir, base))
		if err != nil {
			rc.Close()
			return n, true, err
		}
		_, err = io.Copy(out, io.LimitReader(rc, 256<<20))
		rc.Close()
		out.Close()
		if err != nil {
			return n, true, err
		}
		n++
	}
	return n, true, nil
}
