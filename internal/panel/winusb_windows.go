//go:build windows

package panel

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/Expos-AI/phosphor/internal/logx"
)

var (
	modWinUSB         = windows.NewLazySystemDLL("winusb.dll")
	procInitialize    = modWinUSB.NewProc("WinUsb_Initialize")
	procFree          = modWinUSB.NewProc("WinUsb_Free")
	procWritePipe     = modWinUSB.NewProc("WinUsb_WritePipe")
	procReadPipe      = modWinUSB.NewProc("WinUsb_ReadPipe")
	procSetPipePolicy = modWinUSB.NewProc("WinUsb_SetPipePolicy")
	procResetPipe     = modWinUSB.NewProc("WinUsb_ResetPipe")
	procAbortPipe     = modWinUSB.NewProc("WinUsb_AbortPipe")

	modCfgMgr          = windows.NewLazySystemDLL("cfgmgr32.dll")
	procLocateDevNode  = modCfgMgr.NewProc("CM_Locate_DevNodeW")
	procDisableDevNode = modCfgMgr.NewProc("CM_Disable_DevNode")
	procEnableDevNode  = modCfgMgr.NewProc("CM_Enable_DevNode")
	procReenumerate    = modCfgMgr.NewProc("CM_Reenumerate_DevNode")
	procQueryRemove    = modCfgMgr.NewProc("CM_Query_And_Remove_SubTreeW")
	procUninstallNode  = modCfgMgr.NewProc("CM_Uninstall_DevNode")
)

// GUID_DEVINTERFACE_USB_DEVICE
var guidUSBDevice = windows.GUID{Data1: 0xA5DCBF10, Data2: 0x6530, Data3: 0x11D2,
	Data4: [8]byte{0x90, 0x1F, 0x00, 0xC0, 0x4F, 0xB9, 0x51, 0xED}}

const (
	pipeTransferTimeout = 0x03
	dnHasProblem        = 0x00000400
	cmDisableUINotOK    = 0x00000004
	cmLocateNormal      = 0
	cmReenumSynchronous = 0x00000001
	cmRemoveUINotOK     = 0x00000001
	cmRemoveNoRestart   = 0x00000002
)

// WinUSB is the Windows backend. The panel is bound to Microsoft's in-box
// WinUSB driver (Device Manager shows "USBDISPLAY", manufacturer "WinUsb
// Device"), so no extra driver or DLL is needed.
type WinUSB struct{}

func NewBackend() Backend { return WinUSB{} }

func (WinUSB) Find() ([]DeviceRef, error) {
	// Enumerate device nodes rather than interfaces: a panel whose driver
	// failed to start (yellow warning in Device Manager) has no interface,
	// and we need to see it to repair it.
	want := strings.ToUpper(fmt.Sprintf("VID_%04X&PID_%04X", VendorID, ProductID))
	set, err := windows.SetupDiGetClassDevsEx(nil, "USB", 0, windows.DIGCF_ALLCLASSES|windows.DIGCF_PRESENT, 0, "")
	if err != nil {
		return nil, err
	}
	defer set.Close()
	var out []DeviceRef
	for i := 0; ; i++ {
		data, err := set.EnumDeviceInfo(i)
		if err != nil {
			if errors.Is(err, windows.ERROR_NO_MORE_ITEMS) {
				break
			}
			continue
		}
		id, err := set.DeviceInstanceID(data)
		if err != nil || !strings.Contains(strings.ToUpper(id), want) {
			continue
		}
		ref := DeviceRef{InstanceID: id}
		var st, prob uint32
		if windows.CM_Get_DevNode_Status(&st, &prob, data.DevInst, 0) == nil && st&dnHasProblem != 0 {
			ref.Problem = prob
			if ref.Problem == 0 {
				ref.Problem = 999
			}
		}
		if paths, err := windows.CM_Get_Device_Interface_List(id, &guidUSBDevice, windows.CM_GET_DEVICE_INTERFACE_LIST_PRESENT); err == nil {
			for _, p := range paths {
				if p != "" {
					ref.Path = p
					break
				}
			}
		}
		out = append(out, ref)
	}
	return out, nil
}

