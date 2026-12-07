//go:build windows

package panel

import "testing"

func TestWinUSBPipeRemap(t *testing.T) {
	tr := &winusbTransport{outs: []byte{0x09}, ins: []byte{0x81}}
	cases := []struct{ ask, want byte }{
		{0x01, 0x09}, // Trofeo Vision 9.16: the documented OUT pipe is missing
		{0x09, 0x09},
		{0x81, 0x81},
		{0x82, 0x81},
	}
	for _, c := range cases {
		if got := tr.pipe(c.ask); got != c.want {
			t.Errorf("pipe(0x%02x) = 0x%02x, want 0x%02x", c.ask, got, c.want)
		}
	}
	unknown := &winusbTransport{}
	if got := unknown.pipe(0x01); got != 0x01 {
		t.Errorf("without pipe info, pipe(0x01) = 0x%02x, want it unchanged", got)
	}
}
