//go:build windows

package panel

import (
	"fmt"
	"time"
)

// VendorHID is a HID device that isn't a screen (a motherboard's lighting
// controller): plain output and input reports, nothing of the screen
// machinery.
type VendorHID struct{ t *hidTransport }

// OpenVendorHID opens the HID collection of vid:pid with the given usage
// page and usage. A composite device has several collections (keyboard
// keys, media keys, vendor data); only one of them takes the vendor's
// commands.
func OpenVendorHID(vid, pid, usagePage, usage uint16) (*VendorHID, error) {
	paths := hidPaths(vid, pid)
	if len(paths) == 0 {
		return nil, fmt.Errorf("no HID device %04X:%04X: %w", vid, pid, ErrGone)
	}
	var last error
	for _, p := range paths {
		t, err := openHIDPath(p)
		if err != nil {
			last = err // keyboards and mice are held by Windows: expected
			continue
		}
		if t.page == usagePage && t.usage == usage {
			return &VendorHID{t}, nil
		}
		t.Close()
	}
	if last != nil {
		return nil, fmt.Errorf("%04X:%04X has no usable collection %04X/%04X (last error: %w)", vid, pid, usagePage, usage, last)
	}
	return nil, fmt.Errorf("%04X:%04X has no collection %04X/%04X", vid, pid, usagePage, usage)
}

// ReportLen is the size of an output report, report id included.
func (v *VendorHID) ReportLen() int { return v.t.out }

// Write sends one output report; report[0] is the report id.
func (v *VendorHID) Write(report []byte, timeout time.Duration) error {
	_, err := v.t.Write(0, report, timeout)
	return err
}

// Read returns one input report, report id first.
func (v *VendorHID) Read(timeout time.Duration) ([]byte, error) { return v.t.Read(0, 0, timeout) }

// Flush drops input reports that are waiting.
func (v *VendorHID) Flush() { v.t.Flush() }

func (v *VendorHID) Close() error { return v.t.Close() }
