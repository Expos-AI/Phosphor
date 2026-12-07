package aura

import (
	"testing"
	"time"
)

type fakeDev struct {
	sent    [][]byte
	replies map[byte][]byte
	queue   [][]byte
}

func (f *fakeDev) Write(p []byte, _ time.Duration) error {
	f.sent = append(f.sent, append([]byte(nil), p...))
	if r, ok := f.replies[p[1]]; ok {
		f.queue = append(f.queue, make([]byte, 65), r) // a stray report first
	}
	return nil
}
func (f *fakeDev) Read(time.Duration) ([]byte, error) {
	r := f.queue[0]
	f.queue = f.queue[1:]
	return r, nil
}
func (f *fakeDev) Flush()       { f.queue = nil }
func (f *fakeDev) Close() error { return nil }

func TestOpenReadsFirmwareAndConfig(t *testing.T) {
	fw := make([]byte, 65)
	fw[0], fw[1] = 0xEC, 0x02
	copy(fw[2:], "AULA3-AR32-0207")
	cfg := make([]byte, 65)
	cfg[0], cfg[1] = 0xEC, 0x30
	cfg[4+0x02], cfg[4+0x1B], cfg[4+0x1D] = 3, 5, 2
	f := &fakeDev{replies: map[byte][]byte{0x82: fw, 0xB0: cfg}}
	c, err := Open(f)
	if err != nil {
		t.Fatal(err)
	}
	if c.Info.Firmware != "AULA3-AR32-0207" || c.Info.ARGBHeaders != 3 || c.Info.MainboardLEDs != 5 || c.Info.RGBHeaders != 2 {
		t.Errorf("got %+v", c.Info)
	}
	for _, p := range f.sent {
		if len(p) != 65 || p[0] != 0xEC || (p[1] != 0x82 && p[1] != 0xB0) {
			t.Errorf("unexpected packet % x", p[:6])
		}
	}
}
