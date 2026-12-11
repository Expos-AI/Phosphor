//go:build windows

package panel

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// GUID_DEVINTERFACE_DISK
var guidDisk = windows.GUID{Data1: 0x53F56307, Data2: 0xB6BF, Data3: 0x11D0,
	Data4: [8]byte{0x94, 0xF2, 0x00, 0xA0, 0xC9, 0x1E, 0xFB, 0x8B}}

var (
	procGetParent   = modCfgMgr.NewProc("CM_Get_Parent")
	procGetDeviceID = modCfgMgr.NewProc("CM_Get_Device_IDW")
)

const (
	ioctlSCSIPassThroughDirect = 0x4D014
	ioctlStorageMCNControl     = 0x2D4844
	scsiDataOut                = 0
	scsiDataIn                 = 1
)

func devID(inst uint32) string {
	buf := make([]uint16, 512)
	if r, _, _ := procGetDeviceID.Call(uintptr(inst), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0); r != 0 {
		return ""
	}
	return windows.UTF16ToString(buf)
}

// usbAncestor walks up from a device instance to its USB device and returns
// that instance id ("USB\VID_...\...").
func usbAncestor(instance string) string {
	inst, err := locate(instance)
	if err != nil {
		return ""
	}
	for i := 0; i < 8; i++ {
		var parent uint32
		if r, _, _ := procGetParent.Call(uintptr(unsafe.Pointer(&parent)), uintptr(inst), 0); r != 0 {
			return ""
		}
		id := devID(parent)
		if strings.HasPrefix(strings.ToUpper(id), `USB\VID_`) && !strings.Contains(strings.ToUpper(id), "&MI_") {
			return id
		}
		inst = parent
	}
	return ""
}

// scsiDisks maps USB instance ids (upper case) to the disk interface path
// of the mass-storage device below them.
func scsiDisks() map[string]string {
	out := map[string]string{}
	paths, err := windows.CM_Get_Device_Interface_List("", &guidDisk, windows.CM_GET_DEVICE_INTERFACE_LIST_PRESENT)
	if err != nil {
		return out
	}
	for _, p := range paths {
		if p == "" || !strings.Contains(strings.ToLower(p), "usbstor") {
			continue
		}
		if usb := usbAncestor(instanceFromPath(p)); usb != "" {
			out[strings.ToUpper(usb)] = p
		}
	}
	return out
}

type sptd struct {
	Length             uint16
	ScsiStatus         uint8
	PathID             uint8
	TargetID           uint8
	Lun                uint8
	CdbLength          uint8
	SenseInfoLength    uint8
	DataIn             uint8
	DataTransferLength uint32
	TimeOutValue       uint32
	DataBuffer         uintptr
	SenseInfoOffset    uint32
	Cdb                [16]uint8
}

type sptdWithSense struct {
	s     sptd
	sense [32]byte
}

type scsiTransport struct {
	mu   sync.Mutex
	h    windows.Handle
	mcn  windows.Handle // no-access handle holding Windows' media polling off
	bufs map[int][]byte

	closeMu sync.Mutex  // one Close at a time
	shut    bool        // Close has finished (under closeMu)
	closing atomic.Bool // Close has started: no new commands
}

func openSCSI(path string) (*scsiTransport, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			return nil, fmt.Errorf("Windows denied access to the screen's drive; TRCC may hold it (%w): %w", ErrBusy, err)
		}
		return nil, wrapGoneOpen("open drive", err)
	}
	t := &scsiTransport{h: h, bufs: map[int][]byte{}}
	// Stop Windows asking the "drive" for media once a second; those polls
	// occasionally stall the panel's pipe and reset its port.
	if m, err := windows.CreateFile(p, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0); err == nil {
		prevent := byte(1)
		var n uint32
		if windows.DeviceIoControl(m, ioctlStorageMCNControl, &prevent, 1, nil, 0, &n, nil) == nil {
			t.mcn = m
		} else {
			windows.CloseHandle(m)
		}
	}
	return t, nil
}

// buffer returns a 512-byte aligned buffer of n bytes.
func (t *scsiTransport) buffer(n int) []byte {
	if b, ok := t.bufs[n]; ok {
		return b
	}
	raw := make([]byte, n+512)
	off := (512 - int(uintptr(unsafe.Pointer(&raw[0]))%512)) % 512
	b := raw[off : off+n : off+n]
	t.bufs[n] = b
	return b
}

func (t *scsiTransport) pass(cdb []byte, buf []byte, dir uint8, timeout time.Duration) error {
	if t.h == 0 || t.closing.Load() {
		return errClosed
	}
	var w sptdWithSense
	w.s.Length = uint16(unsafe.Sizeof(w.s))
	w.s.CdbLength = uint8(min(len(cdb), 16))
	w.s.SenseInfoLength = uint8(len(w.sense))
	w.s.DataIn = dir
	w.s.DataTransferLength = uint32(len(buf))
	w.s.TimeOutValue = uint32(max(1, int(timeout/time.Second)))
	if len(buf) > 0 {
		// The structure carries the address as a number, which Go doesn't
		// track: buf is heap memory (it doesn't move) and is kept alive
		// until the call is over.
		w.s.DataBuffer = uintptr(unsafe.Pointer(&buf[0]))
		defer runtime.KeepAlive(buf)
	}
	w.s.SenseInfoOffset = uint32(unsafe.Offsetof(w.sense))
	copy(w.s.Cdb[:], cdb)
	var n uint32
	sz := uint32(unsafe.Sizeof(w))
	if err := windows.DeviceIoControl(t.h, ioctlSCSIPassThroughDirect, (*byte)(unsafe.Pointer(&w)), sz,
		(*byte)(unsafe.Pointer(&w)), sz, &n, nil); err != nil {
		return fmt.Errorf("SCSI pass-through: %w", err)
	}
	if w.s.ScsiStatus != 0 {
		return fmt.Errorf("SCSI status %#x", w.s.ScsiStatus)
	}
	return nil
}

func (t *scsiTransport) SendCDB(cdb, data []byte, timeout time.Duration) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	buf := t.buffer(len(data))
	copy(buf, data)
	return t.pass(cdb, buf, scsiDataOut, timeout)
}

func (t *scsiTransport) ReadCDB(cdb []byte, n int, timeout time.Duration) ([]byte, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	buf := t.buffer(n)
	clear(buf)
	if err := t.pass(cdb, buf, scsiDataIn, timeout); err != nil {
		return nil, err
	}
	return append([]byte(nil), buf...), nil
}

func (t *scsiTransport) Write(byte, []byte, time.Duration) (int, error) {
	return 0, errors.New("SCSI panel: use SendCDB")
}
func (t *scsiTransport) Read(byte, int, time.Duration) ([]byte, error) {
	return nil, errors.New("SCSI panel: use ReadCDB")
}
func (t *scsiTransport) ResetPipes() error { return nil }

func (t *scsiTransport) Close() error {
	t.closeMu.Lock()
	defer t.closeMu.Unlock()
	if t.shut {
		return nil
	}
	// A command in flight holds mu until its timeout (10 s in the
	// handshake). Ask Windows to cancel it; a drive that doesn't honour that
	// makes Close wait.
	t.closing.Store(true)
	for !t.mu.TryLock() {
		windows.CancelIoEx(t.h, nil)
		time.Sleep(10 * time.Millisecond)
	}
	defer t.mu.Unlock()
	t.shut = true
	if t.mcn != 0 {
		windows.CloseHandle(t.mcn)
		t.mcn = 0
	}
	if t.h == 0 {
		return nil
	}
	err := windows.CloseHandle(t.h)
	t.h = 0
	return err
}