// \\?\usb#vid_87ad&pid_70db#0596...#{guid} -> USB\VID_87AD&PID_70DB\0596...
func instanceFromPath(p string) string {
	s := strings.TrimPrefix(p, `\\?\`)
	if i := strings.LastIndex(s, "#{"); i >= 0 {
		s = s[:i]
	}
	parts := strings.Split(s, "#")
	for i := range parts[:min(2, len(parts))] {
		parts[i] = strings.ToUpper(parts[i])
	}
	return strings.Join(parts, `\`)
}

func (b WinUSB) Open(ref DeviceRef) (Transport, error) {
	t, err := openPath(ref.Path)
	if err == nil {
		return t, nil
	}
	// Some WinUSB installs only accept the driver-specific interface GUID
	// published under the device's registry key.
	for _, g := range interfaceGUIDs(ref.InstanceID) {
		paths, lerr := windows.CM_Get_Device_Interface_List(ref.InstanceID, &g, windows.CM_GET_DEVICE_INTERFACE_LIST_PRESENT)
		if lerr != nil {
			continue
		}
		for _, p := range paths {
			if t, err2 := openPath(p); err2 == nil {
				return t, nil
			}
		}
	}
	return nil, err
}

func interfaceGUIDs(instance string) []windows.GUID {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Enum\`+instance+`\Device Parameters`, registry.QUERY_VALUE)
	if err != nil {
		return nil
	}
	defer k.Close()
	var strs []string
	if v, _, err := k.GetStringsValue("DeviceInterfaceGUIDs"); err == nil {
		strs = v
	}
	if v, _, err := k.GetStringValue("DeviceInterfaceGUID"); err == nil {
		strs = append(strs, v)
	}
	var out []windows.GUID
	for _, s := range strs {
		if g, err := windows.GUIDFromString(s); err == nil {
			out = append(out, g)
		}
	}
	return out
}

func openPath(path string) (*winusbTransport, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			// Either another program holds it (TRCC's USBLCDNEW.exe) or the
			// device's driver is in a bad state; the watchdog repairs the latter.
			return nil, fmt.Errorf("Windows denied access to the panel (another program holds it, or its driver is stuck): %w", err)
		}
		return nil, fmt.Errorf("CreateFile: %w", err)
	}
	var wh uintptr
	r, _, e := procInitialize.Call(uintptr(h), uintptr(unsafe.Pointer(&wh)))
	if r == 0 {
		windows.CloseHandle(h)
		return nil, fmt.Errorf("WinUsb_Initialize: %w", e)
	}
	logx.Debug("winusb: opened %s", path)
	return &winusbTransport{file: h, usb: wh, timeouts: map[byte]uint32{}}, nil
}

type winusbTransport struct {
	mu       sync.Mutex
	file     windows.Handle
	usb      uintptr
	timeouts map[byte]uint32
	closed   bool
}

func (t *winusbTransport) setTimeout(ep byte, d time.Duration) {
	ms := uint32(d / time.Millisecond)
	if t.timeouts[ep] == ms {
		return
	}
	procSetPipePolicy.Call(t.usb, uintptr(ep), pipeTransferTimeout, 4, uintptr(unsafe.Pointer(&ms)))
	t.timeouts[ep] = ms
}

func (t *winusbTransport) Write(ep byte, data []byte, timeout time.Duration) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return 0, errors.New("closed")
	}
	t.setTimeout(ep, timeout)
	var n uint32
	var ptr uintptr
	var dummy byte
	if len(data) > 0 {
		ptr = uintptr(unsafe.Pointer(&data[0]))
	} else {
		ptr = uintptr(unsafe.Pointer(&dummy)) // zero-length packet
	}
	r, _, e := procWritePipe.Call(t.usb, uintptr(ep), ptr, uintptr(len(data)), uintptr(unsafe.Pointer(&n)), 0)
	if r == 0 {
		return int(n), fmt.Errorf("WinUsb_WritePipe: %w", e)
	}
	return int(n), nil
}

func (t *winusbTransport) Read(ep byte, size int, timeout time.Duration) ([]byte, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, errors.New("closed")
	}
	t.setTimeout(ep, timeout)
	buf := make([]byte, size)
	var n uint32
	r, _, e := procReadPipe.Call(t.usb, uintptr(ep), uintptr(unsafe.Pointer(&buf[0])), uintptr(size), uintptr(unsafe.Pointer(&n)), 0)
	if r == 0 {
		return nil, fmt.Errorf("WinUsb_ReadPipe: %w", e)
	}
	return buf[:n], nil
}

func (t *winusbTransport) ResetPipes() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil
	}
	for _, ep := range []byte{EPOut, EPIn} {
		procAbortPipe.Call(t.usb, uintptr(ep))
		procResetPipe.Call(t.usb, uintptr(ep))
	}
	return nil
}

func (t *winusbTransport) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil
	}
	t.closed = true
	procFree.Call(t.usb)
	return windows.CloseHandle(t.file)
}

func locate(instance string) (uint32, error) {
	var inst uint32
	var p *uint16
	if instance != "" {
		var err error
		if p, err = windows.UTF16PtrFromString(instance); err != nil {
			return 0, err
		}
	}
	r, _, _ := procLocateDevNode.Call(uintptr(unsafe.Pointer(&inst)), uintptr(unsafe.Pointer(p)), cmLocateNormal)
	if r != 0 {
		return 0, fmt.Errorf("CM_Locate_DevNode(%q) = CR %d", instance, r)
	}
	return inst, nil
}

func (WinUSB) RestartDevice(ref DeviceRef) error {
	inst, err := locate(ref.InstanceID)
	if err != nil {
		return err
	}
	if r, _, _ := procDisableDevNode.Call(uintptr(inst), cmDisableUINotOK); r != 0 {
		return fmt.Errorf("CM_Disable_DevNode = CR %d (needs administrator)", r)
	}
	time.Sleep(700 * time.Millisecond)
	if r, _, _ := procEnableDevNode.Call(uintptr(inst), 0); r != 0 {
		return fmt.Errorf("CM_Enable_DevNode = CR %d", r)
	}
	return nil
}

// Reinstall does what "Uninstall device" + "Scan for hardware changes" does
// in Device Manager: remove the device node (the WinUSB driver package
// stays installed) and re-enumerate, so Windows sets it up from scratch.
func (b WinUSB) Reinstall(ref DeviceRef) error {
	err := pnputil("/remove-device", ref.InstanceID)
	if err != nil {
		logx.Debug("winusb: pnputil /remove-device: %v; using the configuration manager API", err)
		err = removeDevNode(ref.InstanceID)
	}
	if err != nil {
		return err
	}
	time.Sleep(time.Second)
	if perr := pnputil("/scan-devices"); perr != nil {
		return b.Rescan()
	}
	return nil
}

func pnputil(args ...string) error {
	cmd := exec.Command("pnputil.exe", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func removeDevNode(instance string) error {
	inst, err := locate(instance)
	if err != nil {
		return err
	}
	var veto uint32
	name := make([]uint16, 260)
	r, _, _ := procQueryRemove.Call(uintptr(inst), uintptr(unsafe.Pointer(&veto)), uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)), cmRemoveNoRestart|cmRemoveUINotOK)
	if r != 0 {
		return fmt.Errorf("device removal refused (CR %d, veto %d by %s)", r, veto, windows.UTF16ToString(name))
	}
	if r, _, _ := procUninstallNode.Call(uintptr(inst), 0); r != 0 {
		return fmt.Errorf("CM_Uninstall_DevNode = CR %d", r)
	}
	return nil
}

func (WinUSB) Rescan() error {
	root, err := locate("")
	if err != nil {
		return err
	}
	if r, _, _ := procReenumerate.Call(uintptr(root), cmReenumSynchronous); r != 0 {
		return fmt.Errorf("CM_Reenumerate_DevNode = CR %d", r)
	}
	return nil
}
