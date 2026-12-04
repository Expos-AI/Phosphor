package render

import (
	"errors"
	"image"
	"math/rand"
	"testing"
)

// q565Decode is a reference decoder written from the format spec, used to
// check the encoder round-trips exactly (in RGB565 space).
func q565Decode(b []byte) (w, h int, px []uint16, err error) {
	if len(b) < 9 || string(b[:4]) != "q565" {
		return 0, 0, nil, errors.New("bad header")
	}
	w, h = int(b[4])|int(b[5])<<8, int(b[6])|int(b[7])<<8
	var arr [64]uint16
	var prev uint16
	i := 8
	split := func(p uint16) (uint8, uint8, uint8) { return uint8(p >> 11), uint8(p>>5) & 63, uint8(p) & 31 }
	join := func(r, g, b int) uint16 {
		return uint16(r&31)<<11 | uint16(g&63)<<5 | uint16(b&31)
	}
	for i < len(b) {
		op := b[i]
		i++
		switch {
		case op == q565End:
			return w, h, px, nil
		case op == q565RGB565:
			prev = uint16(b[i]) | uint16(b[i+1])<<8
			i += 2
			arr[q565Hash(prev)] = prev
			px = append(px, prev)
		case op&0xC0 == q565Run:
			for n := int(op&63) + 1; n > 0; n-- {
				px = append(px, prev)
			}
		case op&0xC0 == q565Index:
			prev = arr[op&63]
			px = append(px, prev)
		case op&0xC0 == q565Diff:
			r, g, bl := split(prev)
			prev = join(int(r)+int(op>>4&3)-2, int(g)+int(op>>2&3)-2, int(bl)+int(op&3)-2)
			px = append(px, prev)
		case op&0xE0 == q565Luma:
			dg := int(op&31) - 16
			b2 := b[i]
			i++
			r, g, bl := split(prev)
			prev = join(int(r)+dg+int(b2>>4)-8, int(g)+dg, int(bl)+dg+int(b2&15)-8)
			arr[q565Hash(prev)] = prev
			px = append(px, prev)
		default:
			return 0, 0, nil, errors.New("unexpected op")
		}
	}
	return 0, 0, nil, errors.New("no end marker")
}

func TestQ565RoundTrip(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	img := image.NewRGBA(image.Rect(0, 0, 97, 61))
	for i := 0; i < len(img.Pix); i += 4 {
		switch {
		case i < len(img.Pix)/4: // flat area -> runs
			img.Pix[i], img.Pix[i+1], img.Pix[i+2] = 10, 20, 30
		case i < len(img.Pix)/2: // gentle gradient -> diff/luma
			v := byte(i / 64)
			img.Pix[i], img.Pix[i+1], img.Pix[i+2] = v, v+3, v+7
		default: // noise -> raw/index
			img.Pix[i], img.Pix[i+1], img.Pix[i+2] = byte(rng.Intn(256)), byte(rng.Intn(256)), byte(rng.Intn(256))
		}
		img.Pix[i+3] = 255
	}
	enc := EncodeQ565(img)
	w, h, px, err := q565Decode(enc)
	if err != nil {
		t.Fatal(err)
	}
	if w != 97 || h != 61 || len(px) != w*h {
		t.Fatalf("decoded %dx%d with %d pixels", w, h, len(px))
	}
	for i := range px {
		r8, g8, b8 := uint32(img.Pix[i*4]), uint32(img.Pix[i*4+1]), uint32(img.Pix[i*4+2])
		want := uint16((r8*249+1014)>>11)<<11 | uint16((g8*253+505)>>10)<<5 | uint16((b8*249+1014)>>11)
		if px[i] != want {
			t.Fatalf("pixel %d = %04x, want %04x", i, px[i], want)
		}
	}
	if raw := w * h * 2; len(enc) >= raw {
		t.Logf("note: %d bytes vs %d raw", len(enc), raw)
	}
}

func TestClockPattern(t *testing.T) {
	cases := map[[2]string]string{
		{"HH:mm", "24h"}:            "HH:mm",
		{"HH:mm", "12h"}:            "h:mm",
		{"HH:mm:ss", "12h-ampm"}:    "h:mm:ss tt",
		{"dddd d MMMM", "12h-ampm"}: "dddd d MMMM",
		{"'Hi' HH:mm", "12h"}:       "'Hi' h:mm",
		{"hh:mm tt", "12h-ampm"}:    "h:mm tt",
	}
	for in, want := range cases {
		if got := ClockPattern(in[0], in[1]); got != want {
			t.Errorf("%q/%s = %q, want %q", in[0], in[1], got, want)
		}
	}
}
