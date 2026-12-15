//go:build windows

package panel

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/Expos-AI/phosphor/internal/logx"
	"github.com/Expos-AI/phosphor/internal/secdir"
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
	procSetPowerPol   = modWinUSB.NewProc("WinUsb_SetPowerPolicy")
	procQueryIface    = modWinUSB.NewProc("WinUsb_QueryInterfaceSettings")
	procQueryPipe     = modWinUSB.NewProc("WinUsb_QueryPipe")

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

	// Device enumeration stops after this many failed entries in a row, so
	// an error that isn't "no more items" can't keep the loop going forever.
	maxEnumErrors = 16

	// Windows' device installation can stall (a driver that never finishes
	// starting, a port that stopped answering) and none of its calls has a
	// timeout of its own.
	pnputilTimeout = 30 * time.Second
	cmTimeout      = 20 * time.Second
)

// WinUSB is the Windows backend. Despite the name it covers every bus a
// supported screen can be on: WinUSB, HID and USB mass storage, all through
// drivers that ship with Windows.
type WinUSB struct{}

func NewBackend() Backend { return WinUSB{} }

func (WinUSB) Find() ([]DeviceRef, error) {
	// Enumerate device nodes rather than interfaces: a panel whose driver
	// failed to start (yellow warning in Device Manager) has no interface,
	// and we need to see it to repair it.
	set, err := windows.SetupDiGetClassDevsEx(nil, "USB", 0, windows.DIGCF_ALLCLASSES|windows.DIGCF_PRESENT, 0, "")
	if err != nil {
		return nil, err
	}
	defer set.Close()
	var out []DeviceRef
	children := map[string][]string{} // VID/PID -> interface instance ids
	var disks map[string]string
	for i, bad := 0, 0; bad < maxEnumErrors; i++ {
		data, err := set.EnumDeviceInfo(i)
		if err != nil {
			if errors.Is(err, windows.ERROR_NO_MORE_ITEMS) {
				break
			}
			bad++
			continue
		}
		bad = 0
		id, err := set.DeviceInstanceID(data)
		if err != nil {
			continue
		}
		vid, pid, ok := ParseUSBID(id)
		if !ok {
			continue
		}
		m := Lookup(vid, pid)
		if m == nil {
			continue
		}
		if strings.Contains(strings.ToUpper(id), "&MI_") {
			children[m.HardwareID()] = append(children[m.HardwareID()], id)
			continue
		}
		ref := DeviceRef{InstanceID: id, Model: m}
		var st, prob uint32
		if windows.CM_Get_DevNode_Status(&st, &prob, data.DevInst, 0) == nil && st&dnHasProblem != 0 {
			ref.Problem = prob
			if ref.Problem == 0 {
				ref.Problem = 999
			}
		}
		switch m.Bus {
		case BusWinUSB:
			ref.Path = usbDevicePath(id)
		case BusHID, BusHIDBulk, BusMSDisplay:
			ref.HIDPath = first(hidPaths(vid, pid))
		case BusHIDOrWinUSB:
			if ref.HIDPath = first(hidPaths(vid, pid)); ref.HIDPath == "" {
				ref.Path = usbDevicePath(id)
			}
		case BusSCSI:
			if disks == nil {
				disks = scsiDisks()
			}
			ref.Path = disks[strings.ToUpper(id)]
		}
		out = append(out, ref)
	}
	// NZXT: the image pipe is a WinUSB interface on a child node.
	for i := range out {
		if out[i].Model.Bus != BusHIDBulk {
			continue
		}
		for _, child := range children[out[i].Model.HardwareID()] {
			if p := winusbInterfacePath(child); p != "" {
				out[i].BulkPath = p
				break
			}
		}
	}
	return out, nil
}

func first(s []string) string {
	if len(s) == 0 {
		return ""
	}
	return s[0]
}

func usbDevicePath(instance string) string {
	paths, err := windows.CM_Get_Device_Interface_List(instance, &guidUSBDevice, windows.CM_GET_DEVICE_INTERFACE_LIST_PRESENT)
	if err == nil {
		for _, p := range paths {
			if p != "" {
				return p
			}
		}
	}
	return winusbInterfacePath(instance)
}

