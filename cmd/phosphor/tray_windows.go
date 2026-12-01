//go:build windows

package main

import (
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32               = windows.NewLazySystemDLL("user32.dll")
	shell32              = windows.NewLazySystemDLL("shell32.dll")
	kernel32             = windows.NewLazySystemDLL("kernel32.dll")
	pRegisterClassEx     = user32.NewProc("RegisterClassExW")
	pCreateWindowEx      = user32.NewProc("CreateWindowExW")
	pDefWindowProc       = user32.NewProc("DefWindowProcW")
	pGetMessage          = user32.NewProc("GetMessageW")
	pTranslateMessage    = user32.NewProc("TranslateMessage")
	pDispatchMessage     = user32.NewProc("DispatchMessageW")
	pPostMessage         = user32.NewProc("PostMessageW")
	pPostQuitMessage     = user32.NewProc("PostQuitMessage")
	pDestroyWindow       = user32.NewProc("DestroyWindow")
	pLoadImage           = user32.NewProc("LoadImageW")
	pLoadIcon            = user32.NewProc("LoadIconW")
	pCreatePopupMenu     = user32.NewProc("CreatePopupMenu")
	pAppendMenu          = user32.NewProc("AppendMenuW")
	pTrackPopupMenu      = user32.NewProc("TrackPopupMenu")
	pDestroyMenu         = user32.NewProc("DestroyMenu")
	pGetCursorPos        = user32.NewProc("GetCursorPos")
	pSetForegroundWindow = user32.NewProc("SetForegroundWindow")
	pShowWindow          = user32.NewProc("ShowWindow")
	pIsIconic            = user32.NewProc("IsIconic")
	pRegisterWindowMsg   = user32.NewProc("RegisterWindowMessageW")
	pMessageBox          = user32.NewProc("MessageBoxW")
	pSetDpiAwarenessCtx  = user32.NewProc("SetProcessDpiAwarenessContext")
	pShellNotifyIcon     = shell32.NewProc("Shell_NotifyIconW")
	pGetModuleHandle     = kernel32.NewProc("GetModuleHandleW")
)

const (
	wmDestroy        = 0x0002
	wmClose          = 0x0010
	wmEndSession     = 0x0016
	wmCommand        = 0x0111
	wmPowerBroadcast = 0x0218
	wmApp            = 0x8000
	wmTray           = wmApp + 1
	wmLButtonUp      = 0x0202
	wmLButtonDbl     = 0x0203
	wmRButtonUp      = 0x0205
	pbtResumeAuto    = 0x0012
	pbtResumeSuspend = 0x0007

	nimAdd    = 0
	nimModify = 1
	nimDelete = 2
	nifMsg    = 0x1
	nifIcon   = 0x2
	nifTip    = 0x4
	nifInfo   = 0x10

	appIconID = 2 // rsrc: manifest is resource 1, the icon group 2
)

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   windows.Handle
	Icon       windows.Handle
	Cursor     windows.Handle
	Background windows.Handle
	MenuName   *uint16
	ClassName  *uint16
	IconSm     windows.Handle
}

type notifyIconData struct {
	Size            uint32
	Wnd             windows.HWND
	ID              uint32
	Flags           uint32
	CallbackMessage uint32
	Icon            windows.Handle
	Tip             [128]uint16
	State           uint32
	StateMask       uint32
	Info            [256]uint16
	Version         uint32
	InfoTitle       [64]uint16
	InfoFlags       uint32
	GUIDItem        windows.GUID
	BalloonIcon     windows.Handle
}

type msg struct {
	Hwnd    windows.HWND
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      struct{ X, Y int32 }
	Private uint32
}

type trayItem struct {
	label   func() string
	onClick func()
}

// Tray is a notification-area icon with a right-click menu. It runs its own
// hidden top-level window so it also receives power (resume) broadcasts.
type Tray struct {
	Tip      string
	Items    []trayItem // nil entry = separator
	OnOpen   func()
	OnResume func()
	OnExit   func()

	hwnd       windows.HWND
	icon       windows.Handle
	taskbarMsg uint32
}

func u16(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }

func (t *Tray) nid() *notifyIconData {
	d := &notifyIconData{Wnd: t.hwnd, ID: 1, Flags: nifMsg | nifIcon | nifTip, CallbackMessage: wmTray, Icon: t.icon}
	d.Size = uint32(unsafe.Sizeof(*d))
	copy(d.Tip[:127], windows.StringToUTF16(t.Tip))
	return d
}

