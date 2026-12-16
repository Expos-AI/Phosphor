//go:build windows

package main

import (
	"runtime"
	"sync"
	"time"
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
	pSendMessage         = user32.NewProc("SendMessageW")
	pGetSystemMetrics    = user32.NewProc("GetSystemMetrics")
	pGetSysMetricsForDpi = user32.NewProc("GetSystemMetricsForDpi")
	pGetDpiForSystem     = user32.NewProc("GetDpiForSystem")
	pShellNotifyIcon     = shell32.NewProc("Shell_NotifyIconW")
	pGetModuleHandle     = kernel32.NewProc("GetModuleHandleW")

	pRegisterPowerSettingNotification   = user32.NewProc("RegisterPowerSettingNotification")
	pUnregisterPowerSettingNotification = user32.NewProc("UnregisterPowerSettingNotification")
	pRegisterDeviceNotification         = user32.NewProc("RegisterDeviceNotificationW")
	pUnregisterDeviceNotification       = user32.NewProc("UnregisterDeviceNotification")
	wtsapi32                            = windows.NewLazySystemDLL("wtsapi32.dll")
	pWTSRegisterSessionNotification     = wtsapi32.NewProc("WTSRegisterSessionNotification")
	pWTSUnRegisterSessionNotification   = wtsapi32.NewProc("WTSUnRegisterSessionNotification")
)

// GUID_CONSOLE_DISPLAY_STATE: the console display turned off, on or dimmed.
// On Modern Standby PCs this is also the only signal before standby.
var guidConsoleDisplayState = windows.GUID{Data1: 0x6fe69556, Data2: 0x704a, Data3: 0x47a0,
	Data4: [8]byte{0x8f, 0x24, 0xc2, 0x8d, 0x93, 0x6f, 0xda, 0x47}}

// GUID_DEVINTERFACE_USB_DEVICE
var guidUSBDevice = windows.GUID{Data1: 0xA5DCBF10, Data2: 0x6530, Data3: 0x11D2,
	Data4: [8]byte{0x90, 0x1F, 0x00, 0xC0, 0x4F, 0xB9, 0x51, 0xED}}

type powerBroadcastSetting struct {
	PowerSetting windows.GUID
	DataLength   uint32
	Data         [4]byte
}

type devBroadcastHdr struct {
	Size, DeviceType, Reserved uint32
}

type devBroadcastDeviceInterface struct {
	Size, DeviceType, Reserved uint32
	ClassGUID                  windows.GUID
	Name                       [1]uint16
}

const (
	wmDestroy        = 0x0002
	wmClose          = 0x0010
	wmEndSession     = 0x0016
	wmCommand        = 0x0111
	wmPowerBroadcast = 0x0218
	wmDeviceChange   = 0x0219
	wmWTSSession     = 0x02B1
	wmQueryEndSess   = 0x0011
	wmApp            = 0x8000
	wmTray           = wmApp + 1
	wmLButtonUp      = 0x0202
	wmLButtonDbl     = 0x0203
	wmRButtonUp      = 0x0205
	pbtResumeAuto    = 0x0012
	pbtResumeSuspend = 0x0007
	pbtSuspend       = 0x0004
	pbtSettingChange = 0x8013

	dbtDevnodesChanged = 0x0007
	dbtArrival         = 0x8000
	dbtRemoveComplete  = 0x8004
	dbtTypeInterface   = 5

	wtsLock   = 0x7
	wtsUnlock = 0x8

	nimAdd    = 0
	nimModify = 1
	nimDelete = 2
	nifMsg    = 0x1
	nifIcon   = 0x2
	nifTip    = 0x4
	nifInfo   = 0x10

	appIconID = 2 // the icon group's resource ID ("#2" in build/winres.json)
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
	// OnSuspend runs synchronously before the PC sleeps (Windows allows
	// about 2 seconds); OnDisplay reports monitors off (false) / on (true);
	// OnLock reports the session being locked / unlocked; OnDevice reports
	// USB arrivals (removed=false) and removals with the interface path, and
	// "" for "something changed".
	OnSuspend func()
	OnDisplay func(on bool)
	OnLock    func(locked bool)
	OnDevice  func(path string, removed bool)

	iconMu     sync.Mutex // guards hwnd, icon and iconShown: other goroutines notify, quit and remove the icon
	hwnd       windows.HWND
	icon       windows.Handle
	iconShown  bool
	taskbarMsg uint32
	powerReg   uintptr
	devReg     uintptr
	lastResume time.Time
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
	t.iconMu.Lock()
	defer t.iconMu.Unlock()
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
	icon := appIcon(smCxSmIcon)
	t.iconMu.Lock()
	t.icon = icon
	t.iconMu.Unlock()
	t.taskbarMsg = uint32(must(pRegisterWindowMsg.Call(uintptr(unsafe.Pointer(u16("TaskbarCreated"))))))

	cls := u16("PhosphorTray")
	wc := wndClassEx{WndProc: windows.NewCallback(t.wndProc), Instance: windows.Handle(inst), ClassName: cls}
	wc.Size = uint32(unsafe.Sizeof(wc))
	pRegisterClassEx.Call(uintptr(unsafe.Pointer(&wc)))
	h, _, _ := pCreateWindowEx.Call(0, uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(u16("Phosphor"))), 0, 0, 0, 0, 0, 0, 0, inst, 0)
	t.iconMu.Lock()
	t.hwnd = windows.HWND(h)
	t.iconMu.Unlock()
	t.addIcon()
	t.registerNotifications()
	defer t.unregisterNotifications()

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