// winusbInterfacePath finds a WinUSB interface published under a device's
// registry key (DeviceInterfaceGUIDs).
func winusbInterfacePath(instance string) string {
	for _, g := range interfaceGUIDs(instance) {
		paths, err := windows.CM_Get_Device_Interface_List(instance, &g, windows.CM_GET_DEVICE_INTERFACE_LIST_PRESENT)
		if err != nil {
			continue
		}
		for _, p := range paths {
			if p != "" {
				return p
			}
		}
	}
	return ""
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
	bus := BusWinUSB
	if ref.Model != nil {
		bus = ref.Model.Bus
	}
	switch bus {
	case BusSCSI:
		if ref.Path == "" {
			return nil, errors.New("the screen's drive hasn't appeared in Windows yet")
		}
		return openSCSI(ref.Path)
	case BusHID:
		return openHID(hidPaths(ref.Model.VID, ref.Model.PID), 1)
	case BusHIDOrWinUSB:
		if ref.HIDPath != "" {
			return openHID(hidPaths(ref.Model.VID, ref.Model.PID), 1)
		}
	case BusMSDisplay:
		return openMSD(ref)
	case BusHIDBulk:
		if ref.BulkPath == "" {
			return nil, errors.New("the screen's image interface isn't available (close the vendor's software, or replug the cooler)")
		}
		h, err := openHID(hidPaths(ref.Model.VID, ref.Model.PID), 1)
		if err != nil {
			return nil, err
		}
		bt, err := openPath(ref.BulkPath)
		if err != nil {
			h.Close()
			return nil, err
		}
		return &hidBulk{hid: h, bulk: bt}, nil
	}
	t, err := openPath(ref.Path)
	if err == nil {
		return t, nil
	}
	// Some WinUSB installs only accept the driver-specific interface GUID
	// published under the device's registry key.
	if p := winusbInterfacePath(ref.InstanceID); p != "" {
		if t, err2 := openPath(p); err2 == nil {
			return t, nil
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
			return nil, fmt.Errorf("Windows denied access to the screen; another program (usually TRCC) holds it (%w): %w", ErrBusy, err)
		}
		return nil, wrapGoneOpen("CreateFile", err)
	}
	var wh uintptr
	r, _, e := procInitialize.Call(uintptr(h), uintptr(unsafe.Pointer(&wh)))
	if r == 0 {
		windows.CloseHandle(h)
		return nil, wrapGoneOpen("WinUsb_Initialize", e)
	}
	// Never let WinUSB selectively suspend the screen while Phosphor has it
	// open: a suspended panel has to be woken before every frame, and some
	// controllers don't come back cleanly. (Only matters when the driver's
	// INF enables idle suspend; harmless otherwise.)
	const autoSuspend = 0x81
	off := byte(0)
	if r, _, e := procSetPowerPol.Call(wh, autoSuspend, 1, uintptr(unsafe.Pointer(&off))); r == 0 {
		logx.Debug("winusb: could not turn off selective suspend: %v", e)
	}
	t := &winusbTransport{file: h, usb: wh, timeouts: map[byte]uint32{}}
	t.outs, t.ins = queryPipes(wh)
	logx.Debug("winusb: opened %s (OUT pipes %x, IN pipes %x)", path, t.outs, t.ins)
	return t, nil
}

// queryPipes lists the bulk/interrupt endpoints interface 0 really exposes.
// Drivers pass the endpoint their protocol documents, but some panels put it
// elsewhere: the Trofeo Vision 9.16 (0416:5408) talks on EP 0x09, not 0x01,
// and WinUSB answers a pipe that doesn't exist with ERROR_INVALID_PARAMETER.
func queryPipes(wh uintptr) (outs, ins []byte) {
	var desc [9]byte // USB_INTERFACE_DESCRIPTOR
	if r, _, _ := procQueryIface.Call(wh, 0, uintptr(unsafe.Pointer(&desc[0]))); r == 0 {
		return nil, nil
	}
	for i := 0; i < int(desc[4]); i++ { // bNumEndpoints
		var pi struct { // WINUSB_PIPE_INFORMATION
			PipeType          int32
			PipeID            byte
			MaximumPacketSize uint16
			Interval          byte
		}
		if r, _, _ := procQueryPipe.Call(wh, 0, uintptr(i), uintptr(unsafe.Pointer(&pi))); r == 0 {
			continue
		}
		if pi.PipeID&0x80 != 0 {
			ins = append(ins, pi.PipeID)
		} else {
			outs = append(outs, pi.PipeID)
		}
	}
	return outs, ins
}

