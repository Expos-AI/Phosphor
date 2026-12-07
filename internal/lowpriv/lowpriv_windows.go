//go:build windows

// Package lowpriv starts helper programs without Phosphor's administrator
// rights.
//
// Phosphor is elevated to reach the screen and the sensors. ffmpeg (which
// decodes media that came with a theme, from a path the user picks) and the
// browser fallback need none of that, so they run with an ordinary user's
// token: whatever they are, or are tricked into doing, they can do nothing a
// program the user started normally couldn't.
package lowpriv

import (
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	advapi             = windows.NewLazySystemDLL("advapi32.dll")
	pSaferCreateLevel  = advapi.NewProc("SaferCreateLevel")
	pSaferComputeToken = advapi.NewProc("SaferComputeTokenFromLevel")
	pSaferCloseLevel   = advapi.NewProc("SaferCloseLevel")
)

const (
	saferScopeUser       = 2       // SAFER_SCOPEID_USER
	saferLevelNormalUser = 0x20000 // SAFER_LEVELID_NORMALUSER
	saferLevelOpen       = 1       // SAFER_LEVEL_OPEN
	seGroupIntegrity     = 0x20    // SE_GROUP_INTEGRITY
)

// userToken builds the token: this process's own, with the Administrators
// group made deny-only and the privileges removed (what Windows' "normal
// user" level does), at medium integrity. Windows lets a process start a
// child with a restricted copy of its own token without extra privileges.
func userToken() (windows.Token, error) {
	var level uintptr
	if r, _, err := pSaferCreateLevel.Call(saferScopeUser, saferLevelNormalUser, saferLevelOpen, uintptr(unsafe.Pointer(&level)), 0); r == 0 {
		return 0, fmt.Errorf("SaferCreateLevel: %w", err)
	}
	defer pSaferCloseLevel.Call(level)
	var tok windows.Token
	if r, _, err := pSaferComputeToken.Call(level, 0, uintptr(unsafe.Pointer(&tok)), 0, 0); r == 0 {
		return 0, fmt.Errorf("SaferComputeTokenFromLevel: %w", err)
	}
	sid, err := windows.CreateWellKnownSid(windows.WinMediumLabelSid)
	if err != nil {
		tok.Close()
		return 0, err
	}
	label := windows.Tokenmandatorylabel{Label: windows.SIDAndAttributes{Sid: sid, Attributes: seGroupIntegrity}}
	size := uint32(unsafe.Sizeof(label)) + windows.GetLengthSid(sid)
	if err := windows.SetTokenInformation(tok, windows.TokenIntegrityLevel, (*byte)(unsafe.Pointer(&label)), size); err != nil {
		tok.Close()
		return 0, fmt.Errorf("lowering the integrity level: %w", err)
	}
	return tok, nil
}

var shared = sync.OnceValues(userToken)

// Apply makes cmd run without administrator rights. When Phosphor itself
// isn't elevated there is nothing to drop and cmd is left alone. If the
// token can't be built the error is returned and the caller must not start
// cmd: running it elevated instead is exactly what this is here to prevent.
func Apply(cmd *exec.Cmd) error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return nil
	}
	tok, err := shared()
	if err != nil {
		return fmt.Errorf("can't start %s without administrator rights: %w", cmd.Path, err)
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Token = syscall.Token(tok)
	return nil
}
