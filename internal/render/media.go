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

// fitInto scales src into a w x h canvas using cover / contain / stretch.
func fitInto(src image.Image, w, h int, fit string) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	sb := src.Bounds()
	sw, sh := float64(sb.Dx()), float64(sb.Dy())
	if sw == 0 || sh == 0 {
		return dst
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
	draw.CatmullRom.Scale(dst, r, src, sb, draw.Src, nil)
	return dst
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
		a.frames = append(a.frames, fitInto(canvas, w, h, fit))
		d := 100 * time.Millisecond
		if i < len(g.Delay) && g.Delay[i] > 1 {
			d = time.Duration(g.Delay[i]) * 10 * time.Millisecond
		}
		a.delays = append(a.delays, d)
		a.total += d
		switch disposal {
		case gif.DisposalBackground:
			stddraw.Draw(canvas, fr.Bounds(), image.Transparent, image.Point{}, stddraw.Src)
		case gif.DisposalPrevious:
			copy(canvas.Pix, prev.Pix)
		}
		if len(a.frames) > 600 { // keep memory bounded for huge GIFs
			break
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
		size := w * h * 4
		for {
			img := image.NewRGBA(image.Rect(0, 0, w, h))
			if _, err := io.ReadFull(out, img.Pix[:size]); err != nil {
				break
			}
			v.mu.Lock()
			v.frame, v.err = img, nil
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

func (v *videoStream) latest() (*image.RGBA, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.frame, v.err
}

func (v *videoStream) stop() { v.cancel() }

// ScreenCapture grabs a desktop region; set by the Windows build.
var ScreenCapture func(r Rect) (image.Image, error)

// placeholder draws a dark tile with a message (missing media etc.).
func placeholder(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	fillSolid(img, color.NRGBA{0x20, 0x10, 0x10, 255})
	return img
}
