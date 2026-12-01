package panel

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"testing"
	"time"
)

// scriptT records writes and answers reads from a reply function.
type scriptT struct {
	writes [][]byte
	eps    []byte
	reply  func(last []byte) []byte
	queue  [][]byte
	hid    bool // behaves like a HID transport (report id first)
	outLen int
}

func (s *scriptT) Write(ep byte, data []byte, _ time.Duration) (int, error) {
	s.writes = append(s.writes, append([]byte(nil), data...))
	s.eps = append(s.eps, ep)
	if s.reply != nil {
		if r := s.reply(data); r != nil {
			s.queue = append(s.queue, r)
		}
	}
	return len(data), nil
}

func (s *scriptT) Read(ep byte, n int, _ time.Duration) ([]byte, error) {
	if len(s.queue) == 0 {
		return nil, errors.New("timeout")
	}
	r := s.queue[0]
	s.queue = s.queue[1:]
	return r, nil
}

func (s *scriptT) ResetPipes() error { return nil }
func (s *scriptT) Close() error      { return nil }
func (s *scriptT) Flush()            {}

// hidScriptT adds the HID report interface.
type hidScriptT struct{ scriptT }

func (h *hidScriptT) ReportLen() int { return h.outLen - 1 }
func (h *hidScriptT) WriteReports(id byte, data []byte, timeout time.Duration) error {
	size := h.outLen - 1
	for off := 0; off < len(data); off += size {
		end := min(off+size, len(data))
		pk := make([]byte, h.outLen)
		pk[0] = id
		copy(pk[1:], data[off:end])
		h.Write(0, pk, timeout)
	}
	return nil
}

func TestParseUSBID(t *testing.T) {
	for in, want := range map[string][2]uint16{
		`USB\VID_87AD&PID_70DB\0596`:                {0x87AD, 0x70DB},
		`\\?\hid#vid_1e71&pid_3008#7&1&0000#{4d1e}`: {0x1E71, 0x3008},
		`USB\VID_1B1C&PID_0C39&MI_00\6&2`:           {0x1B1C, 0x0C39},
	} {
		v, p, ok := ParseUSBID(in)
		if !ok || v != want[0] || p != want[1] {
			t.Errorf("%s -> %04x:%04x %v", in, v, p, ok)
		}
	}
	if Lookup(0x87AD, 0x70DB) == nil || Lookup(0x1E71, 0x300C) == nil || Lookup(0x1234, 0x5678) != nil {
		t.Fatal("catalog lookup")
	}
}

func TestCatalogUnique(t *testing.T) {
	seen := map[[2]uint16]bool{}
	for _, m := range Catalog {
		k := [2]uint16{m.VID, m.PID}
		if seen[k] {
			t.Errorf("duplicate %04x:%04x", m.VID, m.PID)
		}
		seen[k] = true
		if m.Driver == nil || m.Name == "" || m.Vendor == "" {
			t.Errorf("incomplete entry %+v", m)
		}
	}
}

func TestHID2HandshakeOverHID(t *testing.T) {
	h := &hidScriptT{scriptT{outLen: 513}}
	h.reply = func(d []byte) []byte {
		if bytes.Equal(d[1:5], trH2Magic) && d[13] == 1 {
			r := make([]byte, 513)
			copy(r[1:], trH2Magic)
			r[1+4], r[1+5], r[1+12] = 1, 58, 1 // SUB 1, PM 58
			return r
		}
		return nil
	}
	p, err := trHID2{}.Handshake(h, Lookup(0x0416, 0x5302))
	if err != nil {
		t.Fatal(err)
	}
	if p.Width != 320 || p.Height != 240 || p.Format != FormatRGB565 || p.BigEndian || p.EncodeBase != 90 {
		t.Fatalf("PM 58 profile %+v", p)
	}
	if len(h.writes) != 1 || len(h.writes[0]) != 513 || h.writes[0][0] != 0 {
		t.Fatalf("hello not sent as one 513-byte report: %d writes", len(h.writes))
	}
}