// pipe maps the endpoint a driver asked for onto one the device has: the same
// one when it exists, otherwise the first endpoint in the same direction.
func (t *winusbTransport) pipe(ep byte) byte {
	list := t.outs
	if ep&0x80 != 0 {
		list = t.ins
	}
	if len(list) == 0 {
		return ep
	}
	for _, p := range list {
		if p == ep {
			return ep
		}
	}
	if !t.remapLogged[ep] {
		if t.remapLogged == nil {
			t.remapLogged = map[byte]bool{}
		}
		t.remapLogged[ep] = true
		logx.Info("winusb: endpoint 0x%02x not on this device, using 0x%02x", ep, list[0])
	}
	return list[0]
}

type winusbTransport struct {
	mu       sync.Mutex
	file     windows.Handle
	usb      uintptr
	timeouts map[byte]uint32
	closed   bool

	closeMu sync.Mutex   // one Close at a time
	shut    bool         // Close has finished (under closeMu)
	closing atomic.Bool  // Close has started: no new transfers
	busy    atomic.Int32 // pipe with a transfer in flight, |0x100; 0 = none

	outs, ins   []byte        // endpoints the device really has (nil = unknown)
	remapLogged map[byte]bool // endpoints already reported as remapped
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
	if t.closed || t.closing.Load() {
		return 0, errClosed
	}
	ep = t.pipe(ep)
	t.setTimeout(ep, timeout)
	var n uint32
	var dummy byte
	p := &dummy // zero-length packet
	if len(data) > 0 {
		p = &data[0]
	}
	t.busy.Store(int32(ep) | 0x100)
	defer t.busy.Store(0)
	// The pointer is converted in the call itself: only there does Go keep
	// the buffer alive and in place for the duration of the call.
	r, _, e := procWritePipe.Call(t.usb, uintptr(ep), uintptr(unsafe.Pointer(p)), uintptr(len(data)), uintptr(unsafe.Pointer(&n)), 0)
	if r == 0 {
		return int(n), wrapGone("WinUsb_WritePipe", e)
	}
	return int(n), nil
}

// wrapGone tags errors that mean the device left the bus.
func wrapGone(op string, e error) error {
	if errors.Is(e, windows.ERROR_GEN_FAILURE) || errors.Is(e, windows.ERROR_DEVICE_NOT_CONNECTED) ||
		errors.Is(e, windows.ERROR_NO_SUCH_DEVICE) || errors.Is(e, windows.ERROR_BAD_COMMAND) {
		return fmt.Errorf("%s: %w (%w)", op, e, ErrGone)
	}
	return fmt.Errorf("%s: %w", op, e)
}

// wrapGoneOpen tags open errors that mean the device isn't there at this
// moment: between dropping off the bus and coming back, its path still
// resolves in Find but opening it fails. The link waits for that instead of
// restarting the device.
func wrapGoneOpen(op string, e error) error {
	if errors.Is(e, windows.ERROR_FILE_NOT_FOUND) || errors.Is(e, windows.ERROR_GEN_FAILURE) ||
		errors.Is(e, windows.ERROR_DEVICE_NOT_CONNECTED) || errors.Is(e, windows.ERROR_NO_SUCH_DEVICE) {
		return fmt.Errorf("%s: %w (%w)", op, e, ErrGone)
	}
	return fmt.Errorf("%s: %w", op, e)
}

func (t *winusbTransport) Read(ep byte, size int, timeout time.Duration) ([]byte, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.closing.Load() {
		return nil, errClosed
	}
	if size <= 0 {
		return nil, nil
	}
	ep = t.pipe(ep)
	t.setTimeout(ep, timeout)
	buf := make([]byte, size)
	var n uint32
	t.busy.Store(int32(ep) | 0x100)
	defer t.busy.Store(0)
	r, _, e := procReadPipe.Call(t.usb, uintptr(ep), uintptr(unsafe.Pointer(&buf[0])), uintptr(size), uintptr(unsafe.Pointer(&n)), 0)
	if r == 0 {
		return nil, wrapGone("WinUsb_ReadPipe", e)
	}
	return buf[:n], nil
}

