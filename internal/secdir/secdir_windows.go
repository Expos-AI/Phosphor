//go:build windows

// Package secdir is the folder for everything the elevated process runs,
// loads or trusts: the sensor library and its script, downloaded installers,
// the scheduled-task XML, the UI token.
//
// Phosphor runs as administrator, but %APPDATA%, %TEMP% and the folder the
// exe was unzipped to are writable by any program of the same user without
// elevation. A file the elevated process executes from there is a way
// around UAC. This folder lives under ProgramData and only administrators
// and SYSTEM can read or write it.
package secdir

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/Expos-AI/phosphor/internal/lowpriv"
)

// Owner and group Administrators; a protected DACL (no inheritance from
// ProgramData, whose default lets users create files) giving full control
// to Administrators and SYSTEM only, inherited by everything inside.
const sddl = "O:BAG:BAD:P(A;OICI;FA;;;BA)(A;OICI;FA;;;SY)"

var dir = sync.OnceValues(func() (string, error) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		// Not elevated (tests, a locked-down account): there is no privilege
		// boundary to defend, and ProgramData can't be locked down from here.
		base := os.Getenv("LOCALAPPDATA")
		if base == "" {
			base = os.TempDir()
		}
		p := filepath.Join(base, "Phosphor", "protected")
		return p, os.MkdirAll(p, 0o700)
	}
	// The known-folder API, not %ProgramData%: the environment of a process
	// started by the logon task includes the user's own variables.
	root, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		return "", fmt.Errorf("locating ProgramData: %w", err)
	}
	p := filepath.Join(root, "Phosphor")
	if err := ensure(p); err != nil {
		return "", err
	}
	return p, nil
})

// Dir returns the protected folder, creating it on first use.
func Dir() (string, error) { return dir() }

// Sub returns (and creates) a folder inside the protected one.
func Sub(name ...string) (string, error) {
	d, err := Dir()
	if err != nil {
		return "", err
	}
	p := filepath.Join(append([]string{d}, name...)...)
	return p, os.MkdirAll(p, 0o700)
}

// held keeps the protected folder open for as long as Phosphor runs, without
// sharing it for delete: nobody can rename it away and put another in its
// place after it was checked.
var held windows.Handle

// ensure creates path locked down, or checks that an existing one can be
// trusted. Users can create folders in ProgramData, so one that is already
// there may have been planted, with files inside: unless it is exactly what
// ensure makes (owned by an administrator, open to administrators and SYSTEM
// only) it is moved aside and a fresh one is made. The check is on an open
// handle, not on the name, so the folder can't be swapped between the check
// and its use.
func ensure(path string) error {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	p16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	for try := 0; ; try++ {
		sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
		sa.Length = uint32(unsafe.Sizeof(*sa))
		err := windows.CreateDirectory(p16, sa)
		if err != nil && err != windows.ERROR_ALREADY_EXISTS {
			return fmt.Errorf("creating %s: %w", path, err)
		}
		// A reparse point is opened as itself, not followed.
		h, err := windows.CreateFile(p16, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
			windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
		if err == nil {
			if lockedDown(h, true) {
				held = h
				return nil
			}
			windows.CloseHandle(h)
		}
		if try == 4 {
			return fmt.Errorf("%s exists, isn't a folder only administrators can change, and couldn't be replaced", path)
		}
		aside := fmt.Sprintf("%s.untrusted-%d-%d", path, time.Now().UnixNano(), os.Getpid())
		if err := os.Rename(path, aside); err != nil && !os.IsNotExist(err) {
			time.Sleep(200 * time.Millisecond) // a file in it is open; try again
		}
	}
}

var aceRe = regexp.MustCompile(`\(([^;)]*);[^)]*;([^;)]*)\)`)

// lockedDown reports whether the open folder is a real folder (not a
// junction or symlink) whose access list is its own (nothing inherited from
// the parent) and lets in administrators and SYSTEM only and, with owner
// set, whether one of those owns it. A program without elevation can neither
// create that nor turn its own folder into it: it can't give a folder to
// Administrators.
func lockedDown(h windows.Handle, owner bool) bool {
	var fi windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &fi); err != nil ||
		fi.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || fi.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return false
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	if owner {
		o, _, err := sd.Owner()
		if err != nil || o == nil || !(o.IsWellKnown(windows.WinBuiltinAdministratorsSid) || o.IsWellKnown(windows.WinLocalSystemSid)) {
			return false
		}
	}
	if c, _, err := sd.Control(); err != nil || c&windows.SE_DACL_PROTECTED == 0 || c&windows.SE_DACL_PRESENT == 0 {
		return false
	}
	// "…D:P(A;OICI;FA;;;BA)(A;OICI;FA;;;SY)": every entry must be for BA or SY.
	_, dacl, ok := strings.Cut(sd.String(), "D:")
	if !ok {
		return false
	}
	aces := aceRe.FindAllStringSubmatch(dacl, -1)
	if len(aces) == 0 || strings.Count(dacl, "(") != len(aces) {
		return false
	}
	for _, a := range aces {
		if a[2] != "BA" && a[2] != "SY" {
			return false
		}
	}
	return true
}

