//go:build windows

package panel

import (
	"errors"
	"fmt"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/Expos-AI/phosphor/internal/logx"
)

// libusb-win32 (libusb0.sys) is the driver vendor software such as Myth.Cool
// installs on the image interface of MacroSilicon screens. Phosphor reaches
// it through the libusb0.dll that driver puts in System32, so the vendor's
// app keeps working and no driver has to be swapped.
var (
	modLibusb0        = windows.NewLazySystemDLL("libusb0.dll")
	procUsbInit       = modLibusb0.NewProc("usb_init")
	procUsbFindBusses = modLibusb0.NewProc("usb_find_busses")
	procUsbFindDevs   = modLibusb0.NewProc("usb_find_devices")
	procUsbGetBusses  = modLibusb0.NewProc("usb_get_busses")
	procUsbOpen       = modLibusb0.NewProc("usb_open")
	procUsbClose      = modLibusb0.NewProc("usb_close")
	procUsbSetConfig  = modLibusb0.NewProc("usb_set_configuration")
	procUsbClaim      = modLibusb0.NewProc("usb_claim_interface")
	procUsbRelease    = modLibusb0.NewProc("usb_release_interface")
	procUsbBulkWrite  = modLibusb0.NewProc("usb_bulk_write")
	procUsbClearHalt  = modLibusb0.NewProc("usb_clear_halt")
	procUsbStrerror   = modLibusb0.NewProc("usb_strerror")

	libusb0Mu   sync.Mutex // libusb-win32 keeps global state
	libusb0Init bool
)

// Offsets into libusb-win32's structs on 64-bit Windows (LIBUSB_PATH_MAX is
// 512 there): usb_bus {next, prev, dirname[512], devices, ...} and
// usb_device {next, prev, filename[512], bus, descriptor, ...}.
const (
	lusbBusNext    = 0
	lusbBusName    = 16
	lusbBusDevices = 16 + 512
	lusbDevNext    = 0
	lusbDevDesc    = 16 + 512 + 8
)

// cptr turns an address handed out by a C library into a pointer. The memory
// belongs to libusb0.dll, never to the Go heap.
func cptr(addr uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&addr)) }

func cword(addr uintptr, off int) uintptr {
	return *(*uintptr)(unsafe.Add(cptr(addr), off))
}

func libusb0Err() string {
	r, _, _ := procUsbStrerror.Call()
	if r == 0 {
		return "unknown error"
	}
	var b []byte
	for i := 0; i < 256; i++ {
		c := *(*byte)(unsafe.Add(cptr(r), i))
		if c == 0 {
			break
		}
		b = append(b, c)
	}
	return string(b)
}

// libusb0Device is an open, claimed libusb0 interface.
type libusb0Device struct {
	mu     sync.Mutex
	h      uintptr
	iface  int
	closed bool
}

// openLibusb0 opens the first libusb0 device with this VID/PID and claims iface.
func openLibusb0(vid, pid uint16, iface int) (*libusb0Device, error) {
	if err := modLibusb0.Load(); err != nil {
		return nil, fmt.Errorf("libusb0.dll not found (install the screen's own software once, it brings the driver): %w", err)
	}
	libusb0Mu.Lock()
	defer libusb0Mu.Unlock()
	if !libusb0Init {
		procUsbInit.Call()
		libusb0Init = true
	}
	procUsbFindBusses.Call()
	procUsbFindDevs.Call()
	bus, _, _ := procUsbGetBusses.Call()
	var dev uintptr
	seen := 0
	badLayout := errors.New("libusb0.dll has an unexpected layout (device descriptor not where expected)")
	// The lists are libusb0's own; the counts only stop a damaged (circular)
	// one from being walked forever.
	for nb := 0; bus != 0 && dev == 0 && nb < 64; bus, nb = cword(bus, lusbBusNext), nb+1 {
		// Check what can be checked before following a pointer read at our
		// own offset: the bus name ("bus-0") is text in every libusb0.
		if c := *(*byte)(unsafe.Add(cptr(bus), lusbBusName)); c < 0x20 || c > 0x7E {
			return nil, badLayout
		}
		for d := cword(bus, lusbBusDevices); d != 0 && seen < 256; d = cword(d, lusbDevNext) {
			desc := unsafe.Add(cptr(d), lusbDevDesc)
			seen++
			if *(*byte)(unsafe.Add(desc, 0)) != 18 || *(*byte)(unsafe.Add(desc, 1)) != 1 {
				return nil, badLayout
			}
			if *(*uint16)(unsafe.Add(desc, 8)) == vid && *(*uint16)(unsafe.Add(desc, 10)) == pid {
				dev = d
				break
			}
		}
	}
	if dev == 0 {
		return nil, fmt.Errorf("libusb0 doesn't see %04X:%04X (%d libusb0 devices); is the screen's driver installed?", vid, pid, seen)
	}
	h, _, _ := procUsbOpen.Call(dev)
	if h == 0 {
		return nil, fmt.Errorf("usb_open: %s", libusb0Err())
	}
	if r, _, _ := procUsbClaim.Call(h, uintptr(iface)); int32(r) < 0 {
		// Not configured yet: pick configuration 1 and try again.
		procUsbSetConfig.Call(h, 1)
		if r, _, _ := procUsbClaim.Call(h, uintptr(iface)); int32(r) < 0 {
			msg := libusb0Err()
			procUsbClose.Call(h)
			return nil, fmt.Errorf("usb_claim_interface(%d): %s (%w)", iface, msg, ErrBusy)
		}
	}
	logx.Debug("libusb0: opened %04X:%04X interface %d", vid, pid, iface)
	return &libusb0Device{h: h, iface: iface}, nil
}

