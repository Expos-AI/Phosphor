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

const (
	cmdGen1   = 0x52 // sent once after the queries, as the vendor's software does
	cmdEffect = 0x35
	cmdDirect = 0x40

	modeDirect  = 0xFF
	directApply = 0x80 // on the last packet of a zone: show what was sent
	directMain  = 0x04 // the direct channel of the board's own lights
	perPacket   = 20   // LEDs in one direct packet

	// DefaultStrip is how many LEDs are written on each addressable header
	// when nobody said how long the strip is. Colours sent past the end of
	// a strip fall off it.
	DefaultStrip = 120
)

// RGB is one light's colour.
type RGB struct{ R, G, B uint8 }

func (c *Controller) send(b ...byte) error {
	pkt := make([]byte, reportLen)
	pkt[0] = reportID
	copy(pkt[1:], b)
	return c.dev.Write(pkt, ioTimeout)
}

// effectChannels returns the effect channel of the mainboard zone and of
// the first addressable header. Firmware "AULA3-AR32" numbers the headers
// from 0 and puts the board after them; the others put the board first.
func (c *Controller) effectChannels() (main, argb byte) {
	if strings.HasPrefix(c.Info.Firmware, "AULA3-AR32") {
		return byte(c.Info.ARGBHeaders), 0
	}
	if c.Info.MainboardLEDs == 0 {
		return 0, 0
	}
	return 0, 1
}

// Direct puts every zone under this program's control: from here on the
// lights show what Fill and Set send, until the PC is powered off or the
// vendor's software takes over. Nothing is saved in the controller.
func (c *Controller) Direct() error {
	if err := c.send(cmdGen1, 0x53, 0x00, 0x01); err != nil {
		return err
	}
	main, argb := c.effectChannels()
	if c.Info.MainboardLEDs > 0 {
		if err := c.send(cmdEffect, main, 0x00, 0x00, modeDirect); err != nil {
			return err
		}
	}
	for i := 0; i < c.Info.ARGBHeaders; i++ {
		if err := c.send(cmdEffect, argb+byte(i), 0x00, 0x00, modeDirect); err != nil {
			return err
		}
	}
	return nil
}

// direct writes one zone's lights.
func (c *Controller) direct(channel byte, leds []RGB) error {
	for off := 0; off < len(leds); off += perPacket {
		n := min(perPacket, len(leds)-off)
		cmd := channel
		if off+n == len(leds) {
			cmd |= directApply
		}
		start := off
		if start > 255 { // the offset is one byte; a flag carries the ninth bit
			cmd |= 0x10
			start -= 256
		}
		b := make([]byte, 0, 4+3*n)
		b = append(b, cmdDirect, cmd, byte(start), byte(n))
		for _, l := range leds[off : off+n] {
			b = append(b, l.R, l.G, l.B)
		}
		if err := c.send(b...); err != nil {
			return err
		}
	}
	return nil
}

// SetMainboard colours the board's own lights and 12 V headers, in the
// controller's order (board lights first, headers last).
func (c *Controller) SetMainboard(leds []RGB) error {
	if len(leds) > c.Info.MainboardLEDs {
		leds = leds[:c.Info.MainboardLEDs]
	}
	if len(leds) == 0 {
		return nil
	}
	return c.direct(directMain, leds)
}

// SetHeader colours the strip on addressable header i (0-based).
func (c *Controller) SetHeader(i int, leds []RGB) error {
	if i < 0 || i >= c.Info.ARGBHeaders || len(leds) == 0 {
		return nil
	}
	return c.direct(byte(i), leds)
}

// Fill makes everything one colour: the board, its headers and strip LEDs
// on every addressable header.
func (c *Controller) Fill(col RGB, strip int) error {
	if strip <= 0 {
		strip = DefaultStrip
	}
	one := func(n int) []RGB {
		l := make([]RGB, n)
		for i := range l {
			l[i] = col
		}
		return l
	}
	if err := c.SetMainboard(one(c.Info.MainboardLEDs)); err != nil {
		return err
	}
	for i := 0; i < c.Info.ARGBHeaders; i++ {
		if err := c.SetHeader(i, one(strip)); err != nil {
			return err
		}
	}
	return nil
}
