package render

import (
	"bufio"
	"context"
	"encoding/binary"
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
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/Expos-AI/phosphor/internal/logx"
	"github.com/Expos-AI/phosphor/internal/lowpriv"
)

// Media limits. A crafted image can declare huge dimensions in a few bytes
// and make the decoder allocate gigabytes; themes are shareable, so every
// image is checked before decoding.
const (
	maxImageSide   = 8192
	maxImagePixels = 40 << 20  // 40 megapixels
	maxGIFFile     = 64 << 20  // bytes
	gifBudget      = 192 << 20 // decoded frames kept in memory

	// gif.DecodeAll keeps every frame, one byte per pixel, before anything
	// is scaled. A 64 MB file can hold thousands of 8192x4096 frames (tens
	// of GB, and running out of memory can't be recovered from), so the
	// frames are counted before decoding.
	maxGIFFrames     = 4000
	gifDecodeBudget  = 1 << 30 // a minute of full-frame 1080p at 8 fps
	gifFrameOverhead = 8 << 10 // image header and a local colour table
)

// scanGIF walks a GIF's blocks without decompressing anything and returns
// the logical screen size, the frame count and the bytes DecodeAll would
// allocate. It reads each block exactly as image/gif does, quirks included
// (a plain-text extension is 13 bytes whatever its size byte says), so a
// file can't show the two a different number of frames. It stops quietly at
// anything malformed: the decoder stops there too, and reports it.
func scanGIF(r io.Reader) (w, h, frames int, total int64) {
	br := bufio.NewReader(r)
	var b [256]byte
	read := func(n int) bool { _, err := io.ReadFull(br, b[:n]); return err == nil }
	skip := func(n int) bool { _, err := br.Discard(n); return err == nil }
	table := func(flags byte) bool { return flags&0x80 == 0 || skip(3<<(flags&7+1)) }
	block := func() int { // skips one sub-block; 0 = terminator, -1 = end of data
		n, err := br.ReadByte()
		if err != nil || !skip(int(n)) {
			return -1
		}
		return int(n)
	}
	if !read(13) || string(b[:3]) != "GIF" {
		return
	}
	w, h = int(binary.LittleEndian.Uint16(b[6:])), int(binary.LittleEndian.Uint16(b[8:]))
	if !table(b[10]) {
		return
	}
	for {
		c, err := br.ReadByte()
		if err != nil {
			return
		}
		switch c {
		case 0x2C: // image: descriptor, colour table, LZW code size, data
			if !read(9) {
				return
			}
			frames++
			total += int64(binary.LittleEndian.Uint16(b[4:]))*int64(binary.LittleEndian.Uint16(b[6:])) + gifFrameOverhead
			if !table(b[8]) || !skip(1) {
				return
			}
		case 0x21:
			if !read(1) {
				return
			}
			switch b[0] {
			case 0x01: // plain text
				if !skip(13) {
					return
				}
			case 0xF9: // graphic control: always 6 bytes
				if !read(6) || b[0] != 4 || b[5] != 0 {
					return
				}
				continue
			case 0xFE: // comment
			case 0xFF: // application
				if !read(1) {
					return
				}
				n := int(b[0])
				if !read(n) {
					return
				}
				if string(b[:n]) == "NETSCAPE2.0" {
					// The decoder ends the extension at an empty first block.
					switch block() {
					case -1:
						return
					case 0:
						continue
					}
				}
			default:
				return
			}
		default: // trailer, or something the decoder rejects
			return
		}
		for n := 1; n != 0; {
			if n = block(); n < 0 {
				return
			}
		}
	}
}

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
	st, err := statAsUser(path)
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
	f, err := openAsUser(path)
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

// Media files sit in theme folders, which the user can change: they are
// opened with the user's rights, so a link there can't show a file the user
// couldn't read.
func openAsUser(path string) (f *os.File, err error) {
	if aerr := lowpriv.AsUser(func() error { f, err = os.Open(path); return nil }); aerr != nil {
		return nil, aerr
	}
	return f, err
}

func statAsUser(path string) (st os.FileInfo, err error) {
	if aerr := lowpriv.AsUser(func() error { st, err = os.Stat(path); return nil }); aerr != nil {
		return nil, aerr
	}
	return st, err
}

// gifAnim is a decoded, pre-scaled animated GIF.
type gifAnim struct {
	frames []*image.RGBA
	delays []time.Duration
	total  time.Duration
}

