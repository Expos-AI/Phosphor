package panel

import (
	"fmt"
	"strings"
	"time"
)

// Format is the pixel encoding a panel expects for its frames.
type Format int

const (
	FormatJPEG   Format = iota // baseline JPEG
	FormatRGB565               // raw 16-bit, byte order per Profile.BigEndian
	FormatRGBX                 // raw R,G,B,0 per pixel (NZXT Kraken buckets)
	FormatQ565                 // Q565 compressed RGB565 (NZXT Kraken Elite)
)

func (f Format) String() string {
	switch f {
	case FormatRGB565:
		return "RGB565"
	case FormatRGBX:
		return "RGBX"
	case FormatQ565:
		return "Q565"
	}
	return "JPEG"
}

// Driver speaks one panel family's wire protocol over a Transport.
type Driver interface {
	// Handshake identifies the panel and gets it ready to take frames.
	Handshake(t Transport, m *Model) (Profile, error)
	// WriteFrame sends one encoded frame.
	WriteFrame(t Transport, p Profile, payload []byte, timeout time.Duration) error
	// Check is the periodic health check. Return nil if the family has none.
	Check(t Transport, p Profile) error
	// Keepalive is how often the last frame is re-sent; 0 uses the default.
	Keepalive() time.Duration
}

// sessionEnder is implemented by drivers that keep per-connection state.
type sessionEnder interface{ End(t Transport) }

// Bus says how Windows exposes a panel.
type Bus int

const (
	BusWinUSB      Bus = iota // vendor-class interface on WinUSB
	BusHID                    // HID class (hid.dll)
	BusHIDOrWinUSB            // HID normally, WinUSB if the user rebound it (Zadig)
	BusSCSI                   // USB mass storage, driven with SCSI pass-through
	BusHIDBulk                // HID for control plus a WinUSB bulk interface (NZXT)
	BusMSDisplay              // HID for control plus a libusb0 bulk interface (MacroSilicon)
)

// Model is one supported USB device.
type Model struct {
	VID, PID uint16
	Vendor   string
	Name     string
	Bus      Bus
	Driver   Driver
	// Width/Height/Round describe screens the protocol can't report.
	Width, Height int
	Round         bool
	// Conflicts are the vendor's own programs that hold the device.
	Conflicts []string
	// OptIn models are only driven by an instance started for them
	// (-device VID:PID): the same chip also ships in plain USB-to-HDMI
	// adapters, so Phosphor must never grab one on its own.
	OptIn bool
}

func (m *Model) String() string { return m.Vendor + " " + m.Name }

// HardwareID is the "VID_xxxx&PID_xxxx" part of a USB instance id.
func (m *Model) HardwareID() string { return fmt.Sprintf("VID_%04X&PID_%04X", m.VID, m.PID) }

var (
	trConflicts      = []string{"trcc.exe", "usblcdnew.exe", "usblcd.exe"}
	nzxtConflicts    = []string{"nzxt cam.exe"}
	corsairConflicts = []string{"icue.exe"}
	msdConflicts     = []string{"mythcool.exe", "mythcoollauncher.exe"}
)

