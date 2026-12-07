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

func TestDirectAndFillPackets(t *testing.T) {
	c := &Controller{dev: &fakeDev{}, Info: Info{Firmware: "AULA3-AR32-0309", MainboardLEDs: 3, RGBHeaders: 2, ARGBHeaders: 3}}
	f := c.dev.(*fakeDev)
	if err := c.Direct(); err != nil {
		t.Fatal(err)
	}
	// This firmware: headers are effect channels 0..2, the board is 3.
	want := [][]byte{{0xEC, 0x52, 0x53, 0x00, 0x01}, {0xEC, 0x35, 3, 0, 0, 0xFF}, {0xEC, 0x35, 0, 0, 0, 0xFF}, {0xEC, 0x35, 1, 0, 0, 0xFF}, {0xEC, 0x35, 2, 0, 0, 0xFF}}
	for i, w := range want {
		if string(f.sent[i][:len(w)]) != string(w) {
			t.Errorf("packet %d: % x, want % x", i, f.sent[i][:8], w)
		}
	}
	f.sent = nil
	if err := c.Fill(RGB{1, 2, 3}, 45); err != nil {
		t.Fatal(err)
	}
	// Board: one packet, channel 4 with the apply flag, 3 LEDs.
	if p := f.sent[0]; string(p[:8]) != string([]byte{0xEC, 0x40, 0x84, 0, 3, 1, 2, 3}) {
		t.Errorf("board packet % x", p[:8])
	}
	// Header 0: 45 LEDs = 20 + 20 + 5, the last one applies.
	for i, w := range [][]byte{{0xEC, 0x40, 0x00, 0, 20}, {0xEC, 0x40, 0x00, 20, 20}, {0xEC, 0x40, 0x80, 40, 5}} {
		if string(f.sent[1+i][:5]) != string(w) {
			t.Errorf("header packet %d: % x, want % x", i, f.sent[1+i][:5], w)
		}
	}
	if len(f.sent) != 1+3*3 {
		t.Errorf("%d packets, want 10", len(f.sent))
	}
	for _, p := range f.sent {
		if len(p) != 65 || p[1] == 0x3F {
			t.Errorf("bad packet % x", p[:4])
		}
	}
}
