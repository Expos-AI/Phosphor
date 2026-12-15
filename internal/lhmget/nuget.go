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
//
// The new copy is built in a folder next to dir and swapped in only once it
// is complete, so a failed download leaves a working install alone. The
// sibling folder is on the same volume (the swap is two renames) and
// inherits the parent's permissions.
func Install(fetch Fetch, id, version, dir string, progress func(string)) (*Result, error) {
	dir = filepath.Clean(dir)
	if isLink(dir) {
		return nil, fmt.Errorf("%s is a link to another folder; refusing to install through it", dir)
	}
	if version == "" {
		v, err := LatestStable(fetch, id)
		if err != nil {
			return nil, err
		}
		version = v
	}
	parent, base := filepath.Dir(dir), filepath.Base(dir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return nil, err
	}
	// Left behind by a run that failed or was cut short.
	if ents, err := os.ReadDir(parent); err == nil {
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), base+".new-") || strings.HasPrefix(e.Name(), base+".old-") {
				_ = os.RemoveAll(filepath.Join(parent, e.Name()))
			}
		}
	}
	tmp, err := os.MkdirTemp(parent, base+".new-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp) // gone already after a successful swap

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
		n, err := copyBestLib(files, tmp)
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
	if _, err := os.Stat(filepath.Join(tmp, id+".dll")); err != nil {
		return nil, fmt.Errorf("%s.dll missing after install (installed: %s)", id, strings.Join(res.Packages, ", "))
	}
	if err := swap(tmp, dir); err != nil {
		return nil, err
	}
	sort.Strings(res.Packages)
	return res, nil
}

// swap puts the finished folder at dir, moving the previous one aside first.
// If that one can't be moved (a process still has its DLLs loaded) it stays
// in place and the install fails.
func swap(tmp, dir string) error {
	if isLink(dir) {
		return fmt.Errorf("%s is a link to another folder; refusing to install through it", dir)
	}
	old := ""
	if _, err := os.Lstat(dir); err == nil {
		old = fmt.Sprintf("%s.old-%d", dir, time.Now().UnixNano())
		// The previous copy may still be held for a moment by an exiting process.
		var err error
		for i := 0; i < 10; i++ {
			if err = os.Rename(dir, old); err == nil {
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		if err != nil {
			return fmt.Errorf("the current copy in %s is in use and was kept: %w", dir, err)
		}
	}
	if err := os.Rename(tmp, dir); err != nil {
		if old != "" {
			_ = os.Rename(old, dir) // put the previous copy back
		}
		return err
	}
	if old != "" {
		_ = os.RemoveAll(old) // what can't be removed now goes on the next install
	}
	return nil
}

// isLink reports whether path is a symlink, junction or other reparse point
// (or not a folder at all): installing "into" one would write wherever it
// points.
func isLink(path string) bool {
	fi, err := os.Lstat(path)
	if err != nil {
		return false // doesn't exist yet
	}
	return !fi.IsDir() || fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0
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

// Unpacking limits: a package is a zip, and a small zip can claim to hold
// gigabytes.
const (
	maxDLL      = 256 << 20
	maxUnpacked = 512 << 20
)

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
	n, total := 0, int64(0)
	for _, f := range byTFM[chosen] {
		base := path.Base(strings.ReplaceAll(f.Name, `\`, "/"))
		if !strings.EqualFold(path.Ext(base), ".dll") {
			continue
		}
		// The base name can't leave dir, but "x:y.dll" would name a drive or
		// an alternate data stream.
		if strings.ContainsAny(base, `:\/`) || !filepath.IsLocal(base) {
			return n, true, fmt.Errorf("package has a file with an unsafe name: %q", f.Name)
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
		w, err := io.Copy(out, io.LimitReader(rc, maxDLL+1))
		rc.Close()
		out.Close()
		total += w
		switch {
		case err != nil:
			return n, true, err
		case w > maxDLL:
			return n, true, fmt.Errorf("%s in the package is larger than %d MB", base, maxDLL>>20)
		case total > maxUnpacked:
			return n, true, fmt.Errorf("the package unpacks to more than %d MB", maxUnpacked>>20)
		}
		n++
	}
	return n, true, nil
}
