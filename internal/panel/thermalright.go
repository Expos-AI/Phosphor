package panel

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"time"
)

// Thermalright panel families. Wire details follow the protocol notes of the
// open-source thermalright-trcc-linux project (protocol facts only, no code).

// ---- bulk USB (87AD:70DB), the original Phosphor target ----

type trBulk struct{}

func (trBulk) Keepalive() time.Duration { return 0 }

func (trBulk) Handshake(t Transport, m *Model) (Profile, error) {
	if _, err := t.Write(EPOut, HandshakeRequest(), time.Second); err != nil {
		return Profile{}, err
	}
	resp, err := t.Read(EPIn, HandshakeReadSize, time.Second)
	if err != nil {
		return Profile{}, err
	}
	return ParseHandshake(resp)
}

func (d trBulk) Check(t Transport, p Profile) error {
	p2, err := d.Handshake(t, nil)
	if err != nil {
		return err
	}
	if !p2.Same(p) {
		return fmt.Errorf("identity changed (%s -> %s)", p, p2)
	}
	return nil
}

func (trBulk) WriteFrame(t Transport, p Profile, payload []byte, timeout time.Duration) error {
	frame := append(FrameHeader(p, len(payload)), payload...)
	if err := writeStream(t, EPOut, frame, WriteChunkSize, timeout); err != nil {
		return err
	}
	if len(frame)%512 == 0 {
		if _, err := t.Write(EPOut, nil, timeout); err != nil {
			return err
		}
	}
	return nil
}

// ---- FBL table shared by the HID, F5 and SCSI families ----

type fblInfo struct {
	w, h      int
	jpeg      bool
	bigEndian bool
	rotate    bool // composed landscape, sent turned 90° (portrait raster)
}

var fblTable = map[int]fblInfo{
	36: {240, 240, false, false, false}, 37: {240, 240, false, false, false},
	49: {320, 240, false, true, true},
	50: {320, 240, false, false, true}, 51: {320, 240, false, false, true},
	52: {320, 240, false, false, true}, 53: {320, 240, false, false, true},
	54: {360, 360, true, false, false},
	58: {320, 240, false, false, true},
	59: {640, 172, false, false, true},
	60: {320, 176, false, false, true},
	64: {640, 480, false, false, true},
	72: {480, 480, false, false, false}, 129: {480, 480, false, false, false},
	100: {320, 320, false, true, false}, 101: {320, 320, false, true, false}, 102: {320, 320, false, true, false},
	114: {1600, 720, true, false, false},
	128: {1280, 480, true, false, false},
	192: {1920, 462, true, false, false},
	224: {854, 480, true, false, false},
}

var pmToFBL = map[byte]int{
	5: 50, 7: 64, 9: 224, 10: 224, 11: 224, 12: 224, 13: 224, 14: 64, 15: 224,
	16: 224, 17: 224, 18: 224, 20: 224, 32: 100, 50: 50, 63: 114, 64: 114,
	65: 192, 66: 192, 68: 192, 69: 192,
}

var fbl224ByPM = map[byte]res{9: {854, 480}, 10: {960, 540}, 11: {854, 480}, 12: {800, 480},
	13: {960, 320}, 15: {640, 172}, 16: {960, 540}, 17: {960, 320}, 18: {960, 320}, 20: {854, 480}}
var fbl192ByPM = map[byte]res{1: {1920, 462}, 65: {1920, 462}, 66: {1920, 462}, 68: {1280, 480}, 69: {1920, 440}}

func fblFor(pm, sub byte) int {
	if pm == 1 && sub == 48 {
		return 114
	}
	if pm == 1 && sub == 49 {
		return 192
	}
	if f, ok := pmToFBL[pm]; ok {
		return f
	}
	return int(pm)
}