// Catalog lists every panel Phosphor knows how to drive.
var Catalog = []*Model{
	// Thermalright, bulk USB (USBLCDNEW)
	{VID: 0x87AD, PID: 0x70DB, Vendor: "Thermalright", Name: "LCD (bulk USB)", Bus: BusWinUSB, Driver: trBulk{}, Conflicts: trConflicts},
	// Thermalright, HID "type 2"
	{VID: 0x0416, PID: 0x5302, Vendor: "Thermalright", Name: "LCD (HID)", Bus: BusHIDOrWinUSB, Driver: trHID2{}, Conflicts: trConflicts},
	// Thermalright, F5 protocol ("type 3" / ALi)
	{VID: 0x0418, PID: 0x5303, Vendor: "Thermalright", Name: "TARAN ARMS LCD", Bus: BusHIDOrWinUSB, Driver: trF5{}, Conflicts: trConflicts},
	{VID: 0x0418, PID: 0x5304, Vendor: "Thermalright", Name: "TARAN ARMS LCD", Bus: BusHIDOrWinUSB, Driver: trF5{}, Conflicts: trConflicts},
	{VID: 0x0416, PID: 0x5406, Vendor: "Thermalright", Name: "LCD (F5)", Bus: BusHIDOrWinUSB, Driver: trF5{}, Conflicts: trConflicts},
	// Thermalright, LY chunked bulk (Trofeo Vision 9.16)
	{VID: 0x0416, PID: 0x5408, Vendor: "Thermalright", Name: "Trofeo Vision 9.16 (LY)", Bus: BusWinUSB, Driver: trLY{v1: false}, Conflicts: trConflicts},
	{VID: 0x0416, PID: 0x5409, Vendor: "Thermalright", Name: "LCD (LY1)", Bus: BusWinUSB, Driver: trLY{v1: true}, Conflicts: trConflicts},
	// Thermalright, USB mass storage (SCSI)
	{VID: 0x87CD, PID: 0x70DB, Vendor: "Thermalright", Name: "LCD (SCSI)", Bus: BusSCSI, Driver: trSCSI{}, Conflicts: trConflicts},
	{VID: 0x0402, PID: 0x3922, Vendor: "Thermalright", Name: "Frozen Warframe (SCSI)", Bus: BusSCSI, Driver: trSCSI{}, Conflicts: trConflicts},

	// NZXT Kraken
	{VID: 0x1E71, PID: 0x3008, Vendor: "NZXT", Name: "Kraken Z53/Z63/Z73", Bus: BusHIDBulk, Driver: kraken{mode: krakenBuckets}, Width: 320, Height: 320, Round: true, Conflicts: nzxtConflicts},
	{VID: 0x1E71, PID: 0x300C, Vendor: "NZXT", Name: "Kraken Elite (2023)", Bus: BusHIDBulk, Driver: kraken{mode: krakenQ565}, Width: 640, Height: 640, Round: true, Conflicts: nzxtConflicts},
	{VID: 0x1E71, PID: 0x300E, Vendor: "NZXT", Name: "Kraken (2023)", Bus: BusHIDBulk, Driver: kraken{mode: krakenAuto}, Width: 240, Height: 240, Round: true, Conflicts: nzxtConflicts},
	{VID: 0x1E71, PID: 0x3012, Vendor: "NZXT", Name: "Kraken Elite RGB (2024)", Bus: BusHIDBulk, Driver: kraken{mode: krakenQ565}, Width: 640, Height: 640, Round: true, Conflicts: nzxtConflicts},
	{VID: 0x1E71, PID: 0x3014, Vendor: "NZXT", Name: "Kraken Plus (2024)", Bus: BusHIDBulk, Driver: kraken{mode: krakenAuto}, Width: 240, Height: 240, Round: true, Conflicts: nzxtConflicts},

	// Corsair LCD caps
	{VID: 0x1B1C, PID: 0x0C39, Vendor: "Corsair", Name: "iCUE Elite LCD", Bus: BusHID, Driver: corsairLCD{}, Width: 480, Height: 480, Round: true, Conflicts: corsairConflicts},
	{VID: 0x1B1C, PID: 0x0C33, Vendor: "Corsair", Name: "Elite LCD Upgrade Kit", Bus: BusHID, Driver: corsairLCD{}, Width: 480, Height: 480, Round: true, Conflicts: corsairConflicts},
	{VID: 0x1B1C, PID: 0x0C4E, Vendor: "Corsair", Name: "iCUE LINK LCD", Bus: BusHID, Driver: corsairLCD{}, Width: 480, Height: 480, Round: true, Conflicts: corsairConflicts},
	{VID: 0x1B1C, PID: 0x0C42, Vendor: "Corsair", Name: "XC7 RGB Elite LCD", Bus: BusHID, Driver: corsairLCD{}, Width: 480, Height: 480, Round: true, Conflicts: corsairConflicts},

	// MacroSilicon MS9132 USB display chip (Valkyrie 320x240 and other
	// Myth.Cool screens). Width/Height are the fallback when the chip's
	// flash carries no panel timing.
	{VID: 0x345F, PID: 0x9132, Vendor: "MacroSilicon", Name: "USB display (MS9132)", Bus: BusMSDisplay, Driver: msDisplay{}, Width: 320, Height: 240, Conflicts: msdConflicts, OptIn: true},
}

