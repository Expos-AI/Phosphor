package panel

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Expos-AI/phosphor/internal/logx"
)

// MacroSilicon MS9132 USB display chip, as used by Myth.Cool's Valkyrie
// screens. The chip is a small USB graphics adapter: it is told a video mode
// over HID feature reports and then takes raw UYVY frames on a bulk pipe.
// Protocol learned from the ms912x Linux driver (github.com/rhgndf/ms912x);
// no code copied.
//
// Control: 8-byte feature reports, report id 0, on the HID interface.
//
//	b5 hi lo .. ..       read register; the reply's byte 3 is the value
//	f5 a2 a1 a0 ..       read flash; the reply is 8 bytes of flash
//	a6 cmd d0..d5        write a command
//
// Frame: ff 00, x:y and w:h as packed 12-bit big-endian pairs, UYVY pixels,
// then ff c0 00 00 00 00 00 00.
const (
	msdBulkIface = 3
	msdBulkEP    = 0x04

	msdReqRead  = 0xb5
	msdReqFlash = 0xf5
	msdReqWrite = 0xa6

	msdCmdResolution = 0x01
	msdCmdMode       = 0x02
	msdCmdPrepare    = 0x03
	msdCmdUpdate     = 0x04
	msdCmdOutput     = 0x05
	msdCmdPower      = 0x07

	msdPixUYVY = 0x22
)

type msDisplay struct{}

func (msDisplay) Keepalive() time.Duration       { return 0 }
func (msDisplay) Check(Transport, Profile) error { return nil }

type msdControl interface {
	FeatureSetter
	FeatureGetter
}

func msdCtl(t Transport) (msdControl, error) {
	c, ok := t.(msdControl)
	if !ok {
		return nil, errors.New("transport has no HID feature reports")
	}
	return c, nil
}

func msdWrite(c msdControl, cmd byte, data ...byte) error {
	buf := make([]byte, 9)
	buf[1], buf[2] = msdReqWrite, cmd
	copy(buf[3:], data)
	if err := c.SetFeature(buf); err != nil {
		return fmt.Errorf("command %02x: %w", cmd, err)
	}
	return nil
}

// msdQuery sends a request and returns the 8-byte reply (report id stripped).
func msdQuery(c msdControl, req ...byte) ([]byte, error) {
	buf := make([]byte, 9)
	copy(buf[1:], req)
	if err := c.SetFeature(buf); err != nil {
		return nil, err
	}
	r, err := c.GetFeature(0)
	if err != nil {
		return nil, err
	}
	if len(r) < 9 {
		return nil, fmt.Errorf("short feature report (%d bytes)", len(r))
	}
	return r[1:9], nil
}

func msdReadReg(c msdControl, addr uint16) (byte, error) {
	r, err := msdQuery(c, msdReqRead, byte(addr>>8), byte(addr))
	if err != nil {
		return 0, fmt.Errorf("read register %04x: %w", addr, err)
	}
	return r[3], nil
}

func msdReadFlash(c msdControl, addr, n int) ([]byte, error) {
	var out []byte
	for len(out) < n {
		a := addr + len(out)
		r, err := msdQuery(c, msdReqFlash, byte(a>>16), byte(a>>8), byte(a))
		if err != nil {
			return nil, fmt.Errorf("read flash %06x: %w", a, err)
		}
		out = append(out, r...)
	}
	return out[:n], nil
}

// msdTimingBase finds where the panel timing lives in flash, which depends
// on the chip generation.
func msdTimingBase(c msdControl) (int, error) {
	for _, g := range []struct {
		reg  uint16
		msb  byte
		base int
	}{{0xff00, 0x13, 0xfc50}, {0xf000, 0x16, 0x1c00}} {
		a, err := msdReadReg(c, g.reg+1)
		if err != nil {
			return 0, err
		}
		b, err := msdReadReg(c, g.reg+2)
		if err != nil {
			return 0, err
		}
		if a == g.msb && b == 0x0a {
			return g.base, nil
		}
	}
	return 0, errors.New("chip id not recognised")
}

type msdMode struct{ w, h, hz, vic int }

// msdKnownModes are the custom modes Myth.Cool hands the MacroSilicon SDK
// for its screens (logged by its MSDisplayAddon as "MSDevice Config"). They
// are the fallback when the chip's flash carries no timing, as on the
// Valkyrie 320x240, which Myth.Cool drives as mode 148.
var msdKnownModes = []msdMode{
	{w: 320, h: 240, hz: 60, vic: 148},
	{w: 240, h: 320, hz: 60, vic: 147},
	{w: 480, h: 480, hz: 60, vic: 143},
	{w: 240, h: 240, hz: 60, vic: 156},
	{w: 480, h: 272, hz: 60, vic: 159},
	{w: 360, h: 960, hz: 60, vic: 160},
}

func msdKnownMode(w, h int) (msdMode, bool) {
	for _, m := range msdKnownModes {
		if m.w == w && m.h == h {
			return m, true
		}
	}
	return msdMode{}, false
}

