//go:build windows

package panel

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modHID                  = windows.NewLazySystemDLL("hid.dll")
	procHidGetPreparsedData = modHID.NewProc("HidD_GetPreparsedData")
	procHidFreePreparsed    = modHID.NewProc("HidD_FreePreparsedData")
	procHidPGetCaps         = modHID.NewProc("HidP_GetCaps")
	procHidSetFeature       = modHID.NewProc("HidD_SetFeature")
	procHidGetFeature       = modHID.NewProc("HidD_GetFeature")
	procHidFlushQueue       = modHID.NewProc("HidD_FlushQueue")
)

// GUID_DEVINTERFACE_HID
var guidHID = windows.GUID{Data1: 0x4D1E55B2, Data2: 0xF16F, Data3: 0x11CF,
	Data4: [8]byte{0x88, 0xCB, 0x00, 0x11, 0x11, 0x00, 0x00, 0x30}}

type hidCaps struct {
	Usage, UsagePage        uint16
	InputLen, OutputLen     uint16
	FeatureLen              uint16
	Reserved                [17]uint16
	NumberLinkCollectionEtc [10]uint16
}

// hidPaths lists present HID interface paths for a VID/PID.
func hidPaths(vid, pid uint16) []string {
	all, err := windows.CM_Get_Device_Interface_List("", &guidHID, windows.CM_GET_DEVICE_INTERFACE_LIST_PRESENT)
	if err != nil {
		return nil
	}
	want := strings.ToLower(fmt.Sprintf("vid_%04x&pid_%04x", vid, pid))
	var out []string
	for _, p := range all {
		if p != "" && strings.Contains(strings.ToLower(p), want) {
			out = append(out, p)
		}
	}
	return out
}

type hidTransport struct {
	mu       sync.Mutex
	h        windows.Handle
	in, out  int // report sizes including the report id byte
	feat     int
	page     uint16 // HID usage page and usage of this collection
	usage    uint16
	closed   bool
	closeMu  sync.Mutex  // one Close at a time
	shut     bool        // Close has finished (under closeMu)
	closing  atomic.Bool // Close has started: no new transfers
	rdEvent  windows.Handle
	wrEvent  windows.Handle
	pathName string
	wbuf     []byte // reused output report buffer
	pk       []byte // reused WriteReports buffer
	// The kernel writes to an OVERLAPPED after WriteFile/ReadFile return, so
	// it must live on the heap: a local could move when the goroutine's
	// stack grows.
	rdOv, wrOv *windows.Overlapped
}

// openHID opens the first path whose output report is usable (some devices
// expose several HID collections).
func openHID(paths []string, minOut int) (*hidTransport, error) {
	var last error = errors.New("no HID interface")
	for _, p := range paths {
		t, err := openHIDPath(p)
		if err != nil {
			last = err
			continue
		}
		if t.out-1 < minOut {
			t.Close()
			last = fmt.Errorf("HID output report too small (%d bytes)", t.out)
			continue
		}
		return t, nil
	}
	return nil, last
}

func openHIDPath(path string) (*hidTransport, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			return nil, fmt.Errorf("Windows denied access to the screen; its own software may be holding it (%w): %w", ErrBusy, err)
		}
		return nil, wrapGoneOpen("open HID", err)
	}
	var pp uintptr
	if r, _, e := procHidGetPreparsedData.Call(uintptr(h), uintptr(unsafe.Pointer(&pp))); r == 0 {
		windows.CloseHandle(h)
		return nil, wrapGoneOpen("HidD_GetPreparsedData", e)
	}
	var caps hidCaps
	procHidPGetCaps.Call(pp, uintptr(unsafe.Pointer(&caps)))
	procHidFreePreparsed.Call(pp)
	rd, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		windows.CloseHandle(h)
		return nil, fmt.Errorf("CreateEvent: %w", err)
	}
	wr, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		windows.CloseHandle(rd)
		windows.CloseHandle(h)
		return nil, fmt.Errorf("CreateEvent: %w", err)
	}
	return &hidTransport{h: h, in: int(caps.InputLen), out: int(caps.OutputLen), feat: int(caps.FeatureLen),
		page: caps.UsagePage, usage: caps.Usage,
		rdEvent: rd, wrEvent: wr, pathName: path,
		rdOv: new(windows.Overlapped), wrOv: new(windows.Overlapped)}, nil
}

func (t *hidTransport) ReportLen() int { return t.out - 1 }

func (t *hidTransport) overlapped(ov *windows.Overlapped, ev windows.Handle, fn func(*windows.Overlapped) error, timeout time.Duration) (uint32, error) {
	*ov = windows.Overlapped{HEvent: ev}
	windows.ResetEvent(ev)
	err := fn(ov)
	if err != nil && !errors.Is(err, windows.ERROR_IO_PENDING) {
		return 0, wrapGone("HID", err)
	}
	ev2, _ := windows.WaitForSingleObject(ev, uint32(timeout/time.Millisecond))
	if ev2 != windows.WAIT_OBJECT_0 {
		windows.CancelIoEx(t.h, ov)
		var n uint32
		windows.GetOverlappedResult(t.h, ov, &n, true)
		return 0, errors.New("HID transfer timed out")
	}
	var n uint32
	if err := windows.GetOverlappedResult(t.h, ov, &n, false); err != nil {
		return n, wrapGone("HID", err)
	}
	return n, nil
}

