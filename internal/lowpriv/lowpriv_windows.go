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
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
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

// impToken is the same restricted token as an impersonation token, which a
// thread can wear for a while.
var impToken = sync.OnceValues(func() (windows.Token, error) {
	tok, err := shared()
	if err != nil {
		return 0, err
	}
	var imp windows.Token
	if err := windows.DuplicateTokenEx(tok, windows.TOKEN_IMPERSONATE|windows.TOKEN_QUERY, nil,
		windows.SecurityImpersonation, windows.TokenImpersonation, &imp); err != nil {
		return 0, fmt.Errorf("DuplicateTokenEx: %w", err)
	}
	return imp, nil
})

// AsUser runs f with the rights of the user who started Phosphor instead of
// its administrator rights. Every file Phosphor reads or writes in a folder
// that user can change (%APPDATA%\Phosphor, %TEMP%) goes through here:
// there, any program the user runs can swap a folder for a junction or a
// file for a link, and an administrator following it would write, delete or
// read a file of the program's choosing anywhere on the PC. With the user's
// rights the same trick gets nothing the program couldn't do itself.
//
// f runs on the calling goroutine, locked to its thread, and must do its
// work there: a goroutine it starts runs with administrator rights. Handles
// f opens keep working after it returns. When Phosphor isn't elevated f
// just runs. If the token can't be built f doesn't run at all: running it
// elevated is exactly what this prevents.
func AsUser(f func() error) error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return f()
	}
	imp, err := impToken()
	if err != nil {
		return fmt.Errorf("can't drop administrator rights for this: %w", err)
	}
	runtime.LockOSThread()
	// Already wearing a token (a nested call): keep it.
	var cur windows.Token
	if windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_QUERY, true, &cur) == nil {
		cur.Close()
		defer runtime.UnlockOSThread()
		return f()
	}
	if err := windows.SetThreadToken(nil, imp); err != nil {
		runtime.UnlockOSThread()
		return fmt.Errorf("can't drop administrator rights for this: %w", err)
	}
	defer func() {
		// A thread that can't go back stays locked to this goroutine and
		// dies with it, rather than run other goroutines with the user's
		// token (or this one's later work with the wrong rights).
		if windows.RevertToSelf() == nil {
			runtime.UnlockOSThread()
		}
	}()
	return f()
}

// UserCanChange reports whether the user who started Phosphor (and so any
// program they run) could change what is loaded from path: rewrite or
// replace the file, put another DLL next to it, or rename a folder on the
// way to it. Nothing is changed: each right is asked for in an open that is
// closed again at once. Any answer other than a clear "no" counts as yes.
// Not elevated, there is no one with fewer rights to ask about: false.
func UserCanChange(path string) bool {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return false
	}
	path = filepath.Clean(path)
	const (
		fileWriteData   = 0x2  // FILE_WRITE_DATA / FILE_ADD_FILE
		fileAppendData  = 0x4  // FILE_APPEND_DATA / FILE_ADD_SUBDIRECTORY
		fileDeleteChild = 0x40 // FILE_DELETE_CHILD
		del             = windows.DELETE
		writeDAC        = windows.WRITE_DAC
		writeOwner      = windows.WRITE_OWNER
	)
	can := false
	err := AsUser(func() error {
		// The file, and the other DLLs it may load from its folder.
		files := []string{path}
		if ents, err := os.ReadDir(filepath.Dir(path)); err == nil {
			for _, e := range ents {
				if !e.IsDir() && strings.EqualFold(filepath.Ext(e.Name()), ".dll") {
					files = append(files, filepath.Join(filepath.Dir(path), e.Name()))
				}
			}
		}
		for _, f := range files {
			for _, a := range []uint32{fileWriteData, fileAppendData, del, writeDAC, writeOwner} {
				if mayOpen(f, a, false) {
					can = true
					return nil
				}
			}
		}
		// Its folder: no new files in it.
		dir := filepath.Dir(path)
		for _, a := range []uint32{fileWriteData, fileDeleteChild} {
			if mayOpen(dir, a, true) {
				can = true
				return nil
			}
		}
		// Every folder up to the drive: none can be renamed or have its
		// permissions changed. (The drive's root itself can't be renamed.)
		for d := dir; filepath.Dir(d) != d; d = filepath.Dir(d) {
			for _, a := range []uint32{del, writeDAC, writeOwner} {
				if mayOpen(d, a, true) {
					can = true
					return nil
				}
			}
			if up := filepath.Dir(d); filepath.Dir(up) != up && mayOpen(up, fileDeleteChild, true) {
				can = true
				return nil
			}
		}
		return nil
	})
	return err != nil || can
}

// mayOpen reports whether path can be opened with access (an existing file
// or folder; nothing is created). Only "access denied" is a no.
func mayOpen(path string, access uint32, dir bool) bool {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return true
	}
	flags := uint32(windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if dir {
		flags |= windows.FILE_FLAG_BACKUP_SEMANTICS
	}
	h, err := windows.CreateFile(p, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, flags, 0)
	if err == nil {
		windows.CloseHandle(h)
		return true
	}
	return !errors.Is(err, windows.ERROR_ACCESS_DENIED)
}