func TestHID2Frame(t *testing.T) {
	p := fblProfile(128, 128, 1) // Trofeo Vision 1280x480 JPEG
	if p.Width != 1280 || p.Height != 480 || p.Format != FormatJPEG {
		t.Fatalf("fbl 128 profile %+v", p)
	}
	f := trHID2Frame(p, []byte{0xFF, 0xD8, 1, 2, 3})
	if len(f)%512 != 0 || !bytes.Equal(f[:4], trH2Magic) || f[4] != 2 || f[6] != 0 || f[12] != 2 {
		t.Fatalf("header % x", f[:20])
	}
	if binary.LittleEndian.Uint16(f[8:]) != 1280 || binary.LittleEndian.Uint16(f[10:]) != 480 || binary.LittleEndian.Uint32(f[16:]) != 5 {
		t.Fatalf("header fields % x", f[:20])
	}
	r := trHID2Frame(fblProfile(58, 58, 0), make([]byte, 320*240*2))
	if r[6] != 1 || binary.LittleEndian.Uint16(r[8:]) != 240 || binary.LittleEndian.Uint16(r[10:]) != 320 {
		t.Fatalf("RGB565 header % x", r[:20])
	}
}

func TestFBLProfiles(t *testing.T) {
	cases := []struct {
		fbl     int
		pm, sub byte
		w, h    int
		f       Format
		be      bool
	}{
		{36, 36, 0, 240, 240, FormatRGB565, false},
		{100, 100, 0, 320, 320, FormatRGB565, true},
		{224, 10, 0, 960, 540, FormatJPEG, false},
		{192, 69, 0, 1920, 440, FormatJPEG, false},
		{54, 54, 4, 360, 360, FormatRGB565, false},
		{54, 54, 1, 360, 360, FormatJPEG, false},
		{fblFor(32, 0), 32, 0, 320, 320, FormatRGB565, true},
		{fblFor(1, 48), 1, 48, 1600, 720, FormatJPEG, false},
	}
	for _, c := range cases {
		p := fblProfile(c.fbl, c.pm, c.sub)
		if p.Width != c.w || p.Height != c.h || p.Format != c.f || p.BigEndian != c.be {
			t.Errorf("fbl %d pm %d: %+v", c.fbl, c.pm, p)
		}
	}
}

func TestF5(t *testing.T) {
	hello := f5Hello()
	if len(hello) != 1040 || !bytes.Equal(hello[:8], f5Cmd) || binary.LittleEndian.Uint32(hello[12:]) != 1024 {
		t.Fatalf("hello % x", hello[:16])
	}
	s := &scriptT{}
	s.reply = func(d []byte) []byte {
		if len(d) == 1040 {
			r := make([]byte, 1024)
			r[0] = 0x65
			return r
		}
		if len(d) > 1040 {
			return make([]byte, 16)
		}
		return nil
	}
	p, err := trF5{}.Handshake(s, nil)
	if err != nil || p.Width != 320 || p.Height != 320 || !p.BigEndian {
		t.Fatalf("handshake %+v %v", p, err)
	}
	f := f5FrameBytes(p, make([]byte, 100))
	if len(f) != 16+204800 || !bytes.Equal(f[:8], f5Frame) || binary.LittleEndian.Uint32(f[12:]) != 204800 {
		t.Fatalf("frame header % x len %d", f[:16], len(f))
	}
	if s.eps[0] != 0x02 {
		t.Fatalf("hello on ep %#x", s.eps[0])
	}
}

