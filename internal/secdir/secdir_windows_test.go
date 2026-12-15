//go:build windows

package secdir

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func openDir(t *testing.T, p string) windows.Handle {
	t.Helper()
	h, err := windows.CreateFile(windows.StringToUTF16Ptr(p), windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { windows.CloseHandle(h) })
	return h
}

// The access-list check must accept what ensure creates and refuse an
// ordinary folder and one that lets anyone else in.
func TestLockedDown(t *testing.T) {
	mk := func(name, sddl string) string {
		p := filepath.Join(t.TempDir(), name)
		sd, err := windows.SecurityDescriptorFromString(sddl)
		if err != nil {
			t.Fatal(err)
		}
		sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
		sa.Length = uint32(unsafe.Sizeof(*sa))
		if err := windows.CreateDirectory(windows.StringToUTF16Ptr(p), sa); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// No owner in these: without elevation a folder can't be given away.
	if p := mk("tight", "D:P(A;OICI;FA;;;BA)(A;OICI;FA;;;SY)"); !lockedDown(openDir(t, p), false) {
		t.Error("the folder ensure makes isn't accepted")
	}
	if p := mk("users", "D:P(A;OICI;FA;;;BA)(A;OICI;FA;;;SY)(A;OICI;FR;;;BU)"); lockedDown(openDir(t, p), false) {
		t.Error("a folder Users can read is accepted")
	}
	plain := filepath.Join(t.TempDir(), "plain")
	if err := os.Mkdir(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	if lockedDown(openDir(t, plain), false) {
		t.Error("an ordinary folder is accepted")
	}
}

// Elevated only: a folder someone else made is moved aside, ours is kept.
func TestEnsure(t *testing.T) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("needs administrator rights")
	}
	p := filepath.Join(t.TempDir(), "Phosphor")
	if err := os.MkdirAll(filepath.Join(p, "lhm"), 0o755); err != nil { // planted, with content
		t.Fatal(err)
	}
	if err := ensure(p); err != nil {
		t.Fatal(err)
	}
	first := held
	defer windows.CloseHandle(first)
	if _, err := os.Stat(filepath.Join(p, "lhm")); err == nil {
		t.Error("the planted folder's content is still there")
	}
	if !lockedDown(first, true) {
		t.Error("the new folder isn't locked down")
	}
	if err := os.WriteFile(filepath.Join(p, "keep"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ensure(p); err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(held)
	if _, err := os.Stat(filepath.Join(p, "keep")); err != nil {
		t.Error("our own folder was replaced on the second run")
	}
}

// CleanEnv must not pass on what the user's environment says about where to
// load code from, however that environment was set.
func TestCleanEnv(t *testing.T) {
	t.Setenv("PATH", `C:\Users\x\evil;`+os.Getenv("PATH"))
	t.Setenv("windir", `C:\Users\x\fakewin`)
	t.Setenv("COR_ENABLE_PROFILING", "1")
	t.Setenv("COMPLUS_Foo", "1")
	t.Setenv("PSModulePath", `C:\Users\x\mods`)
	t.Setenv("PHOSPHOR_KEEP", "yes")
	got := map[string][]string{}
	for _, kv := range CleanEnv() {
		k, v, _ := strings.Cut(kv, "=")
		got[strings.ToUpper(k)] = append(got[strings.ToUpper(k)], v)
	}
	for _, k := range []string{"COR_ENABLE_PROFILING", "COMPLUS_FOO", "PSMODULEPATH"} {
		if _, ok := got[k]; ok {
			t.Errorf("%s was passed on", k)
		}
	}
	for _, k := range []string{"PATH", "WINDIR", "SYSTEMROOT", "COMSPEC"} {
		if len(got[k]) != 1 {
			t.Fatalf("%s appears %d times", k, len(got[k]))
		}
		if v := strings.ToLower(got[k][0]); strings.Contains(v, `\users\`) {
			t.Errorf("%s=%s comes from the user's environment", k, got[k][0])
		}
	}
	if got["PHOSPHOR_KEEP"] == nil {
		t.Error("an ordinary variable was dropped")
	}
}