// Trusted reports whether a file may be loaded or run by the elevated
// process: it must sit in the protected folder or in Program Files, which a
// program can't write without elevation, and neither it, the DLLs next to
// it nor any folder on the way to it may be open to the user. The Windows folder is not on the
// list: it has subfolders any user can write (Temp, Tasks, tracing). System
// programs are named by their full path with System instead.
// Not elevated, everything is as trusted as the process itself.
func Trusted(path string) bool {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return true
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	// Resolve junctions and symlinks so a trusted-looking path can't point
	// somewhere else.
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	} else if !os.IsNotExist(err) {
		return false
	}
	var roots []string
	if d, err := Dir(); err == nil {
		roots = append(roots, d)
	}
	for _, id := range []*windows.KNOWNFOLDERID{windows.FOLDERID_ProgramFiles, windows.FOLDERID_ProgramFilesX86} {
		if p, err := windows.KnownFolderPath(id, 0); err == nil {
			roots = append(roots, p)
		}
	}
	for _, r := range roots {
		if real, err := filepath.EvalSymlinks(r); err == nil {
			r = real
		}
		if rel, err := filepath.Rel(r, abs); err == nil && filepath.IsLocal(rel) {
			// Program Files is closed to users, but programs installed in
			// it sometimes open their own folder up: check this file's
			// folder and the way to it too.
			return !lowpriv.UserCanChange(abs)
		}
	}
	return false
}

// System returns the full path of a program in the Windows system folder
// ("schtasks.exe"), so it is never looked up through PATH or the
// environment.
func System(name ...string) string {
	d, err := windows.GetSystemDirectory()
	if err != nil {
		d = `C:\Windows\System32`
	}
	return filepath.Join(append([]string{d}, name...)...)
}

// CleanEnv returns the environment for a program Phosphor starts with its
// administrator rights. Phosphor's own environment comes partly from
// HKCU\Environment, which any program the user runs can edit, so:
//
//   - the variables that make a child load code are dropped: the .NET
//     profiler hooks, PowerShell's module path (user folders come first in
//     it) and the compatibility layer;
//   - PATH is the system's folders only, so a DLL a child looks for along
//     PATH can't come from a folder the user can write;
//   - SystemRoot, windir and ComSpec point at Windows itself: programs build
//     paths to load from with them;
//   - TEMP and TMP are the protected folder's tmp, so an installer that
//     unpacks its helper DLLs there doesn't unpack them where another
//     program can swap them.
func CleanEnv() []string {
	win, err := windows.GetWindowsDirectory()
	if err != nil {
		win = `C:\Windows`
	}
	sys := System()
	set := map[string]string{
		"PATH":       strings.Join([]string{sys, win, filepath.Join(sys, "Wbem"), filepath.Join(sys, `WindowsPowerShell\v1.0`)}, ";"),
		"SYSTEMROOT": win,
		"WINDIR":     win,
		"COMSPEC":    filepath.Join(sys, "cmd.exe"),
	}
	if tmp, err := Sub("tmp"); err == nil {
		set["TEMP"], set["TMP"] = tmp, tmp
	}
	var out []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		u := strings.ToUpper(k)
		if strings.HasPrefix(u, "COR_") || strings.HasPrefix(u, "CORECLR_") || strings.HasPrefix(u, "COMPLUS_") ||
			strings.HasPrefix(u, "DOTNET_") || u == "PSMODULEPATH" || u == "__COMPAT_LAYER" {
			continue
		}
		if _, ok := set[u]; ok {
			continue
		}
		out = append(out, kv)
	}
	for _, k := range []string{"PATH", "SystemRoot", "windir", "ComSpec", "TEMP", "TMP"} {
		if v, ok := set[strings.ToUpper(k)]; ok {
			out = append(out, k+"="+v)
		}
	}
	return out
}
