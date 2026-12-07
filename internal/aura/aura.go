// Package aura talks to the lighting controller of ASUS motherboards (the
// "AURA LED Controller" USB device), so the board's lights can follow what
// the screen shows.
//
// The protocol is the one OpenRGB documents in its AsusAuraUSBController:
// 65-byte HID reports, report id 0xEC, command in the second byte. Only
// commands that change the lights until the next power cycle are used.
// 0x3F (save to the controller's memory) is never sent: what the user set
// up in the vendor's software comes back by itself.
package aura

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	VendorID = 0x0B05
	// The HID collection that takes the commands.
	UsagePage = 0xFF72
	Usage     = 0x00A1

	reportID  = 0xEC
	reportLen = 65

	cmdFirmware = 0x82 // reply 0x02
	cmdConfig   = 0xB0 // reply 0x30

	ioTimeout = time.Second
)

// ProductIDs are the mainboard controllers that speak this protocol.
var ProductIDs = []uint16{0x19AF, 0x18F3, 0x1939, 0x1AA6, 0x1BED}

// Device is the HID collection, as internal/panel opens it.
type Device interface {
	Write(report []byte, timeout time.Duration) error
	Read(timeout time.Duration) ([]byte, error)
	Flush()
	Close() error
}

// Info is what the controller says about itself.
type Info struct {
	Firmware string
	// MainboardLEDs counts the lights on the board itself plus one per 12 V
	// RGB header (those come last); ARGBHeaders are the addressable (5 V)
	// headers, each a strip of its own.
	MainboardLEDs int
	RGBHeaders    int
	ARGBHeaders   int
	Config        []byte // the raw table, for reports about unknown boards
}

// Controller is an open lighting controller.
type Controller struct {
	dev  Device
	Info Info
}

// Open asks the controller who it is. Nothing about the lights changes.
func Open(dev Device) (*Controller, error) {
	c := &Controller{dev: dev}
	fw, err := c.query(cmdFirmware, 0x02)
	if err != nil {
		return nil, fmt.Errorf("firmware version: %w", err)
	}
	c.Info.Firmware = strings.TrimRight(string(fw[2:18]), "\x00 ")
	cfg, err := c.query(cmdConfig, 0x30)
	if err != nil {
		return nil, fmt.Errorf("configuration: %w", err)
	}
	table := append([]byte(nil), cfg[4:64]...)
	c.Info.Config = table
	c.Info.MainboardLEDs = int(table[0x1B])
	c.Info.RGBHeaders = int(table[0x1D])
	c.Info.ARGBHeaders = int(table[0x02])
	if c.Info.MainboardLEDs < c.Info.RGBHeaders {
		c.Info.RGBHeaders = 0
	}
	return c, nil
}

func (c *Controller) Close() error { return c.dev.Close() }

// query sends a command and returns its reply (65 bytes, report id first).
// Other replies may be waiting or arrive first; they are skipped.
func (c *Controller) query(cmd, want byte) ([]byte, error) {
	c.dev.Flush()
	pkt := make([]byte, reportLen)
	pkt[0], pkt[1] = reportID, cmd
	if err := c.dev.Write(pkt, ioTimeout); err != nil {
		return nil, err
	}
	for range 4 {
		r, err := c.dev.Read(ioTimeout)
		if err != nil {
			return nil, err
		}
		if len(r) >= reportLen && r[0] == reportID && r[1] == want {
			return r, nil
		}
	}
	return nil, errors.New("the controller didn't answer the question")
}
