// Package panel talks to Thermalright "USBLCDNew" bulk-USB LCD panels
// (USB 87AD:70DB: Frozen Warframe Ultra, GrandVision, Mjolnir Vision, ...).
//
// Wire protocol (as documented by the open-source thermalright-trcc-linux
// project from TRCC's USBLCDNEW component):
//
//	handshake: write 64 bytes (12 34 56 78 ... byte[56]=1) to EP 0x01,
//	           read 1024 bytes from EP 0x81. PM = resp[24], SUB = resp[36].
//	frame:     64-byte header + payload (JPEG, or raw RGB565 for a few PMs),
//	           written in 16 KiB chunks, plus a zero-length packet when the
//	           total length is a multiple of 512.
//
// The panel falls back to its THERMALRIGHT logo ~2-3 s after the last
// frame, so the host must keep sending (TRCC resends every ~150 ms).
package panel

import (
	"encoding/binary"
	"fmt"
)

const (
	VendorID  = 0x87AD
	ProductID = 0x70DB

	EPOut = 0x01
	EPIn  = 0x81

	HandshakeReadSize = 1024
	WriteChunkSize    = 16 * 1024
	MaxFrameBytes     = 450_000
)

// HandshakeRequest is the 64-byte hello packet.
func HandshakeRequest() []byte {
	b := make([]byte, 64)
	b[0], b[1], b[2], b[3] = 0x12, 0x34, 0x56, 0x78
	b[56] = 1
	return b
}

// Profile is everything the host needs to know to draw for a panel.
type Profile struct {
	PM, SUB      byte
	Width        int  // wire width declared in the frame header
	Height       int  // wire height
	JPEG         bool // false = raw RGB565
	BigEndian    bool // RGB565 byte order
	EncodeBase   int  // degrees the frame is turned on the wire at orientation 0
	EncodeInvert bool // whether the user orientation counts down (true) or up
	MountBase    int  // fixed physical-mount correction (FW360 Ultra: 180)
	Known        bool // PM was found in the catalog
	Model        string
	Format       Format // pixel encoding for frames
	Round        bool   // circular screen
	Vendor       string
}

func (p Profile) String() string {
	enc := p.Format.String()
	if p.Format == FormatRGB565 && p.BigEndian {
		enc += "BE"
	}
	if p.Vendor != "" && p.Vendor != "Thermalright" {
		return fmt.Sprintf("%s %s %dx%d %s", p.Vendor, p.Model, p.Width, p.Height, enc)
	}
	return fmt.Sprintf("PM=%d SUB=%d %dx%d %s mount=%d° (%s)", p.PM, p.SUB, p.Width, p.Height, enc, p.MountBase, p.Model)
}

// Same reports whether two handshakes identified the same panel.
func (p Profile) Same(q Profile) bool {
	return p.PM == q.PM && p.SUB == q.SUB && p.Width == q.Width && p.Height == q.Height && p.Format == q.Format
}

// WireAngle is the clockwise rotation applied to a canvas drawn at the user's
// orientation before it is encoded for the wire.
func (p Profile) WireAngle(orientation int) int {
	o := orientation
	if p.EncodeInvert {
		o = -o
	}
	return ((p.EncodeBase+o+p.MountBase)%360 + 360) % 360
}

// CanvasSize is the size the user content is drawn at for an orientation.
// Non-square panels turned 90/270 are drawn portrait.
func (p Profile) CanvasSize(orientation int) (int, int) {
	if p.Width != p.Height && (orientation == 90 || orientation == 270) {
		return p.Height, p.Width
	}
	return p.Width, p.Height
}

type res struct{ w, h int }

// pmResolution: the mode-2 PM ladder from TRCC's FormCZTVInit. Any PM not
// listed stays on the 480x480 base, which is what the FW360 Ultra (PM 6) uses.
var pmResolution = map[byte]res{
	5: {320, 240}, 7: {640, 480}, 14: {640, 480},
	9: {854, 480}, 11: {854, 480}, 20: {854, 480},
	10: {960, 540}, 16: {960, 540}, 12: {800, 480},
	13: {960, 320}, 17: {960, 320}, 18: {960, 320},
	15: {640, 172}, 32: {320, 320}, 50: {320, 240},
	63: {1600, 720}, 64: {1600, 720},
	65: {1920, 462}, 66: {1920, 462}, 68: {1280, 480}, 69: {1920, 440},
}

