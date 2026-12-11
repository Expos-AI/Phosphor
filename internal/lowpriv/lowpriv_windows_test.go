//go:build windows

package lowpriv

import (
	"os/exec"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/Expos-AI/phosphor/internal/secdir"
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

	cmd := exec.Command(secdir.System("whoami.exe"), "/groups", "/fo", "csv", "/nh")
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