// fblProfile builds a drawing profile from an FBL code (plus PM/SUB, which
// pick the resolution for the shared codes and the JPEG encode angle).
func fblProfile(fbl int, pm, sub byte) Profile {
	info, known := fblTable[fbl]
	if !known {
		info = fblInfo{320, 320, false, true, false}
	}
	r := res{info.w, info.h}
	switch fbl {
	case 224:
		if v, ok := fbl224ByPM[pm]; ok {
			r = v
		}
	case 192:
		if v, ok := fbl192ByPM[pm]; ok {
			r = v
		}
	}
	if fbl == 54 && sub == 4 {
		info.jpeg = false
	}
	p := Profile{PM: pm, SUB: sub, Width: r.w, Height: r.h, JPEG: info.jpeg, BigEndian: info.bigEndian,
		EncodeInvert: true, Known: known, Vendor: "Thermalright"}
	if info.jpeg {
		p.Format = FormatJPEG
		if rot, ok := jpegRotations[r]; ok {
			p.EncodeBase = rot.base
			for _, s := range rot.altSubs {
				if s == sub {
					p.EncodeBase = rot.alt
				}
			}
			p.EncodeInvert = !rot.noInvert
		}
	} else {
		p.Format = FormatRGB565
		if info.rotate {
			p.EncodeBase = 90
		}
	}
	if known {
		p.Model = fmt.Sprintf("%dx%d panel", r.w, r.h)
	} else {
		p.Model = fmt.Sprintf("unknown FBL %d (using 320x320)", fbl)
	}
	return p
}

// ---- HID "type 2" (0416:5302) ----

var trH2Magic = []byte{0xDA, 0xDB, 0xDC, 0xDD}

type trHID2 struct{}

func (trHID2) Keepalive() time.Duration       { return 0 }
func (trHID2) Check(Transport, Profile) error { return nil }

func trHID2Hello() []byte {
	b := make([]byte, 512)
	copy(b, trH2Magic)
	b[12] = 1
	return b
}

func (trHID2) Handshake(t Transport, m *Model) (Profile, error) {
	var last error
	for attempt := 0; attempt < 3; attempt++ {
		if err := writeStream(t, 0x02, trHID2Hello(), 512, time.Second); err != nil {
			last = err
			continue
		}
		time.Sleep(50 * time.Millisecond)
		resp, err := readStream(t, EPIn, 512, 2*time.Second)
		if err != nil {
			last = err
			continue
		}
		p, err := parseHID2(resp)
		if err == nil {
			return p, nil
		}
		last = err
		time.Sleep(200 * time.Millisecond)
	}
	return Profile{}, last
}

func parseHID2(resp []byte) (Profile, error) {
	if len(resp) < 6 || !bytes.Equal(resp[:4], trH2Magic) {
		return Profile{}, fmt.Errorf("unexpected reply (%d bytes)", len(resp))
	}
	if len(resp) >= 20 && resp[12] != 1 {
		return Profile{}, errors.New("panel did not accept the hello")
	}
	pm, sub := resp[5], resp[4]
	if pm == 0 {
		return Profile{}, errors.New("reply has no model byte")
	}
	return fblProfile(fblFor(pm, sub), pm, sub), nil
}

func trHID2Frame(p Profile, payload []byte) []byte {
	h := make([]byte, 20)
	copy(h, trH2Magic)
	h[4] = 0x02 // picture
	if p.Format == FormatJPEG {
		binary.LittleEndian.PutUint16(h[8:], uint16(p.Width))
		binary.LittleEndian.PutUint16(h[10:], uint16(p.Height))
	} else {
		h[6] = 0x01
		binary.LittleEndian.PutUint16(h[8:], 240) // fixed by the vendor app
		binary.LittleEndian.PutUint16(h[10:], 320)
	}
	h[12] = 0x02
	binary.LittleEndian.PutUint32(h[16:], uint32(len(payload)))
	f := append(h, payload...)
	if pad := (512 - len(f)%512) % 512; pad > 0 {
		f = append(f, make([]byte, pad)...)
	}
	return f
}

func (trHID2) WriteFrame(t Transport, p Profile, payload []byte, timeout time.Duration) error {
	// The firmware only latches a frame that arrives as 512-byte pieces.
	return writeStream(t, 0x02, trHID2Frame(p, payload), 512, timeout)
}

// ---- F5 protocol (0418:5303, 0418:5304, 0416:5406) ----