func TestLY(t *testing.T) {
	if h := lyHello(false); len(h) != 2048 || h[0] != 2 || h[1] != 0xFF || h[8] != 1 {
		t.Fatal("LY hello")
	}
	if h := lyHello(true); len(h) != 512 {
		t.Fatal("LY1 hello")
	}
	resp := make([]byte, 512)
	resp[0], resp[1], resp[8], resp[20], resp[22] = 3, 0xFF, 1, 1, 4
	p, err := parseLY(resp, false)
	if err != nil || p.PM != 65 || p.SUB != 5 || p.Width != 1920 || p.Height != 462 {
		t.Fatalf("LY parse %+v %v", p, err)
	}
	payload := make([]byte, 1000)
	for i := range payload {
		payload[i] = byte(i)
	}
	c := lyChunks(payload, false)
	if len(c) != 4*512 { // 3 chunks padded to 4
		t.Fatalf("LY chunk buffer %d bytes", len(c))
	}
	if c[0] != 1 || c[1] != 0xFF || binary.LittleEndian.Uint32(c[2:]) != 1000 || binary.LittleEndian.Uint16(c[6:]) != 496 ||
		c[8] != 1 || binary.LittleEndian.Uint16(c[9:]) != 3 || binary.LittleEndian.Uint16(c[11:]) != 0 {
		t.Fatalf("chunk 0 header % x", c[:16])
	}
	last := c[2*512:]
	if binary.LittleEndian.Uint16(last[6:]) != 1000-2*496 || binary.LittleEndian.Uint16(last[11:]) != 2 || last[16] != payload[992] {
		t.Fatalf("last chunk % x", last[:20])
	}
	if c1 := lyChunks(payload, true); len(c1) != 3*512 || c1[8] != 2 {
		t.Fatalf("LY1 chunks %d", len(c1))
	}
}

func TestSCSIChunks(t *testing.T) {
	got := scsiChunks(320, 320)
	if len(got) != 4 || got[0] != [2]int{0x101F5, 0x10000} || got[3] != [2]int{0x030101F5, 0x2000} {
		t.Fatalf("320x320 chunks %#v", got)
	}
	got = scsiChunks(320, 240)
	if len(got) != 3 || got[0][1] != 0xE100 || got[2][1] != 0x9600 {
		t.Fatalf("320x240 chunks %#v", got)
	}
	cdb := scsiCDB(0xF5, 0xE100)
	if cdb[0] != 0xF5 || cdb[1] != 0 || binary.LittleEndian.Uint32(cdb[12:]) != 0xE100 || len(cdb) != 16 {
		t.Fatalf("cdb % x", cdb)
	}
}

func TestCorsairPackets(t *testing.T) {
	jpeg := make([]byte, 2500)
	pk := corsairPackets(jpeg)
	if len(pk) != 3 {
		t.Fatalf("%d packets", len(pk))
	}
	for i, p := range pk {
		if len(p) != 1024 || p[0] != 2 || p[1] != 5 || p[2] != 0x40 || int(binary.LittleEndian.Uint16(p[4:])) != i {
			t.Fatalf("packet %d header % x", i, p[:8])
		}
	}
	if pk[0][3] != 0 || pk[2][3] != 1 || binary.LittleEndian.Uint16(pk[2][6:]) != 2500-2*1016 {
		t.Fatal("end flag / length")
	}
	if one := corsairPackets(make([]byte, 1016)); len(one) != 1 || one[0][3] != 1 {
		t.Fatal("exact-fit packet")
	}
}

// krakenSim answers Kraken HID commands like the firmware does.
func krakenSim(fwMajor byte) func([]byte) []byte {
	return func(d []byte) []byte {
		if len(d) != 64 {
			return nil // bulk data
		}
		r := make([]byte, 64)
		r[0], r[1] = d[0]+1, d[1]
		switch d[0] {
		case 0x10:
			r[0x11] = fwMajor
		case 0x30:
			if d[1] == 0x02 {
				return nil
			}
			r[0x1A] = 1
		}
		r[14] = 1
		return r
	}
}

func TestKrakenQ565(t *testing.T) {
	s := &scriptT{}
	s.reply = krakenSim(1)
	m := Lookup(0x1E71, 0x3012)
	p, err := m.Driver.Handshake(s, m)
	if err != nil {
		t.Fatal(err)
	}
	if p.Format != FormatQ565 || p.Width != 640 || !p.Round {
		t.Fatalf("profile %+v", p)
	}
	// brightness write keeps the orientation it read (1)
	found := false
	for _, w := range s.writes {
		if w[0] == 0x30 && w[1] == 0x02 && w[3] == 100 && w[7] == 1 {
			found = true
		}
	}
	if !found {
		t.Fatal("brightness command missing")
	}
	s.writes, s.eps = nil, nil
	if err := m.Driver.WriteFrame(s, p, []byte("q565data"), time.Second); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(s.writes[0][:5], []byte{0x36, 0x01, 0x00, 0x01, 0x08}) {
		t.Fatalf("start % x", s.writes[0][:5])
	}
	h := s.writes[1]
	if s.eps[1] != krakenBulkEP || !bytes.Equal(h[:12], krakenBulkMagic) || h[12] != 8 || binary.LittleEndian.Uint32(h[16:]) != 8 {
		t.Fatalf("bulk header % x", h)
	}
	if string(s.writes[2]) != "q565data" || s.writes[3][0] != 0x36 || s.writes[3][1] != 0x02 {
		t.Fatal("data/end")
	}
	m.Driver.(sessionEnder).End(s)
}