func (t *winusbTransport) ResetPipes() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil
	}
	for ep := range t.timeouts {
		procAbortPipe.Call(t.usb, uintptr(ep))
		procResetPipe.Call(t.usb, uintptr(ep))
	}
	return nil
}

func (t *winusbTransport) Close() error {
	t.closeMu.Lock()
	defer t.closeMu.Unlock()
	if t.shut {
		return nil
	}
	// A transfer in flight holds mu until its timeout. Abort it, so that
	// closing under an interrupted handshake doesn't wait that long.
	t.closing.Store(true)
	for !t.mu.TryLock() {
		if ep := t.busy.Load(); ep != 0 {
			procAbortPipe.Call(t.usb, uintptr(byte(ep)))
		}
		time.Sleep(10 * time.Millisecond)
	}
	defer t.mu.Unlock()
	t.shut = true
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
		return 0, fmt.Errorf("CM_Locate_DevNode(%q) = %s", instance, crText(r))
	}
	return inst, nil
}

var (
	stuckMu sync.Mutex
	stuck   = map[string]bool{} // bounded calls Windows hasn't returned from
)

// bounded runs a device-installation call that may never return and stops
// waiting for it after d. Such a call can't be cancelled, so its goroutine is
// left behind until Windows answers; until then the same call isn't started
// again, or every retry would park one more goroutine behind the same stall.
func bounded(name string, d time.Duration, f func() error) error {
	stuckMu.Lock()
	if stuck[name] {
		stuckMu.Unlock()
		return fmt.Errorf("%s: Windows still hasn't answered the previous attempt", name)
	}
	stuck[name] = true
	stuckMu.Unlock()
	done := make(chan error, 1)
	go func() {
		err := f()
		stuckMu.Lock()
		delete(stuck, name)
		stuckMu.Unlock()
		done <- err
	}()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case err := <-done:
		return err
	case <-t.C:
		return fmt.Errorf("%s: no answer from Windows after %v", name, d)
	}
}

func (WinUSB) RestartDevice(ref DeviceRef) error {
	return bounded("restart of "+ref.InstanceID, cmTimeout, func() error {
		inst, err := locate(ref.InstanceID)
		if err != nil {
			return err
		}
		if r, _, _ := procDisableDevNode.Call(uintptr(inst), cmDisableUINotOK); r != 0 {
			return fmt.Errorf("CM_Disable_DevNode = %s", crText(r))
		}
		time.Sleep(700 * time.Millisecond)
		if r, _, _ := procEnableDevNode.Call(uintptr(inst), 0); r != 0 {
			return fmt.Errorf("CM_Enable_DevNode = %s", crText(r))
		}
		return nil
	})
}

// Reinstall does what "Uninstall device" + "Scan for hardware changes" does
// in Device Manager: remove the device node (the WinUSB driver package
// stays installed) and re-enumerate, so Windows sets it up from scratch.
func (b WinUSB) Reinstall(ref DeviceRef) error {
	err := pnputil("/remove-device", ref.InstanceID)
	if err != nil {
		logx.Debug("winusb: pnputil /remove-device: %v; using the configuration manager API", err)
		if cerr := removeDevNode(ref.InstanceID); cerr != nil {
			err = fmt.Errorf("%w; then %w", err, cerr)
		} else {
			err = nil
		}
	}
	// Scan even when the removal reported an error: it may have gone through
	// all the same, and a removed device that is never scanned for stays
	// gone until the next replug.
	time.Sleep(time.Second)
	if perr := pnputil("/scan-devices"); perr != nil {
		logx.Debug("winusb: pnputil /scan-devices: %v; using the configuration manager API", perr)
		if rerr := b.Rescan(); err == nil {
			err = rerr
		}
	}
	return err
}

// pnputil runs Windows' own pnputil.exe from System32 and gives it
// pnputilTimeout to finish.
func pnputil(args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), pnputilTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, secdir.System("pnputil.exe"), args...)
	cmd.Env = secdir.CleanEnv() // it runs elevated: no PATH or hooks from the user's environment
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	cmd.WaitDelay = 2 * time.Second // don't wait on output a killed pnputil's child still holds open
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return fmt.Errorf("pnputil %s: no result after %v, stopped it", args[0], pnputilTimeout)
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 3010 {
		return nil // ERROR_SUCCESS_REBOOT_REQUIRED: done, Windows would like a reboot
	}
	return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
}

