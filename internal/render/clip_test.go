package render

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// runClip runs MakeClip with the test binary as ffmpeg (see TestMain) and
// returns the arguments it was given.
func runClip(t *testing.T, mode string, c ClipSpec) ([]string, error) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Skip(err)
	}
	dst := filepath.Join(t.TempDir(), "out.mp4.tmp")
	if err := MakeClip(context.Background(), exe, mode, dst, c); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("no output: %v", err)
	}
	return strings.Split(string(b), "\n"), nil
}

func argAfter(args []string, flag string) string {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func TestMakeClipCuttingAndFraming(t *testing.T) {
	args, err := runClip(t, "clipok", ClipSpec{Start: 83.5, End: 98.5, W: 320, H: 240, FPS: 24, Fit: "cover", PanX: 0.3, PanY: 0.5, Zoom: 1.2})
	if err != nil {
		t.Fatal(err)
	}
	if got := argAfter(args, "-ss"); got != "83.500" {
		t.Errorf("-ss %q", got)
	}
	if got := argAfter(args, "-t"); got != "15.000" {
		t.Errorf("-t %q", got)
	}
	if got := argAfter(args, "-c:v"); got != "libx264" {
		t.Errorf("encoder %q", got)
	}
	// 320x240 zoomed 1.2x is 384x288; the crop keeps 30% of the spare width on the left.
	want := "scale=384:288:force_original_aspect_ratio=increase:flags=lanczos,crop=320:240:(iw-320)*0.3000:(ih-240)*0.5000,setsar=1,fps=24,format=yuv420p"
	if got := argAfter(args, "-vf"); got != want {
		t.Errorf("-vf\n got %s\nwant %s", got, want)
	}
	if argAfter(args, "-protocol_whitelist") != "file,pipe" || argAfter(args, "-an") != "-sn" {
		t.Errorf("source not locked down / audio kept: %q", args)
	}
}

func TestMakeClipFits(t *testing.T) {
	for fit, want := range map[string]string{
		"contain": "scale=320:240:force_original_aspect_ratio=decrease:flags=lanczos,pad=320:240:(ow-iw)/2:(oh-ih)/2,",
		"stretch": "scale=320:240:flags=lanczos,",
		"bogus":   "scale=320:240:force_original_aspect_ratio=increase:flags=lanczos,crop=320:240:(iw-320)*0.5000:(ih-240)*0.5000,",
	} {
		args, err := runClip(t, "clipok", ClipSpec{End: 5, W: 320, H: 240, FPS: 24, Fit: fit, PanX: 0.5, PanY: 0.5})
		if err != nil {
			t.Fatal(err)
		}
		if got := argAfter(args, "-vf"); !strings.HasPrefix(got, want) {
			t.Errorf("%s: -vf %s", fit, got)
		}
	}
}

// Out-of-range pan, zoom and fps are pulled back instead of reaching ffmpeg.
func TestMakeClipClampsInput(t *testing.T) {
	args, err := runClip(t, "clipok", ClipSpec{Start: -4, End: 2, W: 320, H: 240, FPS: 9999, Fit: "cover", PanX: -3, PanY: 7, Zoom: 500})
	if err != nil {
		t.Fatal(err)
	}
	vf := argAfter(args, "-vf")
	for _, want := range []string{"scale=2560:1920:", "(iw-320)*0.0000", "(ih-240)*1.0000", "fps=24,"} {
		if !strings.Contains(vf, want) {
			t.Errorf("-vf %s lacks %s", vf, want)
		}
	}
	if got := argAfter(args, "-ss"); got != "0.000" {
		t.Errorf("-ss %q", got)
	}
}

func TestMakeClipFallsBackWithoutX264(t *testing.T) {
	args, err := runClip(t, "clipnox264", ClipSpec{End: 5, W: 320, H: 240, FPS: 24})
	if err != nil {
		t.Fatal(err)
	}
	if got := argAfter(args, "-c:v"); got != "mpeg4" {
		t.Errorf("encoder %q", got)
	}
}

func TestMakeClipRejects(t *testing.T) {
	exe, _ := os.Executable()
	dst := filepath.Join(t.TempDir(), "x.mp4")
	for name, c := range map[string]ClipSpec{
		"too short": {Start: 5, End: 5.1, W: 320, H: 240},
		"backwards": {Start: 9, End: 3, W: 320, H: 240},
		"too long":  {End: MaxClipSeconds + 1, W: 320, H: 240},
		"tiny":      {End: 5, W: 2, H: 240},
		"huge":      {End: 5, W: 320, H: 1 << 20},
	} {
		if err := MakeClip(context.Background(), exe, "clipok", dst, c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := MakeClip(context.Background(), "", "clipok", dst, ClipSpec{End: 5, W: 320, H: 240}); err == nil || !strings.Contains(err.Error(), "ffmpeg") {
		t.Errorf("no ffmpeg: %v", err)
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Error("a rejected clip wrote a file")
	}
	if err := MakeClip(context.Background(), exe, "fail", dst, ClipSpec{End: 5, W: 320, H: 240}); err == nil || strings.Contains(err.Error(), "000001d2") {
		t.Errorf("ffmpeg failure: %v", err)
	}
}

// A start past the end of the video makes ffmpeg write an empty file and
// exit 0: that must be an error, not a blank background.
func TestMakeClipEmptyOutput(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "out.mp4")
	err = MakeClip(context.Background(), exe, "clipempty", dst, ClipSpec{Start: 9999, End: 10010, W: 320, H: 240})
	if err == nil || !strings.Contains(err.Error(), "past the end") {
		t.Fatalf("got %v, want the past-the-end error", err)
	}
}
