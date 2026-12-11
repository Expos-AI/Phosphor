package panel

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/Expos-AI/phosphor/internal/logx"
)

// ---- NZXT Kraken (Z3, 2023, 2023 Elite, 2024 Elite RGB, 2024 Plus) ----
//
// Control goes over 64-byte HID reports whose first byte is the report id
// (the command); images go over a WinUSB bulk pipe. Protocol as documented
// by liquidctl and AIOLCDUnchained.

type krakenMode int

const (
	krakenBuckets krakenMode = iota // RGBX image into alternating memory buckets
	krakenQ565                      // Q565 straight to the frame buffer (Elite)
	krakenAuto                      // 240x240 models: RGB565 on firmware 2.x, else buckets
	krakenRGB565                    // RGB565 straight to the frame buffer (firmware 2.x)
)

const (
	krakenBulkEP   = 0x02
	krakenHIDLen   = 64
	krakenBuckets2 = 2
)

var krakenBulkMagic = []byte{0x12, 0xFA, 0x01, 0xE8, 0xAB, 0xCD, 0xEF, 0x98, 0x76, 0x54, 0x32, 0x10}

type kraken struct{ mode krakenMode }

// krakenState is per-connection state kept between frames.
type krakenState struct {
	mu     sync.Mutex
	next   int
	mode   krakenMode
	fw     [3]byte
	ready  bool
	bucket int // bucket size in bytes
}

var krakenStates sync.Map // Transport -> *krakenState

func (kraken) Keepalive() time.Duration { return 2 * time.Second }

// End drops the per-connection state.
func (kraken) End(t Transport)                { krakenStates.Delete(t) }
func (kraken) Check(Transport, Profile) error { return nil }

func krakenWrite(t Transport, cmd ...byte) error {
	b := make([]byte, krakenHIDLen)
	copy(b, cmd)
	_, err := t.Write(0, b, time.Second)
	return err
}

// krakenReadUntil reads reports until one starts with prefix (status reports
// arrive unprompted in between).
func krakenReadUntil(t Transport, a, b byte) ([]byte, error) {
	for i := 0; i < 50; i++ {
		r, err := t.Read(0, krakenHIDLen, time.Second)
		if err != nil {
			return nil, err
		}
		if len(r) >= 2 && r[0] == a && r[1] == b {
			return r, nil
		}
	}
	return nil, fmt.Errorf("no %02x %02x reply", a, b)
}

func krakenCmd(t Transport, reply byte, cmd ...byte) (bool, error) {
	if f, ok := t.(Flusher); ok {
		f.Flush()
	}
	if err := krakenWrite(t, cmd...); err != nil {
		return false, err
	}
	r, err := krakenReadUntil(t, reply, cmd[1])
	if err != nil {
		return false, err
	}
	return len(r) > 14 && r[14] == 1, nil
}