func (d *libusb0Device) BulkWrite(ep byte, data []byte, timeout time.Duration) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return 0, errClosed
	}
	if len(data) == 0 {
		return 0, nil
	}
	r, _, _ := procUsbBulkWrite.Call(d.h, uintptr(ep), uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), uintptr(timeout/time.Millisecond))
	if n := int32(r); n < 0 {
		return 0, fmt.Errorf("usb_bulk_write: %s", libusb0Err())
	}
	return int(int32(r)), nil
}

func (d *libusb0Device) ClearHalt(ep byte) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.closed {
		procUsbClearHalt.Call(d.h, uintptr(ep))
	}
}

func (d *libusb0Device) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	d.closed = true
	procUsbRelease.Call(d.h, uintptr(d.iface))
	procUsbClose.Call(d.h)
	return nil
}

// msdTransport pairs the HID control interface with the libusb0 image
// interface of a MacroSilicon screen.
type msdTransport struct {
	hid  *hidTransport
	bulk *libusb0Device
}

func openMSD(ref DeviceRef) (Transport, error) {
	m := ref.Model
	paths := hidPaths(m.VID, m.PID)
	if len(paths) == 0 {
		return nil, errors.New("the screen's control interface (HID) isn't available")
	}
	// The control collection has feature reports only (no output report):
	// take the first one with room for an 8-byte request plus report id.
	var h *hidTransport
	var err error = errors.New("no HID interface with feature reports")
	for _, p := range paths {
		t, e := openHIDPath(p)
		if e != nil {
			err = e
			continue
		}
		if t.feat < 9 {
			t.Close()
			err = fmt.Errorf("HID feature report too small (%d bytes)", t.feat)
			continue
		}
		h = t
		break
	}
	if h == nil {
		return nil, err
	}
	logx.Debug("msdisplay: HID %s, feature report %d bytes", h.pathName, h.feat)
	b, err := openLibusb0(m.VID, m.PID, msdBulkIface)
	if err != nil {
		h.Close()
		return nil, err
	}
	return &msdTransport{hid: h, bulk: b}, nil
}

func (t *msdTransport) Write(ep byte, data []byte, timeout time.Duration) (int, error) {
	return t.bulk.BulkWrite(ep, data, timeout)
}

func (t *msdTransport) Read(ep byte, n int, timeout time.Duration) ([]byte, error) {
	return nil, errors.New("not supported")
}

func (t *msdTransport) SetFeature(buf []byte) error        { return t.hid.SetFeature(buf) }
func (t *msdTransport) GetFeature(id byte) ([]byte, error) { return t.hid.GetFeature(id) }
func (t *msdTransport) ResetPipes() error                  { t.bulk.ClearHalt(msdBulkEP); return nil }

func (t *msdTransport) Close() error {
	t.bulk.Close()
	return t.hid.Close()
}
