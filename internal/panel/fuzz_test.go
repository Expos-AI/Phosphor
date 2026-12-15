package panel

import (
	"errors"
	"testing"
	"time"
)

// fuzzT is a device that answers every read with the next piece of the
// fuzzer's bytes. It has every optional interface a driver may look for
// (HID reports, feature reports, SCSI), so each family's parser sees them.
type fuzzT struct {
	data   []byte
	hid    bool
	writes int
}

var errFuzzDone = errors.New("no more data")

// next takes the next reply: a length byte, then that many bytes (capped
// at what is left). The lengths let the fuzzer make short and long replies.
func (f *fuzzT) next(max int) ([]byte, error) {
	if len(f.data) == 0 {
		return nil, errFuzzDone
	}
	n := int(f.data[0]) * 8
	f.data = f.data[1:]
	if n > len(f.data) {
		n = len(f.data)
	}
	if max > 0 && n > max {
		n = max
	}
	r := append([]byte(nil), f.data[:n]...)
	f.data = f.data[n:]
	return r, nil
}

func (f *fuzzT) Write(_ byte, data []byte, _ time.Duration) (int, error) {
	f.writes++
	if f.writes > 10000 {
		return 0, errFuzzDone
	}
	return len(data), nil
}
func (f *fuzzT) Read(_ byte, n int, _ time.Duration) ([]byte, error) { return f.next(0) }
func (f *fuzzT) ResetPipes() error                                   { return nil }
func (f *fuzzT) Close() error                                        { return nil }
func (f *fuzzT) Flush()                                              {}
func (f *fuzzT) SetFeature([]byte) error                             { return nil }
func (f *fuzzT) GetFeature(id byte) ([]byte, error) {
	b, err := f.next(0)
	if err == nil && len(b) > 0 {
		b[0] = id
	}
	return b, err
}
func (f *fuzzT) SendCDB(_, _ []byte, _ time.Duration) error { return nil }
func (f *fuzzT) ReadCDB(_ []byte, n int, _ time.Duration) ([]byte, error) {
	return f.next(0)
}

type fuzzHID struct{ fuzzT }

func (h *fuzzHID) ReportLen() int { return 64 }
func (h *fuzzHID) WriteReports(_ byte, data []byte, timeout time.Duration) error {
	_, err := h.Write(0, data, timeout)
	return err
}

// FuzzHandshake feeds every driver in the catalog made-up device replies:
// whatever a device (broken, counterfeit or hostile) answers, the handshake
// must return a profile or an error, never panic, and never ask the
// renderer for an absurd frame size.
func FuzzHandshake(f *testing.F) {
	f.Add([]byte{})
	f.Add(append([]byte{128}, make([]byte, 1024)...))
	ok := make([]byte, 1025)
	ok[0] = 128
	ok[1+24], ok[1+36] = 0x32, 0x01
	f.Add(ok)
	f.Add([]byte{1, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 2, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16})
	sleep = func(time.Duration) {}
	defer func() { sleep = time.Sleep }()
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1<<16 {
			return
		}
		for _, m := range Catalog {
			for _, hid := range []bool{false, true} {
				var tr Transport
				if hid {
					tr = &fuzzHID{fuzzT{data: data, hid: true}}
				} else {
					tr = &fuzzT{data: data}
				}
				p, err := handshakeQuick(m, tr)
				if err != nil {
					continue
				}
				if p.Width < 0 || p.Height < 0 || p.Width > 8192 || p.Height > 8192 {
					t.Fatalf("%s: handshake reported a %dx%d screen", m, p.Width, p.Height)
				}
			}
		}
	})
}

// handshakeQuick runs a driver's handshake with its waits shortened.
func handshakeQuick(m *Model, tr Transport) (p Profile, err error) {
	return m.Driver.Handshake(tr, m)
}
