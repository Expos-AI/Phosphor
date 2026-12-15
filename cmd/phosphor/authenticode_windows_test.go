//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// A Microsoft-signed program passes for Microsoft and fails for anyone
// else; this unsigned test binary fails outright.
func TestVerifySigned(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := verifySigned(self, "namazso"); err == nil {
		t.Error("an unsigned program passed")
	}
	pwsh := filepath.Join(os.Getenv("ProgramFiles"), "PowerShell", "7", "pwsh.exe")
	if _, err := os.Stat(pwsh); err != nil {
		t.Skip("no PowerShell 7 here to check a signed program with")
	}
	name, err := verifySigned(pwsh, "Microsoft")
	if err != nil {
		t.Fatalf("pwsh.exe: %v", err)
	}
	t.Logf("pwsh.exe is signed by %q", name)
	if _, err := verifySigned(pwsh, "namazso"); err == nil {
		t.Error("a Microsoft-signed program passed as namazso's")
	}
}