var (
	f5Cmd   = []byte{0xF5, 0x00, 0x01, 0x00, 0xBC, 0xFF, 0xB6, 0xC8}
	f5Frame = []byte{0xF5, 0x01, 0x01, 0x00, 0xBC, 0xFF, 0xB6, 0xC8}
)

const f5Payload = 320 * 320 * 2

type trF5 struct{}

func (trF5) Keepalive() time.Duration       { return 0 }
func (trF5) Check(Transport, Profile) error { return nil }

func f5Hello() []byte {
	b := make([]byte, 16+1024)
	copy(b, f5Cmd)
	b[13] = 0x04 // 1024, little-endian at [12:16]
	return b
}

func (trF5) Handshake(t Transport, m *Model) (Profile, error) {
	var last error
	for attempt := 0; attempt < 3; attempt++ {
		if err := writeStream(t, 0x02, f5Hello(), 16*1024, time.Second); err != nil {
			last = err
			continue
		}
		time.Sleep(50 * time.Millisecond)
		resp, err := readStream(t, EPIn, 1024, 2*time.Second)
		if err != nil {
			last = err
			continue
		}
		if len(resp) < 14 || (resp[0] != 0x36 && resp[0] != 0x65 && resp[0] != 0x66) {
			last = fmt.Errorf("unexpected reply (%d bytes, first byte %#x)", len(resp), firstByte(resp))
			continue
		}
		fbl := int(resp[0]) - 1
		p := fblProfile(fbl, byte(fbl), 0)
		return p, nil
	}
	return Profile{}, last
}

func firstByte(b []byte) byte {
	if len(b) == 0 {
		return 0
	}
	return b[0]
}

func f5FrameBytes(p Profile, payload []byte) []byte {
	size := f5Payload
	if p.Width*p.Height*2 == 320*240*2 {
		size = 320 * 240 * 2
	}
	f := make([]byte, 16+size)
	copy(f, f5Frame)
	binary.LittleEndian.PutUint32(f[12:], uint32(size))
	copy(f[16:], payload)
	return f
}

func (trF5) WriteFrame(t Transport, p Profile, payload []byte, timeout time.Duration) error {
	if err := writeStream(t, 0x02, f5FrameBytes(p, payload), 64*1024, timeout); err != nil {
		return err
	}
	_, _ = readStream(t, EPIn, 16, 200*time.Millisecond) // ack; content unused
	return nil
}

// ---- LY chunked bulk (0416:5408 LY, 0416:5409 LY1) ----

type trLY struct{ v1 bool }

func (trLY) Keepalive() time.Duration       { return 0 }
func (trLY) Check(Transport, Profile) error { return nil }

func lyHello(v1 bool) []byte {
	n := 2048
	if v1 {
		n = 512
	}
	b := make([]byte, n)
	b[0], b[1], b[8] = 0x02, 0xFF, 0x01
	return b
}

func (d trLY) Handshake(t Transport, m *Model) (Profile, error) {
	if _, err := t.Write(0x01, lyHello(d.v1), time.Second); err != nil {
		return Profile{}, err
	}
	resp, err := t.Read(EPIn, 512, time.Second)
	if err != nil {
		return Profile{}, err
	}
	return parseLY(resp, d.v1)
}

func parseLY(resp []byte, v1 bool) (Profile, error) {
	if len(resp) < 37 || resp[0] != 3 || resp[1] != 0xFF || resp[8] != 1 {
		return Profile{}, fmt.Errorf("unexpected reply (%d bytes)", len(resp))
	}
	var pm, sub byte
	if !v1 {
		raw := resp[20]
		if raw <= 3 {
			raw = 1
		}
		pm, sub = 64+raw, resp[22]+1
	} else {
		pm, sub = 49+resp[20], resp[22]
	}
	return ProfileFor(pm, sub), nil
}

