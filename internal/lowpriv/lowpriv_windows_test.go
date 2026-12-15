//go:build windows

package lowpriv

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TestUserToken builds the restricted token (this works elevated or not)
// and checks what a child started with it gets: Administrators, if the
// account has it, only as a deny-only group, and medium integrity. It then
// starts a program with the token, which is the part Windows could refuse.
func TestUserToken(t *testing.T) {
	tok, err := userToken()
	if err != nil {
		t.Fatal(err)
	}
	defer tok.Close()

	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		t.Fatal(err)
	}
	groups, err := tok.GetTokenGroups()
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range groups.AllGroups() {
		if g.Sid.Equals(admins) && g.Attributes&windows.SE_GROUP_ENABLED != 0 {
			t.Errorf("Administrators is still enabled in the token (attributes %#x)", g.Attributes)
		}
	}

	sys, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(sys, "whoami.exe"), "/groups", "/fo", "csv", "/nh")
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(tok), HideWindow: true}
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("starting a process with the restricted token: %v", err)
	}
	// Integrity labels are SIDs, the same in every display language:
	// S-1-16-8192 is medium, 12288 high, 16384 system.
	if s := string(out); !strings.Contains(s, "S-1-16-8192") || strings.Contains(s, "S-1-16-12288") || strings.Contains(s, "S-1-16-16384") {
		t.Errorf("the child isn't at medium integrity:\n%s", s)
	}
}

// TestAsUser checks what AsUser is for: inside it, a folder only
// administrators may write is closed to Phosphor, files it creates belong
// to the user rather than to Administrators, and afterwards the thread has
// its administrator rights back. Run elevated (CI runners are) to test the
// part that matters; without elevation f just runs.
func TestAsUser(t *testing.T) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		ran := false
		if err := AsUser(func() error { ran = true; return nil }); err != nil || !ran {
			t.Fatalf("not elevated: AsUser should just run f (ran %v, err %v)", ran, err)
		}
		t.Skip("not elevated: run as administrator to test dropping the rights")
	}
	// An administrators-only folder, like the one Phosphor keeps its own
	// files in.
	dir := t.TempDir()
	locked := filepath.Join(dir, "admins-only")
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;BA)(A;OICI;FA;;;SY)")
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.CreateDirectory(windows.StringToUTF16Ptr(locked), &windows.SecurityAttributes{
		Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locked, "elevated.txt"), []byte("x"), 0o600); err != nil {
		t.Fatalf("elevated write to the locked folder: %v", err)
	}
	err = AsUser(func() error {
		if err := os.WriteFile(filepath.Join(locked, "user.txt"), []byte("x"), 0o600); err == nil {
			return errors.New("wrote into an administrators-only folder with the user's rights")
		}
		if _, err := os.ReadFile(filepath.Join(locked, "elevated.txt")); err == nil {
			return errors.New("read from an administrators-only folder with the user's rights")
		}
		// Nested calls keep the user's rights.
		return AsUser(func() error {
			return os.WriteFile(filepath.Join(dir, "mine.txt"), []byte("x"), 0o600)
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	sd, err = windows.GetNamedSecurityInfo(filepath.Join(dir, "mine.txt"), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		t.Fatal(err)
	}
	if admins, _ := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid); owner.Equals(admins) {
		t.Error("a file made with the user's rights belongs to Administrators")
	}
	// Back to administrator rights afterwards.
	if err := os.WriteFile(filepath.Join(locked, "again.txt"), []byte("x"), 0o600); err != nil {
		t.Fatalf("administrator rights weren't restored after AsUser: %v", err)
	}
	// A panic inside f still restores them.
	func() {
		defer func() { _ = recover() }()
		_ = AsUser(func() error { panic("boom") })
	}()
	if err := os.WriteFile(filepath.Join(locked, "after-panic.txt"), []byte("x"), 0o600); err != nil {
		t.Fatalf("administrator rights weren't restored after a panic in AsUser: %v", err)
	}
}

// A DLL in System32 is closed to the user; one in the user's own temp
// folder isn't.
func TestUserCanChange(t *testing.T) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("not elevated: run as administrator")
	}
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	if UserCanChange(filepath.Join(sys, "kernel32.dll")) {
		t.Error("kernel32.dll counts as changeable by the user")
	}
	mine := filepath.Join(t.TempDir(), "x.dll")
	if err := os.WriteFile(mine, []byte("MZ"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !UserCanChange(mine) {
		t.Error("a DLL in the user's temp folder counts as safe")
	}
	if !UserCanChange(filepath.Join(t.TempDir(), "missing.dll")) {
		t.Error("a file that isn't there counts as safe")
	}
}