const (
	smCxIcon   = 11 // SM_CXICON: taskbar and Alt+Tab
	smCxSmIcon = 49 // SM_CXSMICON: tray and title bar
)

// appIcon loads Phosphor's icon at the size Windows uses for metric at the
// screen's scale (16 px at 100%, 24 at 150%, 32 at 200%...). Asking for the
// exact size makes Windows pick the matching image from the icon, each of
// which is drawn for its size, instead of shrinking a big one into a blur.
func appIcon(metric uintptr) windows.Handle {
	size, _, _ := pGetSystemMetrics.Call(metric)
	if pGetDpiForSystem.Find() == nil && pGetSysMetricsForDpi.Find() == nil {
		dpi, _, _ := pGetDpiForSystem.Call()
		if s, _, _ := pGetSysMetricsForDpi.Call(metric, dpi); s != 0 {
			size = s
		}
	}
	inst, _, _ := pGetModuleHandle.Call(0)
	icon, _, _ := pLoadImage.Call(inst, appIconID, 1 /*IMAGE_ICON*/, size, size, 0)
	if icon == 0 {
		icon, _, _ = pLoadIcon.Call(0, 32512) // IDI_APPLICATION
	}
	return windows.Handle(icon)
}

// setWindowIcons gives a window Phosphor's icon at the title bar's size and
// the taskbar's, each from its own image.
func setWindowIcons(hwnd uintptr) {
	const wmSetIcon, iconSmall, iconBig = 0x80, 0, 1
	pSendMessage.Call(hwnd, wmSetIcon, iconSmall, uintptr(appIcon(smCxSmIcon)))
	pSendMessage.Call(hwnd, wmSetIcon, iconBig, uintptr(appIcon(smCxIcon)))
}

func (t *Tray) addIcon() {
	t.iconMu.Lock()
	defer t.iconMu.Unlock()
	pShellNotifyIcon.Call(nimAdd, uintptr(unsafe.Pointer(t.nid())))
	t.iconShown = true
}

// RemoveIcon deletes the notification icon now. Safe from any goroutine and
// safe to call twice; used on exit, at session end and before a crash, so
// no "ghost" icon is left behind in the notification area.
func (t *Tray) RemoveIcon() {
	t.iconMu.Lock()
	defer t.iconMu.Unlock()
	if !t.iconShown || t.hwnd == 0 {
		return
	}
	pShellNotifyIcon.Call(nimDelete, uintptr(unsafe.Pointer(t.nid())))
	t.iconShown = false
}

// registerNotifications asks Windows for display on/off, session lock and
// USB device arrival/removal messages on the tray window.
func (t *Tray) registerNotifications() {
	r, _, _ := pRegisterPowerSettingNotification.Call(uintptr(t.hwnd), uintptr(unsafe.Pointer(&guidConsoleDisplayState)), 0 /*DEVICE_NOTIFY_WINDOW_HANDLE*/)
	t.powerReg = r
	f := devBroadcastDeviceInterface{DeviceType: dbtTypeInterface, ClassGUID: guidUSBDevice}
	f.Size = uint32(unsafe.Sizeof(f))
	r, _, _ = pRegisterDeviceNotification.Call(uintptr(t.hwnd), uintptr(unsafe.Pointer(&f)), 0 /*DEVICE_NOTIFY_WINDOW_HANDLE*/)
	t.devReg = r
	if pWTSRegisterSessionNotification.Find() == nil {
		pWTSRegisterSessionNotification.Call(uintptr(t.hwnd), 0 /*NOTIFY_FOR_THIS_SESSION*/)
	}
}