// Write sends one output report. data[0] is the report id; it is padded (or
// truncated) to the report size.
func (t *hidTransport) Write(ep byte, data []byte, timeout time.Duration) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.closing.Load() {
		return 0, errClosed
	}
	if t.out <= 0 {
		return 0, errors.New("device has no output report")
	}
	if len(t.wbuf) != t.out {
		t.wbuf = make([]byte, t.out)
	}
	buf := t.wbuf
	clear(buf)
	copy(buf, data)
	n, err := t.overlapped(t.wrOv, t.wrEvent, func(ov *windows.Overlapped) error {
		var done uint32
		return windows.WriteFile(t.h, buf, &done, ov)
	}, timeout)
	if err != nil {
		return 0, fmt.Errorf("HID write: %w", err)
	}
	return min(int(n), len(data)), nil
}

// WriteReports sends data as consecutive output reports, each prefixed id.
func (t *hidTransport) WriteReports(id byte, data []byte, timeout time.Duration) error {
	size := t.out - 1
	if size <= 0 {
		return errors.New("device has no output report")
	}
	if len(t.pk) != t.out {
		t.pk = make([]byte, t.out)
	}
	pk := t.pk
	for off := 0; off < len(data); off += size {
		end := min(off+size, len(data))
		clear(pk)
		pk[0] = id
		copy(pk[1:], data[off:end])
		if _, err := t.Write(0, pk, timeout); err != nil {
			return err
		}
	}
	return nil
}

// Read returns one input report, report id byte first.
func (t *hidTransport) Read(ep byte, n int, timeout time.Duration) ([]byte, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.closing.Load() {
		return nil, errClosed
	}
	if t.in <= 0 {
		return nil, errors.New("device has no input report")
	}
	buf := make([]byte, t.in)
	got, err := t.overlapped(t.rdOv, t.rdEvent, func(ov *windows.Overlapped) error {
		var done uint32
		return windows.ReadFile(t.h, buf, &done, ov)
	}, timeout)
	if err != nil {
		return nil, fmt.Errorf("HID read: %w", err)
	}
	return buf[:got], nil
}

func (t *hidTransport) SetFeature(buf []byte) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.closing.Load() {
		return errClosed
	}
	size := max(t.feat, len(buf))
	if size == 0 {
		return errors.New("device has no feature report")
	}
	b := make([]byte, size)
	copy(b, buf)
	if r, _, e := procHidSetFeature.Call(uintptr(t.h), uintptr(unsafe.Pointer(&b[0])), uintptr(size)); r == 0 {
		return fmt.Errorf("HidD_SetFeature: %w", e)
	}
	return nil
}

func (t *hidTransport) GetFeature(id byte) ([]byte, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.closing.Load() {
		return nil, errClosed
	}
	b := make([]byte, max(t.feat, 2))
	b[0] = id
	if r, _, e := procHidGetFeature.Call(uintptr(t.h), uintptr(unsafe.Pointer(&b[0])), uintptr(len(b))); r == 0 {
		return nil, fmt.Errorf("HidD_GetFeature: %w", e)
	}
	return b, nil
}

func (t *hidTransport) Flush() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.closed {
		procHidFlushQueue.Call(uintptr(t.h))
	}
}

func (t *hidTransport) ResetPipes() error { t.Flush(); return nil }

func (t *hidTransport) Close() error {
	t.closeMu.Lock()
	defer t.closeMu.Unlock()
	if t.shut {
		return nil
	}
	// A transfer in flight holds mu until its timeout. Cancel it, so that
	// closing under an interrupted handshake doesn't wait that long.
	t.closing.Store(true)
	for !t.mu.TryLock() {
		windows.CancelIoEx(t.h, nil)
		time.Sleep(10 * time.Millisecond)
	}
	defer t.mu.Unlock()
	t.shut = true
	t.closed = true
	windows.CancelIoEx(t.h, nil)
	windows.CloseHandle(t.rdEvent)
	windows.CloseHandle(t.wrEvent)
	return windows.CloseHandle(t.h)
}

// hidBulk pairs a HID control interface with a WinUSB bulk pipe (NZXT).
// Writes to the bulk endpoint go to WinUSB; everything else goes to HID.
type hidBulk struct {
	hid  *hidTransport
	bulk *winusbTransport
}

func (t *hidBulk) Write(ep byte, data []byte, timeout time.Duration) (int, error) {
	if ep == krakenBulkEP {
		return t.bulk.Write(ep, data, timeout)
	}
	return t.hid.Write(ep, data, timeout)
}

func (t *hidBulk) Read(ep byte, n int, timeout time.Duration) ([]byte, error) {
	return t.hid.Read(ep, n, timeout)
}

func (t *hidBulk) Flush() { t.hid.Flush() }

func (t *hidBulk) ResetPipes() error {
	t.hid.Flush()
	return t.bulk.ResetPipes()
}

func (t *hidBulk) Close() error {
	t.bulk.Close()
	return t.hid.Close()
}