var pmNames = map[byte]string{
	6: "Frozen Warframe Ultra / FW360 Ultra",
}

type encRot struct {
	base, alt int
	altSubs   []byte
	noInvert  bool
}

// JPEG encode rotations from TRCC's ImageToJpg switch, keyed on resolution.
var jpegRotations = map[res]encRot{
	{320, 320}: {}, {480, 480}: {}, {320, 240}: {}, {640, 480}: {}, {360, 360}: {}, {640, 172}: {},
	{1600, 720}: {base: 180, alt: 0, altSubs: []byte{3}},
	{854, 480}:  {noInvert: true},
	{800, 480}:  {noInvert: true},
	{1280, 480}: {base: 0, alt: 90, altSubs: []byte{2}},
	{960, 320}:  {base: 180, alt: 0, altSubs: []byte{0, 1, 2, 3, 4}},
	{960, 540}:  {base: 0, alt: 180, altSubs: []byte{5, 7}},
	{1920, 462}: {base: 180, alt: 0, altSubs: []byte{2, 3, 4}},
	{1920, 440}: {base: 180, alt: 0, altSubs: []byte{2, 3, 4}},
}

// ParseHandshake validates the panel's reply and resolves its profile.
func ParseHandshake(resp []byte) (Profile, error) {
	if len(resp) < 41 {
		return Profile{}, fmt.Errorf("handshake reply too short (%d bytes)", len(resp))
	}
	if resp[24] == 0 {
		return Profile{}, fmt.Errorf("handshake reply has no model byte (resp[24]=0)")
	}
	return ProfileFor(resp[24], resp[36]), nil
}

// ProfileFor resolves the drawing profile for a PM/SUB pair.
func ProfileFor(pm, sub byte) Profile {
	p := Profile{PM: pm, SUB: sub, JPEG: true, EncodeInvert: true, Vendor: "Thermalright"}
	r, known := pmResolution[pm]
	if pm == 1 && sub == 48 {
		r, known = res{1600, 720}, true
	} else if pm == 1 && sub == 49 {
		r, known = res{1920, 462}, true
	}
	if !known {
		r = res{480, 480}
	}
	p.Width, p.Height = r.w, r.h
	p.Known = known || pm == 6
	switch pm {
	case 32:
		p.JPEG, p.BigEndian = false, true // 320x320 RGB565 big-endian
	case 50:
		p.JPEG, p.BigEndian = false, true // SPI mode 2
	case 6:
		p.MountBase = 180 // FW360 Ultra is mounted upside down
	}
	if p.JPEG {
		if rot, ok := jpegRotations[r]; ok {
			p.EncodeBase = rot.base
			for _, s := range rot.altSubs {
				if s == sub {
					p.EncodeBase = rot.alt
				}
			}
			p.EncodeInvert = !rot.noInvert
		} else {
			p.EncodeBase = 90
		}
	}
	if p.JPEG {
		p.Format = FormatJPEG
	} else {
		p.Format = FormatRGB565
	}
	if n, ok := pmNames[pm]; ok {
		p.Model = n
	} else if p.Known {
		p.Model = fmt.Sprintf("%dx%d panel", r.w, r.h)
	} else {
		p.Model = "unknown model (using 480x480)"
	}
	return p
}

// FrameHeader builds the 64-byte header that precedes every payload.
func FrameHeader(p Profile, payloadLen int) []byte {
	h := make([]byte, 64)
	h[0], h[1], h[2], h[3] = 0x12, 0x34, 0x56, 0x78
	cmd := uint32(2)
	if !p.JPEG {
		cmd = 3
	}
	binary.LittleEndian.PutUint32(h[4:], cmd)
	binary.LittleEndian.PutUint32(h[8:], uint32(p.Width))
	binary.LittleEndian.PutUint32(h[12:], uint32(p.Height))
	binary.LittleEndian.PutUint32(h[56:], 2)
	binary.LittleEndian.PutUint32(h[60:], uint32(payloadLen))
	return h
}