// Notify shows a balloon/toast from the tray icon.
func (t *Tray) Notify(title, text string) {
	if t.hwnd == 0 {
		return
	}
	d := t.nid()
	d.Flags |= nifInfo
	copy(d.Info[:255], windows.StringToUTF16(text))
	copy(d.InfoTitle[:63], windows.StringToUTF16(title))
	pShellNotifyIcon.Call(nimModify, uintptr(unsafe.Pointer(d)))
}

// Run blocks, pumping the tray's messages until Exit is chosen.
func (t *Tray) Run() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	inst, _, _ := pGetModuleHandle.Call(0)
	icon, _, _ := pLoadImage.Call(inst, appIconID, 1 /*IMAGE_ICON*/, 0, 0, 0x40|0x8000 /*LR_DEFAULTSIZE|LR_SHARED*/)
	if icon == 0 {
		icon, _, _ = pLoadIcon.Call(0, 32512) // IDI_APPLICATION
	}
	t.icon = windows.Handle(icon)
	t.taskbarMsg = uint32(must(pRegisterWindowMsg.Call(uintptr(unsafe.Pointer(u16("TaskbarCreated"))))))

	cls := u16("PhosphorTray")
	wc := wndClassEx{WndProc: windows.NewCallback(t.wndProc), Instance: windows.Handle(inst), ClassName: cls}
	wc.Size = uint32(unsafe.Sizeof(wc))
	pRegisterClassEx.Call(uintptr(unsafe.Pointer(&wc)))
	h, _, _ := pCreateWindowEx.Call(0, uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(u16("Phosphor"))), 0, 0, 0, 0, 0, 0, 0, inst, 0)
	t.hwnd = windows.HWND(h)
	pShellNotifyIcon.Call(nimAdd, uintptr(unsafe.Pointer(t.nid())))

	var m msg
	for {
		r, _, _ := pGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
}

// Quit removes the icon and stops Run.
func (t *Tray) Quit() {
	if t.hwnd != 0 {
		pPostMessage.Call(uintptr(t.hwnd), wmClose, 0, 0)
	}
}

func must(r, _ uintptr, _ error) uintptr { return r }

func (t *Tray) wndProc(hwnd windows.HWND, m uint32, wp, lp uintptr) uintptr {
	switch {
	case m == wmTray:
		switch lp & 0xFFFF {
		case wmLButtonUp, wmLButtonDbl:
			if t.OnOpen != nil {
				go t.OnOpen()
			}
		case wmRButtonUp:
			t.menu()
		}
		return 0
	case m == t.taskbarMsg && m != 0: // Explorer restarted: re-add the icon
		pShellNotifyIcon.Call(nimAdd, uintptr(unsafe.Pointer(t.nid())))
		return 0
	case m == wmPowerBroadcast:
		if (wp == pbtResumeAuto || wp == pbtResumeSuspend) && t.OnResume != nil {
			go t.OnResume()
		}
		return 1
	case m == wmEndSession:
		if wp != 0 && t.OnExit != nil {
			t.OnExit()
		}
		return 0
	case m == wmClose:
		pShellNotifyIcon.Call(nimDelete, uintptr(unsafe.Pointer(t.nid())))
		pDestroyWindow.Call(uintptr(hwnd))
		return 0
	case m == wmDestroy:
		pPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := pDefWindowProc.Call(uintptr(hwnd), uintptr(m), wp, lp)
	return r
}

func (t *Tray) menu() {
	menu, _, _ := pCreatePopupMenu.Call()
	defer pDestroyMenu.Call(menu)
	for i, it := range t.Items {
		if it.label == nil {
			pAppendMenu.Call(menu, 0x800 /*MF_SEPARATOR*/, 0, 0)
			continue
		}
		pAppendMenu.Call(menu, 0, uintptr(i+1), uintptr(unsafe.Pointer(u16(it.label()))))
	}
	var pt struct{ X, Y int32 }
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	pSetForegroundWindow.Call(uintptr(t.hwnd))
	cmd, _, _ := pTrackPopupMenu.Call(menu, 0x0100|0x0002 /*TPM_RETURNCMD|TPM_RIGHTBUTTON*/, uintptr(pt.X), uintptr(pt.Y), 0, uintptr(t.hwnd), 0)
	pPostMessage.Call(uintptr(t.hwnd), 0, 0, 0)
	if cmd > 0 && int(cmd) <= len(t.Items) {
		if f := t.Items[cmd-1].onClick; f != nil {
			go f()
		}
	}
}

func messageBox(title, text string) {
	pMessageBox.Call(0, uintptr(unsafe.Pointer(u16(text))), uintptr(unsafe.Pointer(u16(title))), 0x40 /*MB_ICONINFORMATION*/)
}
