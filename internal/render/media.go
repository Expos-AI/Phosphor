package render

import (
	"context"
	"fmt"
	"image"
	"image/color"
	stddraw "image/draw"
	"image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/Expos-AI/phosphor/internal/logx"
)

// Media limits. A crafted image can declare huge dimensions in a few bytes
// and make the decoder allocate gigabytes; themes are shareable, so every
// image is checked before decoding.
const (
	maxImageSide   = 8192
	maxImagePixels = 40 << 20  // 40 megapixels
	maxGIFFile     = 64 << 20  // bytes
	gifBudget      = 192 << 20 // decoded frames kept in memory
)

// checkImageSize reads only the header and rewinds f.
func checkImageSize(f *os.File) error {
	cfg, _, err := image.DecodeConfig(f)
	if _, serr := f.Seek(0, io.SeekStart); serr != nil {
		return serr
	}
	if err != nil {
		return err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxImageSide || cfg.Height > maxImageSide || cfg.Width*cfg.Height > maxImagePixels {
		return fmt.Errorf("image is %dx%d; the limit is %dx%d", cfg.Width, cfg.Height, maxImageSide, maxImageSide)
	}
	return nil
}

// fitInto scales src into a w x h canvas using cover / contain / stretch.
func fitInto(src image.Image, w, h int, fit string) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	fitOnto(dst, src, fit, draw.CatmullRom)
	return dst
}

// fitOnto scales src onto all of dst.
func fitOnto(dst *image.RGBA, src image.Image, fit string, scaler draw.Scaler) {
	w, h := dst.Rect.Dx(), dst.Rect.Dy()
	sb := src.Bounds()
	sw, sh := float64(sb.Dx()), float64(sb.Dy())
	if sw == 0 || sh == 0 {
		return
	}
	var r image.Rectangle
	switch fit {
	case "stretch":
		r = dst.Bounds()
	case "contain":
		k := min(float64(w)/sw, float64(h)/sh)
		dw, dh := int(sw*k+0.5), int(sh*k+0.5)
		r = image.Rect((w-dw)/2, (h-dh)/2, (w-dw)/2+dw, (h-dh)/2+dh)
	default: // cover
		k := max(float64(w)/sw, float64(h)/sh)
		dw, dh := int(sw*k+0.5), int(sh*k+0.5)
		r = image.Rect((w-dw)/2, (h-dh)/2, (w-dw)/2+dw, (h-dh)/2+dh)
	}
	scaler.Scale(dst, r, src, sb, draw.Src, nil)
}

// imageCache holds decoded + scaled stills.
type imageCache struct {
	mu sync.Mutex
	m  map[string]*image.RGBA
}

func (c *imageCache) get(path string, w, h int, fit string) (*image.RGBA, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	key := fmt.Sprintf("%s|%d|%d|%d|%s", path, st.ModTime().UnixNano(), w, h, fit)
	c.mu.Lock()
	if img, ok := c.m[key]; ok {
		c.mu.Unlock()
		return img, nil
	}
	c.mu.Unlock()
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if err := checkImageSize(f); err != nil {
		return nil, err
	}
	src, _, err := image.Decode(f)
	if err != nil {
		return nil, err
	}
	img := fitInto(src, w, h, fit)
	c.mu.Lock()
	if c.m == nil || len(c.m) > 32 {
		c.m = map[string]*image.RGBA{}
	}
	c.m[key] = img
	c.mu.Unlock()
	return img, nil
}

// gifAnim is a decoded, pre-scaled animated GIF.
type gifAnim struct {
	frames []*image.RGBA
	delays []time.Duration
	total  time.Duration
}

func loadGIF(path string, w, h int, fit string) (*gifAnim, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > maxGIFFile {
		return nil, fmt.Errorf("GIF is %d MB; the limit is %d MB", st.Size()>>20, maxGIFFile>>20)
	}
	if err := checkImageSize(f); err != nil {
		return nil, err
	}
	g, err := gif.DecodeAll(f)
	if err != nil {
		return nil, err
	}
	cw, ch := g.Config.Width, g.Config.Height
	if cw == 0 || ch == 0 {
		b := g.Image[0].Bounds()
		cw, ch = b.Dx(), b.Dy()
	}
	canvas := image.NewRGBA(image.Rect(0, 0, cw, ch))
	a := &gifAnim{}
	// Decoded frames are kept at screen size. Keep them within a memory
	// budget by keeping every step-th frame (the animation keeps its speed;
	// it just gets choppier) instead of cutting it short.
	step := 1
	if per := w * h * 4; per > 0 && len(g.Image)*per > gifBudget {
		step = (len(g.Image)*per + gifBudget - 1) / gifBudget
	}
	var pending time.Duration
	for i, fr := range g.Image {
		var prev *image.RGBA
		disposal := byte(0)
		if i < len(g.Disposal) {
			disposal = g.Disposal[i]
		}
		if disposal == gif.DisposalPrevious {
			prev = image.NewRGBA(canvas.Bounds())
			copy(prev.Pix, canvas.Pix)
		}
		stddraw.Draw(canvas, fr.Bounds(), fr, fr.Bounds().Min, stddraw.Over)
		d := 100 * time.Millisecond
		if i < len(g.Delay) && g.Delay[i] > 1 {
			d = time.Duration(g.Delay[i]) * 10 * time.Millisecond
		}
		pending += d
		if i%step == 0 {
			a.frames = append(a.frames, fitInto(canvas, w, h, fit))
			a.delays = append(a.delays, pending)
			a.total += pending
			pending = 0
		} else if len(a.delays) > 0 {
			// fold the skipped frame's time into the frame being shown
			a.delays[len(a.delays)-1] += pending
			a.total += pending
			pending = 0
		}
		switch disposal {
		case gif.DisposalBackground:
			stddraw.Draw(canvas, fr.Bounds(), image.Transparent, image.Point{}, stddraw.Src)
		case gif.DisposalPrevious:
			copy(canvas.Pix, prev.Pix)
		}
	}
	return a, nil
}