// lyChunks slices a payload into 512-byte chunks: 16-byte header + 496 bytes.
func lyChunks(payload []byte, v1 bool) []byte {
	const data = 496
	total := len(payload)
	n := total/data + 1
	last := total % data
	cmd := byte(1)
	if v1 {
		cmd = 2
	}
	padded := n
	if !v1 && padded%4 != 0 {
		padded += 4 - padded%4
	}
	out := make([]byte, padded*512)
	for i := 0; i < n; i++ {
		c := out[i*512:]
		ln := data
		if i == n-1 {
			ln = last
		}
		c[0], c[1] = 0x01, 0xFF
		binary.LittleEndian.PutUint32(c[2:], uint32(total))
		binary.LittleEndian.PutUint16(c[6:], uint16(ln))
		c[8] = cmd
		binary.LittleEndian.PutUint16(c[9:], uint16(n))
		binary.LittleEndian.PutUint16(c[11:], uint16(i))
		copy(c[16:16+ln], payload[i*data:i*data+ln])
	}
	return out
}

func (d trLY) WriteFrame(t Transport, p Profile, payload []byte, timeout time.Duration) error {
	buf := lyChunks(payload, d.v1)
	for pos := 0; pos < len(buf); pos += 4096 {
		end := min(pos+4096, len(buf))
		if _, err := t.Write(0x01, buf[pos:end], timeout); err != nil {
			return err
		}
	}
	_, _ = t.Read(EPIn, 512, time.Second) // ack; content unused
	return nil
}

// ---- USB mass storage, SCSI pass-through (87CD:70DB, 0402:3922) ----

type trSCSI struct{}

func (trSCSI) Keepalive() time.Duration       { return 0 }
func (trSCSI) Check(Transport, Profile) error { return nil }

const scsiPollSize = 0xE100

func scsiCDB(cmd uint32, size int) []byte {
	c := make([]byte, 16)
	binary.LittleEndian.PutUint32(c, cmd)
	binary.LittleEndian.PutUint32(c[12:], uint32(size))
	return c
}

func (trSCSI) Handshake(t Transport, m *Model) (Profile, error) {
	ct, ok := t.(CDBTransport)
	if !ok {
		return Profile{}, errors.New("SCSI panel needs a pass-through transport")
	}
	var resp []byte
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		resp, err = ct.ReadCDB(scsiCDB(0xF5, scsiPollSize), scsiPollSize, 10*time.Second)
		if err != nil {
			return Profile{}, fmt.Errorf("poll: %w", err)
		}
		if len(resp) >= 8 && bytes.Equal(resp[4:8], []byte{0xA1, 0xA2, 0xA3, 0xA4}) {
			time.Sleep(3 * time.Second) // still booting
			continue
		}
		break
	}
	if len(resp) == 0 {
		return Profile{}, errors.New("poll returned nothing")
	}
	fbl := int(resp[0])
	time.Sleep(time.Second) // the panel resets its USB side after the poll
	if err := ct.SendCDB(scsiCDB(0x1F5, scsiPollSize), make([]byte, scsiPollSize), 10*time.Second); err != nil {
		return Profile{}, fmt.Errorf("init: %w", err)
	}
	time.Sleep(100 * time.Millisecond)
	p := fblProfile(fbl, byte(fbl), 0)
	p.Format, p.JPEG = FormatRGB565, false
	if fbl == 51 {
		p.BigEndian = true
	}
	return p, nil
}

// scsiChunks returns (cmd, size) pairs for a frame of w x h RGB565 pixels.
func scsiChunks(w, h int) [][2]int {
	total := w * h * 2
	size := 0x10000
	if w*h <= 76800 {
		size = 0xE100
	}
	var out [][2]int
	for i, off := 0, 0; off < total; i, off = i+1, off+size {
		out = append(out, [2]int{0x101F5 | i<<24, min(size, total-off)})
	}
	return out
}

func (trSCSI) WriteFrame(t Transport, p Profile, payload []byte, timeout time.Duration) error {
	ct, ok := t.(CDBTransport)
	if !ok {
		return errors.New("SCSI panel needs a pass-through transport")
	}
	need := p.Width * p.Height * 2
	if len(payload) < need {
		payload = append(payload, make([]byte, need-len(payload))...)
	}
	off := 0
	for _, c := range scsiChunks(p.Width, p.Height) {
		if err := ct.SendCDB(scsiCDB(uint32(c[0]), c[1]), payload[off:off+c[1]], 5*time.Second); err != nil {
			return fmt.Errorf("chunk at %d: %w", off, err)
		}
		off += c[1]
	}
	return nil
}