func TestKrakenBuckets(t *testing.T) {
	s := &scriptT{}
	s.reply = krakenSim(1)
	m := Lookup(0x1E71, 0x3008)
	p, err := m.Driver.Handshake(s, m)
	if err != nil {
		t.Fatal(err)
	}
	if p.Format != FormatRGBX || p.Width != 320 {
		t.Fatalf("profile %+v", p)
	}
	var creates [][]byte
	for _, w := range s.writes {
		if w[0] == 0x32 && w[1] == 0x01 {
			creates = append(creates, w)
		}
	}
	if len(creates) != 2 {
		t.Fatalf("%d bucket creates", len(creates))
	}
	units := 320*320*4/1024 + 1 // 401
	if c := creates[1]; c[2] != 1 || c[3] != 2 || int(c[4])|int(c[5])<<8 != units || int(c[6])|int(c[7])<<8 != units || c[8] != 1 {
		t.Fatalf("bucket 1 create % x", c[:9])
	}
	for frame := 0; frame < 2; frame++ {
		s.writes = nil
		if err := m.Driver.WriteFrame(s, p, make([]byte, 320*320*4), time.Second); err != nil {
			t.Fatal(err)
		}
		if s.writes[0][2] != byte(frame) || s.writes[len(s.writes)-1][0] != 0x38 || s.writes[len(s.writes)-1][3] != byte(frame) {
			t.Fatalf("frame %d did not use bucket %d", frame, frame)
		}
	}
	m.Driver.(sessionEnder).End(s)
}

func TestKrakenAutoFirmware2(t *testing.T) {
	s := &scriptT{}
	s.reply = krakenSim(2)
	m := Lookup(0x1E71, 0x300E)
	p, err := m.Driver.Handshake(s, m)
	if err != nil || p.Format != FormatRGB565 || !p.BigEndian || p.Width != 240 {
		t.Fatalf("profile %+v %v", p, err)
	}
	m.Driver.(sessionEnder).End(s)
}

func TestLinkStreamsHIDPanel(t *testing.T) {
	// A Thermalright HID panel end to end through the watchdog.
	f := &hidFake{}
	l := NewLink(f, Options{Keepalive: 30 * time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go l.Run(ctx)
	waitFor(t, "connect", 3*time.Second, func() bool { _, _, ok := l.Profile(); return ok })
	p, gen, _ := l.Profile()
	if p.Width != 320 || p.Height != 240 {
		t.Fatalf("profile %+v", p)
	}
	l.Submit(make([]byte, 320*240*2), gen)
	waitFor(t, "frames", 3*time.Second, func() bool { return l.Status().FramesSent >= 2 })
}

type hidFake struct{}

func (hidFake) Find() ([]DeviceRef, error) {
	return []DeviceRef{{HIDPath: "fake", InstanceID: `USB\VID_0416&PID_5302\X`, Model: Lookup(0x0416, 0x5302)}}, nil
}
func (hidFake) Open(DeviceRef) (Transport, error) {
	h := &hidScriptT{scriptT{outLen: 513}}
	h.reply = func(d []byte) []byte {
		if bytes.Equal(d[1:5], trH2Magic) && d[1+4] == 0 && d[1+12] == 1 {
			r := make([]byte, 513)
			copy(r[1:], trH2Magic)
			r[1+5], r[1+12] = 51, 1
			return r
		}
		return nil
	}
	return h, nil
}
func (hidFake) RestartDevice(DeviceRef) error { return nil }
func (hidFake) Reinstall(DeviceRef) error     { return nil }
func (hidFake) Rescan() error                 { return nil }