func (a *gifAnim) at(t time.Duration) *image.RGBA {
	if len(a.frames) == 0 {
		return nil
	}
	if a.total <= 0 {
		return a.frames[0]
	}
	t %= a.total
	for i, d := range a.delays {
		if t < d {
			return a.frames[i]
		}
		t -= d
	}
	return a.frames[len(a.frames)-1]
}

// FFmpegPath finds ffmpeg.exe (TRCC ships one, which we can reuse).
func FFmpegPath(hint string) string {
	cands := []string{hint}
	if p, err := exec.LookPath("ffmpeg"); err == nil {
		cands = append(cands, p)
	}
	if exe, err := os.Executable(); err == nil {
		cands = append(cands, filepath.Join(filepath.Dir(exe), "ffmpeg.exe"))
	}
	for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)"} {
		if v := os.Getenv(env); v != "" {
			cands = append(cands, filepath.Join(v, "TRCCCAP", "ffmpeg.exe"))
		}
	}
	for _, c := range cands {
		if c == "" {
			continue
		}
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

// videoStream decodes a looping video with ffmpeg into raw RGBA frames.
type videoStream struct {
	key    string
	cancel context.CancelFunc
	mu     sync.Mutex
	frame  *image.RGBA
	err    error
}

func startVideo(ffmpeg, path string, w, h int, fit string, fps int) *videoStream {
	ctx, cancel := context.WithCancel(context.Background())
	v := &videoStream{cancel: cancel}
	go v.loop(ctx, ffmpeg, path, w, h, fit, fps)
	return v
}

func (v *videoStream) loop(ctx context.Context, ffmpeg, path string, w, h int, fit string, fps int) {
	var vf string
	switch fit {
	case "stretch":
		vf = fmt.Sprintf("scale=%d:%d", w, h)
	case "contain":
		vf = fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2", w, h, w, h)
	default:
		vf = fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=increase,crop=%d:%d", w, h, w, h)
	}
	vf += fmt.Sprintf(",fps=%d", fps)
	for ctx.Err() == nil {
		cmd := exec.CommandContext(ctx, ffmpeg, "-hide_banner", "-loglevel", "error", "-re", "-stream_loop", "-1",
			"-i", path, "-an", "-vf", vf, "-f", "rawvideo", "-pix_fmt", "rgba", "-")
		hideWindow(cmd)
		out, err := cmd.StdoutPipe()
		if err != nil {
			v.setErr(err)
			return
		}
		var stderr strings.Builder
		cmd.Stderr = &stderr
		if err := cmd.Start(); err != nil {
			v.setErr(fmt.Errorf("ffmpeg: %w", err))
			return
		}
		// Two buffers: ffmpeg fills back, then it is swapped with the
		// published frame. latestInto copies under the lock, so neither
		// buffer is ever read while being written, and nothing is
		// allocated per frame.
		back := image.NewRGBA(image.Rect(0, 0, w, h))
		for {
			if _, err := io.ReadFull(out, back.Pix); err != nil {
				break
			}
			v.mu.Lock()
			if v.frame == nil {
				v.frame = image.NewRGBA(back.Rect)
			}
			v.frame, back = back, v.frame
			v.err = nil
			v.mu.Unlock()
		}
		_ = cmd.Wait()
		if ctx.Err() != nil {
			return
		}
		logx.Warn("video: ffmpeg exited (%s), restarting", strings.TrimSpace(stderr.String()))
		v.setErr(fmt.Errorf("ffmpeg: %s", strings.TrimSpace(stderr.String())))
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

func (v *videoStream) setErr(err error) { v.mu.Lock(); v.err = err; v.mu.Unlock() }

// latestInto copies the newest decoded frame into dst (reallocated if the
// size differs) and returns it, or nil if no frame has arrived yet.
func (v *videoStream) latestInto(dst *image.RGBA) (*image.RGBA, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.frame == nil {
		return nil, v.err
	}
	if dst == nil || dst.Rect != v.frame.Rect {
		dst = image.NewRGBA(v.frame.Rect)
	}
	copy(dst.Pix, v.frame.Pix)
	return dst, v.err
}

func (v *videoStream) stop() { v.cancel() }

// ScreenCapture grabs a desktop region into dst (reused when the size
// matches, so mirroring a 4K screen doesn't allocate 33 MB per frame); set
// by the Windows build.
var ScreenCapture func(r Rect, dst *image.RGBA) (*image.RGBA, error)

// placeholder draws a dark tile with a message (missing media etc.).
func placeholder(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	fillSolid(img, color.NRGBA{0x20, 0x10, 0x10, 255})
	return img
}