func removeDevNode(instance string) error {
	return bounded("removal of "+instance, cmTimeout, func() error {
		inst, err := locate(instance)
		if err != nil {
			return err
		}
		var veto uint32
		name := make([]uint16, 260)
		r, _, _ := procQueryRemove.Call(uintptr(inst), uintptr(unsafe.Pointer(&veto)), uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)), cmRemoveNoRestart|cmRemoveUINotOK)
		if r != 0 {
			return fmt.Errorf("device removal refused (%s, veto %d by %s)", crText(r), veto, windows.UTF16ToString(name))
		}
		if r, _, _ := procUninstallNode.Call(uintptr(inst), 0); r != 0 {
			return fmt.Errorf("CM_Uninstall_DevNode = %s", crText(r))
		}
		return nil
	})
}

func (WinUSB) Rescan() error {
	return bounded("USB rescan", cmTimeout, func() error {
		root, err := locate("")
		if err != nil {
			return err
		}
		if r, _, _ := procReenumerate.Call(uintptr(root), cmReenumSynchronous); r != 0 {
			return fmt.Errorf("CM_Reenumerate_DevNode = %s", crText(r))
		}
		return nil
	})
}

// crText names a configuration manager result. Only CR_ACCESS_DENIED means
// missing admin rights; the codes seen in the field with a dropping panel
// (5, 13, 23) mean the device node went away or Windows refused to remove it.
func crText(r uintptr) string {
	name := map[uintptr]string{
		0x05: "invalid device node, the device went away",
		0x0D: "no such device node, the device isn't connected",
		0x13: "failure",
		0x17: "removal vetoed by Windows or another program",
		0x33: "access denied, needs administrator",
	}[r]
	if name == "" {
		return fmt.Sprintf("CR %d", r)
	}
	return fmt.Sprintf("CR %d (%s)", r, name)
}

// FailedPorts finds "Unknown USB Device" nodes (Device Descriptor Request
// Failed, Port Reset Failed, ...) on a USB port where a known panel was last
// seen. A device that fails to enumerate gets a placeholder USB\VID_0000 id,
// so Find can't see the panel while it's stuck like that; this is the node
// Device Manager shows with the yellow warning instead.
func (WinUSB) FailedPorts() ([]DeviceRef, error) {
	set, err := windows.SetupDiGetClassDevsEx(nil, "USB", 0, windows.DIGCF_ALLCLASSES, 0, "")
	if err != nil {
		return nil, err
	}
	defer set.Close()
	type node struct {
		id, loc string
		present bool
		problem uint32
	}
	panelLocs := map[string]bool{}
	var unknown []node
	for i, bad := 0, 0; bad < maxEnumErrors; i++ {
		data, err := set.EnumDeviceInfo(i)
		if err != nil {
			if errors.Is(err, windows.ERROR_NO_MORE_ITEMS) {
				break
			}
			bad++
			continue
		}
		bad = 0
		id, err := set.DeviceInstanceID(data)
		if err != nil {
			continue
		}
		loc := ""
		if v, err := set.DeviceRegistryProperty(data, windows.SPDRP_LOCATION_INFORMATION); err == nil {
			loc, _ = v.(string)
		}
		if loc == "" {
			continue
		}
		up := strings.ToUpper(id)
		if strings.HasPrefix(up, `USB\VID_0000&PID_`) {
			var st, prob uint32
			// Fails with CR_NO_SUCH_DEVINST for nodes that aren't present.
			if windows.CM_Get_DevNode_Status(&st, &prob, data.DevInst, 0) == nil {
				unknown = append(unknown, node{id: id, loc: loc, present: true, problem: prob})
			}
			continue
		}
		if vid, pid, ok := ParseUSBID(id); ok && Lookup(vid, pid) != nil && !strings.Contains(up, "&MI_") {
			panelLocs[loc] = true
		}
	}
	var out []DeviceRef
	for _, n := range unknown {
		if panelLocs[n.loc] {
			p := n.problem
			if p == 0 {
				p = 999
			}
			out = append(out, DeviceRef{InstanceID: n.id, Problem: p})
		}
	}
	return out, nil
}