func (k kraken) Handshake(t Transport, m *Model) (Profile, error) {
	if m == nil {
		return Profile{}, errors.New("unknown Kraken model")
	}
	if f, ok := t.(Flusher); ok {
		f.Flush()
	}
	st := &krakenState{mode: k.mode}
	if err := krakenWrite(t, 0x10, 0x01); err != nil {
		return Profile{}, err
	}
	r, err := krakenReadUntil(t, 0x11, 0x01)
	if err != nil {
		return Profile{}, fmt.Errorf("firmware query: %w", err)
	}
	if len(r) > 0x13 {
		st.fw = [3]byte{r[0x11], r[0x12], r[0x13]}
	}
	// Read the current orientation so setting full brightness keeps it. The
	// two travel in one command, so when the read fails the brightness is
	// left alone rather than the stored rotation reset to 0.
	err = krakenWrite(t, 0x30, 0x01)
	if err == nil {
		r, err = krakenReadUntil(t, 0x31, 0x01)
	}
	if err == nil && len(r) <= 0x1A {
		err = fmt.Errorf("short reply (%d bytes)", len(r))
	}
	if err != nil {
		logx.Debug("kraken: reading the orientation: %v; leaving brightness as it is", err)
	} else if err := krakenWrite(t, 0x30, 0x02, 0x01, 100, 0x00, 0x00, 0x01, r[0x1A]); err != nil {
		logx.Debug("kraken: setting brightness: %v", err)
	}

	if st.mode == krakenAuto {
		if st.fw[0] == 2 {
			st.mode = krakenRGB565
		} else {
			st.mode = krakenBuckets
		}
	}
	p := Profile{Width: m.Width, Height: m.Height, Round: true, Vendor: m.Vendor, Model: m.Name, Known: true}
	switch st.mode {
	case krakenQ565:
		p.Format = FormatQ565
		if _, err := krakenCmd(t, 0x39, 0x38, 0x01, 0x02, 0x00); err != nil { // liquid mode
			return Profile{}, err
		}
		time.Sleep(100 * time.Millisecond)
		if _, err := krakenCmd(t, 0x39, 0x38, 0x01, 0x04, 0x00); err != nil { // bucket mode
			return Profile{}, err
		}
	case krakenRGB565:
		p.Format, p.BigEndian = FormatRGB565, true
	default:
		p.Format = FormatRGBX
		st.bucket = m.Width * m.Height * 4
		if _, err := krakenCmd(t, 0x39, 0x38, 0x01, 0x02, 0x00); err != nil {
			return Profile{}, err
		}
		time.Sleep(100 * time.Millisecond)
		for b := 0; b < 16; b++ {
			for try := 0; try < 3; try++ {
				if ok, err := krakenCmd(t, 0x33, 0x32, 0x02, byte(b)); err != nil || ok {
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
		}
		units := int(math.Ceil(float64(st.bucket)/1024 + 1))
		for b := 0; b < krakenBuckets2; b++ {
			addr := b * units
			ok, err := krakenCmd(t, 0x33, 0x32, 0x01, byte(b), byte(b+1),
				byte(addr), byte(addr>>8), byte(units), byte(units>>8), 0x01)
			if err != nil {
				return Profile{}, err
			}
			if !ok {
				return Profile{}, fmt.Errorf("could not set up image bucket %d", b)
			}
		}
		if _, err := krakenCmd(t, 0x39, 0x38, 0x01, 0x04, 0x00); err != nil {
			return Profile{}, err
		}
	}
	p.SUB = st.fw[0]
	st.ready = true
	krakenStates.Store(t, st)
	return p, nil
}

func krakenBulk(t Transport, kind byte, data []byte, timeout time.Duration) error {
	h := make([]byte, 20)
	copy(h, krakenBulkMagic)
	h[12] = kind
	binary.LittleEndian.PutUint32(h[16:], uint32(len(data)))
	if _, err := t.Write(krakenBulkEP, h, timeout); err != nil {
		return err
	}
	for off := 0; off < len(data); off += 1 << 20 {
		end := min(off+1<<20, len(data))
		if _, err := t.Write(krakenBulkEP, data[off:end], timeout); err != nil {
			return err
		}
	}
	return nil
}

func (k kraken) WriteFrame(t Transport, p Profile, payload []byte, timeout time.Duration) error {
	v, ok := krakenStates.Load(t)
	if !ok {
		return errors.New("Kraken not initialised")
	}
	st := v.(*krakenState)
	st.mu.Lock()
	defer st.mu.Unlock()
	switch st.mode {
	case krakenQ565:
		if ok, err := krakenCmd(t, 0x37, 0x36, 0x01, 0x00, 0x01, 0x08); err != nil || !ok {
			return orFail(err, "Kraken refused the frame")
		}
		if err := krakenBulk(t, 0x08, payload, timeout); err != nil {
			return err
		}
		if _, err := krakenCmd(t, 0x37, 0x36, 0x02); err != nil {
			return err
		}
	case krakenRGB565:
		if _, err := krakenCmd(t, 0x37, 0x36, 0x01, 0x00, 0x01, 0x06); err != nil {
			return err
		}
		if err := krakenBulk(t, 0x06, payload, timeout); err != nil {
			return err
		}
		if _, err := krakenCmd(t, 0x37, 0x36, 0x02); err != nil {
			return err
		}
	default:
		b := byte(st.next)
		if ok, err := krakenCmd(t, 0x37, 0x36, 0x01, b); err != nil || !ok {
			return orFail(err, "Kraken refused the frame")
		}
		if err := krakenBulk(t, 0x02, payload, timeout); err != nil {
			return err
		}
		if _, err := krakenCmd(t, 0x37, 0x36, 0x02, b); err != nil {
			return err
		}
		if ok, err := krakenCmd(t, 0x39, 0x38, 0x01, 0x04, b); err != nil || !ok {
			return orFail(err, "Kraken would not show the frame")
		}
		st.next = (st.next + 1) % krakenBuckets2
	}
	return nil
}

func orFail(err error, msg string) error {
	if err != nil {
		return err
	}
	return errors.New(msg)
}

// ---- Corsair iCUE LCD caps (Elite LCD, upgrade kit, iCUE LINK, XC7) ----
//
// JPEG over 1024-byte HID output reports with report id 0x02; settings via
// 32-byte feature reports with id 0x03. As documented by HydroScreen.

type corsairLCD struct{}

func (corsairLCD) Keepalive() time.Duration       { return 0 }
func (corsairLCD) Check(Transport, Profile) error { return nil }

func (corsairLCD) Handshake(t Transport, m *Model) (Profile, error) {
	if m == nil {
		return Profile{}, errors.New("unknown Corsair model")
	}
	if fs, ok := t.(FeatureSetter); ok {
		feat := func(b ...byte) {
			buf := make([]byte, 32)
			buf[0] = 0x03
			copy(buf[1:], b)
			_ = fs.SetFeature(buf)
		}
		feat(0x0B, 0x40) // full brightness; Phosphor dims in software
		feat(0x0C, 0x00) // no hardware rotation; Phosphor rotates
	}
	return Profile{Width: m.Width, Height: m.Height, Format: FormatJPEG, JPEG: true, Round: m.Round,
		Vendor: m.Vendor, Model: m.Name, Known: true}, nil
}

// corsairPackets splits a JPEG into 1024-byte reports.
func corsairPackets(jpeg []byte) [][]byte {
	const max, hdr = 1024, 8
	var out [][]byte
	off := 0
	for part := 0; ; part++ {
		end := min(off+max-hdr, len(jpeg))
		pk := make([]byte, max)
		pk[0], pk[1], pk[2] = 0x02, 0x05, 0x40
		if end >= len(jpeg) {
			pk[3] = 1
		}
		binary.LittleEndian.PutUint16(pk[4:], uint16(part))
		binary.LittleEndian.PutUint16(pk[6:], uint16(end-off))
		copy(pk[hdr:], jpeg[off:end])
		out = append(out, pk)
		off = end
		if off >= len(jpeg) {
			return out
		}
	}
}

func (corsairLCD) WriteFrame(t Transport, p Profile, payload []byte, timeout time.Duration) error {
	for _, pk := range corsairPackets(payload) {
		if _, err := t.Write(0, pk, timeout); err != nil {
			return err
		}
	}
	return nil
}
