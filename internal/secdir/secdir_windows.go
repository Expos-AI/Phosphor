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
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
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

// ensure creates path locked down, or checks that an existing one can be
// trusted. Users can create folders in ProgramData, so one that is already
// there may have been planted: unless an administrator owns it, it is moved
// aside and a fresh one is made.
func ensure(path string) error {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	p16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	create := func() error {
		sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
		sa.Length = uint32(unsafe.Sizeof(*sa))
		return windows.CreateDirectory(p16, sa)
	}
	err = create()
	if err == nil {
		return nil
	}
	if err != windows.ERROR_ALREADY_EXISTS {
		return fmt.Errorf("creating %s: %w", path, err)
	}
	if !adminOwned(path) {
		aside := fmt.Sprintf("%s.untrusted-%d", path, time.Now().Unix())
		if err := os.Rename(path, aside); err != nil {
			return fmt.Errorf("%s exists and isn't owned by an administrator, and it can't be moved aside: %w", path, err)
		}
		if err := create(); err != nil {
			return fmt.Errorf("creating %s: %w", path, err)
		}
		return nil
	}
	// Ours from an earlier run: put the DACL back in case it was loosened.
	owner, _, _ := sd.Owner()
	dacl, _, _ := sd.DACL()
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		owner, nil, dacl, nil)
}

// adminOwned reports whether path is a real folder (not a junction or
// symlink) owned by Administrators or SYSTEM. A program without elevation
// can only make itself the owner of what it creates.
func adminOwned(path string) bool {
	p16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	attrs, err := windows.GetFileAttributes(p16)
	if err != nil || attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return false
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return false
	}
	return owner.IsWellKnown(windows.WinBuiltinAdministratorsSid) || owner.IsWellKnown(windows.WinLocalSystemSid)
}

// Trusted reports whether a file may be loaded or run by the elevated
// process: it must sit in the protected folder, in Program Files or in the
// Windows folder, none of which a program can write without elevation.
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
	for _, id := range []*windows.KNOWNFOLDERID{windows.FOLDERID_ProgramFiles, windows.FOLDERID_ProgramFilesX86, windows.FOLDERID_Windows} {
		if p, err := windows.KnownFolderPath(id, 0); err == nil {
			roots = append(roots, p)
		}
	}
	for _, r := range roots {
		if real, err := filepath.EvalSymlinks(r); err == nil {
			r = real
		}
		if rel, err := filepath.Rel(r, abs); err == nil && filepath.IsLocal(rel) {
			return true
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

// CleanEnv returns the process environment without the variables that make
// a child process load code: the .NET profiler hooks and PowerShell's module
// path (user folders come first in it by default).
func CleanEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		u := strings.ToUpper(k)
		if strings.HasPrefix(u, "COR_") || strings.HasPrefix(u, "CORECLR_") || strings.HasPrefix(u, "COMPLUS_") ||
			strings.HasPrefix(u, "DOTNET_") || u == "PSMODULEPATH" || u == "__COMPAT_LAYER" {
			continue
		}
		out = append(out, kv)
	}
	return out
}