func (t *Tray) unregisterNotifications() {
	if t.powerReg != 0 {
		pUnregisterPowerSettingNotification.Call(t.powerReg)
	}
	if t.devReg != 0 {
		pUnregisterDeviceNotification.Call(t.devReg)
	}
	if pWTSUnRegisterSessionNotification.Find() == nil {
		pWTSUnRegisterSessionNotification.Call(uintptr(t.hwnd))
	}
}

// Quit removes the icon and stops Run.
func (t *Tray) Quit() {
	t.iconMu.Lock()
	h := t.hwnd
	t.iconMu.Unlock()
	if h != 0 {
		pPostMessage.Call(uintptr(h), wmClose, 0, 0)
	}
}

func must(r, _ uintptr, _ error) uintptr { return r }

// lparamPtr turns a message's LPARAM into the pointer Windows put there. The
// memory belongs to Windows and stays valid while the message is handled.
func lparamPtr(lp uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&lp)) }

func (t *Tray) wndProc(hwnd windows.HWND, m uint32, wp, lp uintptr) uintptr {
	switch {
	case m == wmTray:
		switch lp & 0xFFFF {
		case wmLButtonUp, wmLButtonDbl:
			if t.OnOpen != nil {
				safeGo("tray open", t.OnOpen)
			}
		case wmRButtonUp:
			t.menu()
		}
		return 0
	case m == t.taskbarMsg && m != 0: // Explorer restarted: re-add the icon
		t.addIcon()
		return 0
	case m == wmPowerBroadcast:
		switch wp {
		case pbtSuspend:
			// Must finish before returning: Windows suspends right after.
			if t.OnSuspend != nil {
				t.OnSuspend()
			}
		case pbtResumeAuto, pbtResumeSuspend:
			// Windows sends both after a user-initiated wake; act once.
			if time.Since(t.lastResume) > 10*time.Second && t.OnResume != nil {
				t.lastResume = time.Now()
				safeGo("resume", t.OnResume)
			}
		case pbtSettingChange:
			if lp != 0 && t.OnDisplay != nil {
				ps := (*powerBroadcastSetting)(lparamPtr(lp))
				if ps.PowerSetting == guidConsoleDisplayState && ps.DataLength >= 4 {
					state := *(*uint32)(unsafe.Pointer(&ps.Data[0])) // 0 off, 1 on, 2 dimmed
					safeGo("display state", func() { t.OnDisplay(state != 0) })
				}
			}
		}
		return 1
	case m == wmDeviceChange:
		if t.OnDevice != nil {
			switch wp {
			case dbtDevnodesChanged:
				safeGo("device change", func() { t.OnDevice("", false) })
			case dbtArrival, dbtRemoveComplete:
				if lp != 0 {
					hdr := (*devBroadcastHdr)(lparamPtr(lp))
					if hdr.DeviceType == dbtTypeInterface {
						d := (*devBroadcastDeviceInterface)(lparamPtr(lp))
						n := (int(d.Size) - int(unsafe.Offsetof(d.Name))) / 2
						path := ""
						if n > 0 && n < 4096 {
							path = windows.UTF16ToString(unsafe.Slice(&d.Name[0], n))
						}
						safeGo("device change", func() { t.OnDevice(path, wp == dbtRemoveComplete) })
					}
				}
			}
		}
		return 1
	case m == wmWTSSession:
		if t.OnLock != nil && (wp == wtsLock || wp == wtsUnlock) {
			safeGo("session lock", func() { t.OnLock(wp == wtsLock) })
		}
		return 0
	case m == wmEndSession:
		if wp != 0 {
			// Windows is logging off or shutting down: this process may be
			// killed as soon as we return, so clean up synchronously.
			t.RemoveIcon()
			if t.OnExit != nil {
				t.OnExit()
			}
		}
		return 0
	case m == wmClose:
		t.RemoveIcon()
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
			safeGo("tray menu", f)
		}
	}
}

func messageBox(title, text string) {
	pMessageBox.Call(0, uintptr(unsafe.Pointer(u16(text))), uintptr(unsafe.Pointer(u16(title))), 0x40 /*MB_ICONINFORMATION*/)
}

// askYesNo reports whether the user chose Yes.
func askYesNo(title, text string) bool {
	r, _, _ := pMessageBox.Call(0, uintptr(unsafe.Pointer(u16(text))), uintptr(unsafe.Pointer(u16(title))), 0x4|0x30 /*MB_YESNO|MB_ICONWARNING*/)
	return r == 6 // IDYES
}
