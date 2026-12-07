package panel

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"
)

// fakeMSD answers the MS9132's HID feature reports from a register map and
// a flash image, and records commands and bulk writes.
type fakeMSD struct {
	regs  map[uint16]byte
	flash map[int]byte
	last  []byte
	cmds  [][]byte
	bulk  bytes.Buffer
}

func newFakeMSD() *fakeMSD {
	f := &fakeMSD{regs: map[uint16]byte{0xff01: 0x13, 0xff02: 0x0a}, flash: map[int]byte{}}
	for i, c := range []byte("modify1") {
		f.flash[0xfc50+i] = c
	}
	rec := make([]byte, 22)
	rec[0], rec[1] = 0x5a, 0x07
	le := binary.LittleEndian
	le.PutUint16(rec[2:], 408)   // htotal
	le.PutUint16(rec[4:], 262)   // vtotal
	le.PutUint16(rec[6:], 320)   // hactive
	le.PutUint16(rec[8:], 240)   // vactive
	le.PutUint16(rec[10:], 640)  // pixclk / 10 kHz
	le.PutUint16(rec[12:], 6000) // vfreq * 100
	for i, b := range rec {
		f.flash[0xfc60+i] = b
	}
	return f
}

func (f *fakeMSD) SetFeature(buf []byte) error {
	f.last = append([]byte(nil), buf...)
	if buf[1] == msdReqWrite {
		f.cmds = append(f.cmds, f.last[2:9])
	}
	return nil
}

func (f *fakeMSD) GetFeature(id byte) ([]byte, error) {
	r := make([]byte, 9)
	copy(r, f.last)
	switch f.last[1] {
	case msdReqRead:
		r[4] = f.regs[uint16(f.last[2])<<8|uint16(f.last[3])]
	case msdReqFlash:
		a := int(f.last[2])<<16 | int(f.last[3])<<8 | int(f.last[4])
		for i := 0; i < 8; i++ {
			r[1+i] = f.flash[a+i]
		}
	}
	return r, nil
}

func (f *fakeMSD) Write(ep byte, data []byte, timeout time.Duration) (int, error) {
	return f.bulk.Write(data)
}
func (f *fakeMSD) Read(byte, int, time.Duration) ([]byte, error) { return nil, nil }
func (f *fakeMSD) ResetPipes() error                             { return nil }
func (f *fakeMSD) Close() error                                  { return nil }

func TestMSDisplayHandshake(t *testing.T) {
	f := newFakeMSD()
	p, err := msDisplay{}.Handshake(f, Lookup(0x345F, 0x9132))
	if err != nil {
		t.Fatal(err)
	}
	if p.Width != 320 || p.Height != 240 || p.Format != FormatRGBX {
		t.Fatalf("profile %+v", p)
	}
	want := [][]byte{
		{msdCmdPower, 1, 2, 0, 0, 0, 0},
		{msdCmdUpdate, 0, 0, 0, 0, 0, 0},
		{msdCmdPrepare, 3, 0, 0, 0, 0, 0},
		{msdCmdResolution, 0x01, 0x40, 0x00, 0xf0, msdPixUYVY, 0},
		{msdCmdMode, 0x5a, 0x01, 0x01, 0x40, 0x00, 0xf0},
		{msdCmdUpdate, 1, 0, 0, 0, 0, 0},
		{msdCmdOutput, 1, 0, 0, 0, 0, 0},
	}
	if len(f.cmds) != len(want) {
		t.Fatalf("%d commands, want %d: % x", len(f.cmds), len(want), f.cmds)
	}
	for i := range want {
		if !bytes.Equal(f.cmds[i], want[i]) {
			t.Errorf("command %d = % x, want % x", i, f.cmds[i], want[i])
		}
	}
}

func TestMSDisplayNoTiming(t *testing.T) {
	f := newFakeMSD()
	f.flash[0xfc50] = 0xff // erased flash, as on the Valkyrie 320x240
	if _, err := (msDisplay{}).Handshake(f, nil); err == nil {
		t.Fatal("handshake without panel timing or model should fail")
	}
	f.cmds = nil
	p, err := msDisplay{}.Handshake(f, Lookup(0x345F, 0x9132))
	if err != nil {
		t.Fatal(err)
	}
	if p.Width != 320 || p.Height != 240 {
		t.Fatalf("fallback profile %+v", p)
	}
	if want := []byte{msdCmdMode, 148, 0x01, 0x01, 0x40, 0x00, 0xf0}; !bytes.Equal(f.cmds[4], want) {
		t.Errorf("mode command % x, want % x", f.cmds[4], want)
	}
}

func TestMSDisplayFrame(t *testing.T) {
	f := newFakeMSD()
	p := Profile{Width: 4, Height: 2, Format: FormatRGBX}
	rgbx := bytes.Repeat([]byte{255, 255, 255, 0}, 8)
	if err := (msDisplay{}).WriteFrame(f, p, rgbx, time.Second); err != nil {
		t.Fatal(err)
	}
	b := f.bulk.Bytes()
	if len(b) != 8+4*2*2+8 {
		t.Fatalf("frame is %d bytes", len(b))
	}
	if !bytes.Equal(b[:8], []byte{0xff, 0x00, 0, 0, 0, 0x00, 0x40, 0x02}) {
		t.Errorf("header % x", b[:8])
	}
	if !bytes.Equal(b[8:12], []byte{128, 235, 128, 235}) { // white in UYVY
		t.Errorf("white pixels % x", b[8:12])
	}
	if !bytes.Equal(b[len(b)-8:], []byte{0xff, 0xc0, 0, 0, 0, 0, 0, 0}) {
		t.Errorf("trailer % x", b[len(b)-8:])
	}
	if err := (msDisplay{}).WriteFrame(f, p, rgbx[:8], time.Second); err == nil {
		t.Error("short frame should be rejected")
	}
}

func TestSelectBackend(t *testing.T) {
	be := listBackend{refs: []DeviceRef{{Model: Lookup(0x345F, 0x9132)}, {Model: Lookup(0x0416, 0x5408)}}}
	got, _ := Select(be, 0, 0).Find()
	if len(got) != 1 || got[0].Model.PID != 0x5408 {
		t.Errorf("default instance picked %v", got)
	}
	got, _ = Select(be, 0x345F, 0x9132).Find()
	if len(got) != 1 || got[0].Model.PID != 0x9132 {
		t.Errorf("-device instance picked %v", got)
	}
	// The main screen's selection follows the extra screens as they are
	// added: a claimed model disappears from its view at the next Find.
	claimed := map[uint16]bool{}
	mainSel := SelectFunc(be, func(m *Model) bool { return !m.OptIn && !claimed[m.PID] })
	if got, _ = mainSel.Find(); len(got) != 1 {
		t.Errorf("main screen saw %v", got)
	}
	claimed[0x5408] = true
	if got, _ = mainSel.Find(); len(got) != 0 {
		t.Errorf("main screen still saw a claimed model: %v", got)
	}
}

type listBackend struct {
	Backend
	refs []DeviceRef
}

func (b listBackend) Find() ([]DeviceRef, error) { return b.refs, nil }