// Lookup finds the catalog entry for a USB id.
func Lookup(vid, pid uint16) *Model {
	for _, m := range Catalog {
		if m.VID == vid && m.PID == pid {
			return m
		}
	}
	return nil
}

// ParseUSBID pulls VID/PID out of an instance id or device path
// ("USB\VID_87AD&PID_70DB\..." or "\\?\hid#vid_1e71&pid_3008#...").
func ParseUSBID(s string) (vid, pid uint16, ok bool) {
	u := strings.ToUpper(s)
	i := strings.Index(u, "VID_")
	j := strings.Index(u, "PID_")
	if i < 0 || j < 0 || len(u) < i+8 || len(u) < j+8 {
		return 0, 0, false
	}
	var v, p uint16
	if _, err := fmt.Sscanf(u[i+4:i+8], "%04X", &v); err != nil {
		return 0, 0, false
	}
	if _, err := fmt.Sscanf(u[j+4:j+8], "%04X", &p); err != nil {
		return 0, 0, false
	}
	return v, p, true
}

// Optional transport capabilities.

// ReportWriter is a HID transport: data goes out as output reports.
type ReportWriter interface {
	// WriteReports splits data into output reports, each starting with id.
	WriteReports(id byte, data []byte, timeout time.Duration) error
	// ReportLen is the output report size without the report id byte.
	ReportLen() int
}

// FeatureSetter sends HID feature reports (buf[0] is the report id).
type FeatureSetter interface {
	SetFeature(buf []byte) error
}

// FeatureGetter reads a HID feature report; the result starts with the
// report id byte.
type FeatureGetter interface {
	GetFeature(id byte) ([]byte, error)
}

// Flusher drops queued input reports.
type Flusher interface {
	Flush()
}

// CDBTransport is a SCSI pass-through transport.
type CDBTransport interface {
	SendCDB(cdb, data []byte, timeout time.Duration) error
	ReadCDB(cdb []byte, n int, timeout time.Duration) ([]byte, error)
}

// writeStream sends a byte stream to a bulk endpoint in chunks, or as
// report-id-0 output reports when the panel is on the HID driver.
func writeStream(t Transport, ep byte, data []byte, chunk int, timeout time.Duration) error {
	if rw, ok := t.(ReportWriter); ok {
		return rw.WriteReports(0, data, timeout)
	}
	for off := 0; off < len(data); off += chunk {
		end := min(off+chunk, len(data))
		n, err := t.Write(ep, data[off:end], timeout)
		if err != nil {
			return err
		}
		if n < end-off {
			return fmt.Errorf("short write at %d: %d of %d bytes", off, n, end-off)
		}
	}
	return nil
}

// readStream reads a reply. On HID it strips the report id byte from each
// report and keeps reading until n bytes arrived or the panel goes quiet.
func readStream(t Transport, ep byte, n int, timeout time.Duration) ([]byte, error) {
	if _, ok := t.(ReportWriter); !ok {
		return t.Read(ep, n, timeout)
	}
	var out []byte
	wait := timeout
	for len(out) < n {
		r, err := t.Read(ep, n, wait)
		if err != nil {
			if len(out) > 0 {
				return out, nil
			}
			return nil, err
		}
		if len(r) > 0 {
			r = r[1:]
		}
		out = append(out, r...)
		wait = 100 * time.Millisecond
	}
	return out, nil
}

// sleep is time.Sleep; tests replace it to run handshakes without the waits
// real panels need.
var sleep = time.Sleep
