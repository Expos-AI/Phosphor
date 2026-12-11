package aura

import (
	"image"
	"image/color"
	"image/draw"
	"testing"
)

func TestDominant(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 480, 120))
	if c := Dominant(img); c != (RGB{}) {
		t.Errorf("black frame: %v", c)
	}
	// Dark background, a cyan ring, a bigger white clock: cyan wins.
	draw.Draw(img, image.Rect(0, 0, 480, 120), &image.Uniform{color.RGBA{5, 9, 15, 255}}, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(40, 20, 120, 100), &image.Uniform{color.RGBA{34, 211, 238, 255}}, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(200, 20, 440, 100), &image.Uniform{color.RGBA{240, 240, 240, 255}}, image.Point{}, draw.Src)
	c := Dominant(img)
	if !(c.B > 200 && c.G > 150 && c.R < 60) {
		t.Errorf("cyan theme gave %v", c)
	}
	// Mostly red.
	draw.Draw(img, image.Rect(0, 0, 480, 120), &image.Uniform{color.RGBA{200, 20, 30, 255}}, image.Point{}, draw.Src)
	if c := Dominant(img); !(c.R == 255 && c.G < 40 && c.B < 50) {
		t.Errorf("red frame gave %v", c)
	}
	// No colour: grey, not black.
	draw.Draw(img, image.Rect(0, 0, 480, 120), &image.Uniform{color.RGBA{128, 128, 128, 255}}, image.Point{}, draw.Src)
	if c := Dominant(img); c.R != c.G || c.G != c.B || c.R < 100 {
		t.Errorf("grey frame gave %v", c)
	}
}