func loadGIF(path string, w, h int, fit string) (*gifAnim, error) {
	f, err := openAsUser(path)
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
	sw, sh, frames, total := scanGIF(f)
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	if frames > maxGIFFrames || total > gifDecodeBudget {
		return nil, fmt.Errorf("GIF is too large to animate: %d frames at %dx%d", frames, sw, sh)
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
// ExtraFFmpegDir is one more folder to look for ffmpeg.exe in: the folder
// Phosphor was unzipped to, when the running exe is the copy the logon task
// starts from somewhere else. Set once at start, before any renderer runs.
var ExtraFFmpegDir string

func FFmpegPath(hint string) string {
	cands := []string{hint}
	if ExtraFFmpegDir != "" {
		cands = append(cands, filepath.Join(ExtraFFmpegDir, "ffmpeg.exe"))
	}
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
	done   chan struct{} // closed when the decoder goroutine has ended
	mu     sync.Mutex
	frame  *image.RGBA
	err    error
}

// ffmpeg is restarted when it exits: after 2 s at first, then twice as long
// each time up to a minute, so a missing or corrupt file doesn't start a
// process every two seconds for as long as the theme is shown. A run that
// delivered frames for a while puts the delay back.
var (
	videoRetryMin = 2 * time.Second
	videoRetryMax = time.Minute
	videoHealthy  = 10 * time.Second
)

func startVideo(ffmpeg, path string, w, h int, fit string, fps int) *videoStream {
	ctx, cancel := context.WithCancel(context.Background())
	v := &videoStream{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(v.done)
		v.loop(ctx, ffmpeg, path, w, h, fit, fps)
	}()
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
	// Two buffers: ffmpeg fills back, then it is swapped with the
	// published frame. latestInto copies under the lock, so neither
	// buffer is ever read while being written, and nothing is
	// allocated per frame.
	back := image.NewRGBA(image.Rect(0, 0, w, h))
	delay, logged := videoRetryMin, ""
	for ctx.Err() == nil {
		start := time.Now()
		frames, err := v.run(ctx, ffmpeg, path, vf, &back)
		if ctx.Err() != nil {
			return
		}
		// A short clip that ffmpeg can't loop by itself ends after a second
		// or more of frames: that is playing, not failing.
		if frames >= fps || (frames > 0 && time.Since(start) >= videoHealthy) {
			delay, logged = videoRetryMin, ""
		}
		v.setErr(err)
		if msg := err.Error(); msg != logged { // once per problem, not once per retry
			logx.Warn("video: %s (retrying)", msg)
			logged = msg
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(2*delay, videoRetryMax)
	}
}

// ffmpeg prefixes its messages with "[mov,mp4 @ 000001d2c3b4a5f6]"; the
// address differs on every run and would make the same error look new.
var ffmpegAddr = regexp.MustCompile(` @ (0x)?[0-9a-fA-F]+\]`)

// run plays the file with one ffmpeg process until it exits or ctx ends,
// and returns how many frames arrived and why it stopped. ffmpeg loops the
// file itself, so coming back at all means something went wrong.
func (v *videoStream) run(ctx context.Context, ffmpeg, path, vf string, back **image.RGBA) (int, error) {
	// The media file comes with the theme: the whitelist keeps one that is
	// really a playlist from making ffmpeg fetch URLs.
	cmd := exec.CommandContext(ctx, ffmpeg, "-hide_banner", "-loglevel", "error", "-nostdin", "-re", "-stream_loop", "-1",
		"-protocol_whitelist", "file,pipe", "-i", path, "-an", "-vf", vf, "-f", "rawvideo", "-pix_fmt", "rgba", "-")
	cmd.WaitDelay = 2 * time.Second // Wait must not hang on a pipe something else still holds
	hideWindow(cmd)
	// ffmpeg parses a file from anywhere and may itself be a file any
	// program could have replaced: it never runs with our admin rights.
	if err := lowpriv.Apply(cmd); err != nil {
		return 0, fmt.Errorf("ffmpeg was not started: it could not be given ordinary user rights (%w)", err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return 0, fmt.Errorf("ffmpeg: %w", err)
	}
	var stderr headBuf
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("ffmpeg: %w", err)
	}
	// Killing ffmpeg (CommandContext does) normally ends the read below;
	// closing our end of the pipe ends it whatever happens to the process.
	unblock := context.AfterFunc(ctx, func() { out.Close() })
	frames := 0
	for {
		if _, err := io.ReadFull(out, (*back).Pix); err != nil {
			break
		}
		frames++
		v.mu.Lock()
		if v.frame == nil {
			v.frame = image.NewRGBA((*back).Rect)
		}
		v.frame, *back = *back, v.frame
		v.err = nil
		v.mu.Unlock()
	}
	unblock()
	_ = cmd.Process.Kill() // it may have closed its output and stayed alive
	werr := cmd.Wait()
	msg := strings.TrimSpace(ffmpegAddr.ReplaceAllString(string(stderr.b), "]"))
	if msg == "" && werr != nil {
		msg = werr.Error()
	}
	if msg == "" {
		msg = "stopped without an error message"
	}
	return frames, fmt.Errorf("ffmpeg: %s", msg)
}

// headBuf keeps the first 2 KB written to it: a broken file can make ffmpeg
// print errors for as long as it runs.
type headBuf struct{ b []byte }

func (h *headBuf) Write(p []byte) (int, error) {
	if room := 2048 - len(h.b); room > 0 {
		h.b = append(h.b, p[:min(room, len(p))]...)
	}
	return len(p), nil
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
