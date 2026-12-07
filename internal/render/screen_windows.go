//go:build windows

package render

import (
	"fmt"
	"image"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32                 = windows.NewLazySystemDLL("user32.dll")
	gdi32                  = windows.NewLazySystemDLL("gdi32.dll")
	procGetDC              = user32.NewProc("GetDC")
	procReleaseDC          = user32.NewProc("ReleaseDC")
	procGetSystemMetrics   = user32.NewProc("GetSystemMetrics")
	procCreateCompatibleDC = gdi32.NewProc("CreateCompatibleDC")
	procCreateCompatBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	procSelectObject       = gdi32.NewProc("SelectObject")
	procBitBlt             = gdi32.NewProc("BitBlt")
	procGetDIBits          = gdi32.NewProc("GetDIBits")
	procDeleteObject       = gdi32.NewProc("DeleteObject")
	procDeleteDC           = gdi32.NewProc("DeleteDC")
)

type bitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

func init() { ScreenCapture = captureScreen }

// captureScreen copies a region of the virtual desktop into dst (reused if
// the size matches). W/H of 0 means the whole primary screen. Every GDI
// object is released before returning.
func captureScreen(r Rect, dst *image.RGBA) (*image.RGBA, error) {
	if r.W <= 0 || r.H <= 0 {
		w, _, _ := procGetSystemMetrics.Call(0) // SM_CXSCREEN
		h, _, _ := procGetSystemMetrics.Call(1) // SM_CYSCREEN
		r = Rect{0, 0, int(w), int(h)}
	}
	if r.W > maxImageSide || r.H > maxImageSide || r.W <= 0 || r.H <= 0 || r.W*r.H > maxImagePixels {
		return nil, fmt.Errorf("capture area %dx%d is out of range", r.W, r.H)
	}
	screen, _, _ := procGetDC.Call(0)
	if screen == 0 {
		return nil, fmt.Errorf("GetDC failed")
	}
	defer procReleaseDC.Call(0, screen)
	mem, _, _ := procCreateCompatibleDC.Call(screen)
	defer procDeleteDC.Call(mem)
	bmp, _, _ := procCreateCompatBitmap.Call(screen, uintptr(r.W), uintptr(r.H))
	if bmp == 0 {
		return nil, fmt.Errorf("CreateCompatibleBitmap failed")
	}
	defer procDeleteObject.Call(bmp)
	old, _, _ := procSelectObject.Call(mem, bmp)
	const srccopy, captureblt = 0x00CC0020, 0x40000000
	ok, _, _ := procBitBlt.Call(mem, 0, 0, uintptr(r.W), uintptr(r.H), screen, uintptr(r.X), uintptr(r.Y), srccopy|captureblt)
	procSelectObject.Call(mem, old)
	if ok == 0 {
		return nil, fmt.Errorf("BitBlt failed")
	}
	hdr := bitmapInfoHeader{Width: int32(r.W), Height: -int32(r.H), Planes: 1, BitCount: 32}
	hdr.Size = uint32(unsafe.Sizeof(hdr))
	img := dst
	if img == nil || img.Rect.Dx() != r.W || img.Rect.Dy() != r.H {
		img = image.NewRGBA(image.Rect(0, 0, r.W, r.H))
	}
	lines, _, _ := procGetDIBits.Call(mem, bmp, 0, uintptr(r.H), uintptr(unsafe.Pointer(&img.Pix[0])), uintptr(unsafe.Pointer(&hdr)), 0)
	if lines == 0 {
		return nil, fmt.Errorf("GetDIBits failed")
	}
	for i := 0; i < len(img.Pix); i += 4 { // BGRA -> RGBA
		img.Pix[i], img.Pix[i+2] = img.Pix[i+2], img.Pix[i]
		img.Pix[i+3] = 255
	}
	return img, nil
}