// msdPanelMode reads the mode the screen's maker stored in the chip's flash
// ("modify1" followed by a timing record), the only place the panel size is.
func msdPanelMode(c msdControl) (msdMode, error) {
	base, err := msdTimingBase(c)
	if err != nil {
		return msdMode{}, err
	}
	marker, err := msdReadFlash(c, base, 7)
	if err != nil {
		return msdMode{}, err
	}
	if s := string(marker); s != "modify1" && s != "modify2" {
		return msdMode{}, fmt.Errorf("no panel timing in flash (marker % x)", marker)
	}
	rec, err := msdReadFlash(c, base+0x10, 22)
	if err != nil {
		return msdMode{}, err
	}
	le := binary.LittleEndian
	m := msdMode{vic: int(rec[0]), w: int(le.Uint16(rec[6:])), h: int(le.Uint16(rec[8:])), hz: (int(le.Uint16(rec[12:])) + 50) / 100}
	if m.w <= 0 || m.w > 1920 || m.w%2 != 0 || m.h <= 0 || m.h > 1200 {
		return msdMode{}, fmt.Errorf("panel timing looks wrong: %dx%d (record % x)", m.w, m.h, rec)
	}
	return m, nil
}

func (msDisplay) Handshake(t Transport, m *Model) (Profile, error) {
	c, err := msdCtl(t)
	if err != nil {
		return Profile{}, err
	}
	mode, err := msdPanelMode(c)
	if err != nil {
		fallback, ok := msdMode{}, false
		if m != nil {
			fallback, ok = msdKnownMode(m.Width, m.Height)
		}
		if !ok {
			return Profile{}, fmt.Errorf("panel mode: %w", err)
		}
		logx.Info("msdisplay: %v; using the known %dx%d mode", err, fallback.w, fallback.h)
		mode = fallback
	}
	logx.Info("msdisplay: panel mode %dx%d@%d, mode 0x%02x", mode.w, mode.h, mode.hz, mode.vic)

	w0, w1, h0, h1 := byte(mode.w>>8), byte(mode.w), byte(mode.h>>8), byte(mode.h)
	steps := []func() error{
		func() error { return msdWrite(c, msdCmdPower, 0x01, 0x02) },
		func() error { return msdWrite(c, msdCmdUpdate, 0x00) },
		// The Windows driver reads these three before every mode change.
		func() error { _, err := msdReadReg(c, 0x0030); return err },
		func() error { _, err := msdReadReg(c, 0x0033); return err },
		func() error { _, err := msdReadReg(c, 0xc620); return err },
		func() error { return msdWrite(c, msdCmdPrepare, 0x03) },
		func() error { return msdWrite(c, msdCmdResolution, w0, w1, h0, h1, msdPixUYVY, 0x00) },
		func() error { return msdWrite(c, msdCmdMode, byte(mode.vic), 0x01, w0, w1, h0, h1) },
		func() error { return msdWrite(c, msdCmdUpdate, 0x01) },
		func() error { return msdWrite(c, msdCmdOutput, 0x01) },
	}
	for _, s := range steps {
		if err := s(); err != nil {
			return Profile{}, fmt.Errorf("set mode: %w", err)
		}
	}
	name := "USB display"
	if m != nil {
		name = m.Name
	}
	return Profile{Width: mode.w, Height: mode.h, Format: FormatRGBX, Vendor: "MacroSilicon",
		Model: fmt.Sprintf("%s %dx%d", name, mode.w, mode.h), Known: true}, nil
}

var msdBufs = sync.Pool{New: func() any { return new([]byte) }}

// msdFrame wraps an RGBX image in the chip's frame header and trailer,
// converting it to UYVY (BT.601, limited range).
func msdFrame(dst []byte, rgbx []byte, w, h int) []byte {
	n := 8 + w*h*2 + 8
	if cap(dst) < n {
		dst = make([]byte, n)
	}
	dst = dst[:n]
	dst[0], dst[1] = 0xff, 0x00
	dst[2], dst[3], dst[4] = 0, 0, 0 // x = 0, y = 0
	dims := uint32(w&0xfff)<<12 | uint32(h&0xfff)
	dst[5], dst[6], dst[7] = byte(dims>>16), byte(dims>>8), byte(dims)
	o := 8
	for i := 0; i+8 <= len(rgbx) && o+4 <= n-8; i += 8 {
		r0, g0, b0 := int(rgbx[i]), int(rgbx[i+1]), int(rgbx[i+2])
		r1, g1, b1 := int(rgbx[i+4]), int(rgbx[i+5]), int(rgbx[i+6])
		y0 := (16<<8 + 66*r0 + 129*g0 + 25*b0 + 128) >> 8
		y1 := (16<<8 + 66*r1 + 129*g1 + 25*b1 + 128) >> 8
		r, g, b := (r0+r1)/2, (g0+g1)/2, (b0+b1)/2
		u := (128<<8 - 38*r - 74*g + 112*b + 128) >> 8
		v := (128<<8 + 112*r - 94*g - 18*b + 128) >> 8
		dst[o], dst[o+1], dst[o+2], dst[o+3] = byte(u), byte(y0), byte(v), byte(y1)
		o += 4
	}
	copy(dst[n-8:], []byte{0xff, 0xc0, 0, 0, 0, 0, 0, 0})
	return dst
}

func (msDisplay) WriteFrame(t Transport, p Profile, payload []byte, timeout time.Duration) error {
	if len(payload) != p.Width*p.Height*4 {
		return fmt.Errorf("frame is %d bytes, want %d", len(payload), p.Width*p.Height*4)
	}
	bp := msdBufs.Get().(*[]byte)
	defer msdBufs.Put(bp)
	*bp = msdFrame(*bp, payload, p.Width, p.Height)
	return writeStream(t, msdBulkEP, *bp, 64*1024, timeout)
}
