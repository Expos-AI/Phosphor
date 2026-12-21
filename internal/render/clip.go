package render

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/Expos-AI/phosphor/internal/lowpriv"
)

// ClipSpec says which part of a video to keep and how to frame it.
type ClipSpec struct {
	Start, End float64 // seconds into the source
	W, H, FPS  int     // output size and frame rate (the screen's)
	Fit        string  // cover | contain | stretch
	PanX, PanY float64 // 0..1: which part stays when cover crops (0.5 = centre)
	Zoom       float64 // >= 1: zoom in further than cover
}

// MaxClipSeconds keeps a clip from becoming a full movie re-encode.
const MaxClipSeconds = 600

// MakeClip cuts src down to the chosen part, framed for the screen, into dst
// (an .mp4). Pre-cutting means the player decodes a tiny file at the
// screen's size instead of the whole 1080p source on every loop. ffmpeg runs
// with the user's rights, like the player.
func MakeClip(ctx context.Context, ffmpeg, src, dst string, c ClipSpec) error {
	if ffmpeg == "" {
		return fmt.Errorf("ffmpeg.exe not found: set its location in Settings (TRCC's copy works)")
	}
	if c.W < 8 || c.H < 8 || c.W > 4096 || c.H > 4096 {
		return fmt.Errorf("bad clip size %dx%d", c.W, c.H)
	}
	if c.FPS <= 0 || c.FPS > 60 {
		c.FPS = 24
	}
	if c.Start < 0 {
		c.Start = 0
	}
	dur := c.End - c.Start
	if dur < 0.2 {
		return fmt.Errorf("the clip is too short: pick an end after the start")
	}
	if dur > MaxClipSeconds {
		return fmt.Errorf("the clip is longer than %d minutes: pick a shorter part", MaxClipSeconds/60)
	}
	clamp := func(v float64) float64 { return max(0, min(1, v)) }
	px, py := clamp(c.PanX), clamp(c.PanY)
	zoom := max(1, min(c.Zoom, 8))
	var vf string
	switch c.Fit {
	case "stretch":
		vf = fmt.Sprintf("scale=%d:%d:flags=lanczos", c.W, c.H)
	case "contain":
		vf = fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease:flags=lanczos,pad=%d:%d:(ow-iw)/2:(oh-ih)/2", c.W, c.H, c.W, c.H)
	default: // cover, with the pan choosing what survives the crop
		zw, zh := int(float64(c.W)*zoom+0.5)&^1, int(float64(c.H)*zoom+0.5)&^1
		vf = fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=increase:flags=lanczos,crop=%d:%d:(iw-%d)*%.4f:(ih-%d)*%.4f",
			zw, zh, c.W, c.H, c.W, px, c.H, py)
	}
	vf += fmt.Sprintf(",setsar=1,fps=%d,format=yuv420p", c.FPS)
	// Warnings too: "Output file is empty" is one, and it is how a start past
	// the end of the video shows up (ffmpeg still exits 0).
	base := []string{"-hide_banner", "-loglevel", "warning", "-nostdin", "-y",
		"-protocol_whitelist", "file,pipe",
		"-ss", fmt.Sprintf("%.3f", c.Start), "-t", fmt.Sprintf("%.3f", dur), "-i", src,
		"-an", "-sn", "-dn", "-map_metadata", "-1", "-vf", vf}
	tail := []string{"-movflags", "+faststart", "-f", "mp4", dst} // dst may be a .tmp name
	// libx264 when this ffmpeg has it (TRCC's does), plain MPEG-4 otherwise.
	encoders := [][]string{
		{"-c:v", "libx264", "-preset", "veryfast", "-crf", "18", "-g", fmt.Sprint(c.FPS * 2)},
		{"-c:v", "mpeg4", "-q:v", "2"},
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	var last error
	for _, enc := range encoders {
		args := append(append(append([]string{}, base...), enc...), tail...)
		cmd := exec.CommandContext(ctx, ffmpeg, args...)
		hideWindow(cmd)
		if err := lowpriv.Apply(cmd); err != nil {
			return fmt.Errorf("ffmpeg was not started: it could not be given ordinary user rights (%w)", err)
		}
		var stderr headBuf
		cmd.Stderr = &stderr
		err := cmd.Run()
		if err == nil {
			if strings.Contains(string(stderr.b), "Output file is empty") {
				return fmt.Errorf("there is no video there: the start is past the end of the file")
			}
			return nil
		}
		msg := strings.TrimSpace(ffmpegAddr.ReplaceAllString(string(stderr.b), "]"))
		if msg == "" {
			msg = err.Error()
		}
		last = fmt.Errorf("ffmpeg: %s", msg)
		if ctx.Err() != nil {
			break
		}
	}
	return last
}
