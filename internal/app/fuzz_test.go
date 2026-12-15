package app

import (
	"archive/zip"
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Expos-AI/phosphor/internal/render"
)

// FuzzThemeZip: whatever a shared theme zip holds, unpacking it must not
// panic, and every name it lets through must be a plain file name that
// stays in the theme folder and that Windows won't map to a device.
func FuzzThemeZip(f *testing.F) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, n := range []string{"theme.json", "a/b/bg.png", `..\..\evil.png`, "COM1.png", "NUL .mp4", "x:y.gif"} {
		w, _ := zw.Create(n)
		w.Write([]byte(`{"width":480,"height":480}`))
	}
	zw.Close()
	f.Add(buf.Bytes())
	f.Add([]byte("PK\x05\x06" + strings.Repeat("\x00", 18)))
	f.Fuzz(func(t *testing.T, b []byte) {
		files, err := readThemeZip(bytes.NewReader(b), int64(len(b)))
		if err != nil {
			return
		}
		dir := t.TempDir()
		for name := range files {
			if name != filepath.Base(name) || !filepath.IsLocal(name) {
				t.Fatalf("zip name %q leaves the theme folder", name)
			}
			if name != "theme.json" {
				th := render.Theme{Dir: dir}
				if _, ok := th.SafeMediaPath(name); !ok {
					t.Fatalf("zip name %q passed the zip check but isn't a safe media name", name)
				}
			}
		}
	})
}

// FuzzSafeZipName checks the name filter on its own, where the fuzzer can
// reach the Windows device-name and trailing-character rules quickly.
func FuzzSafeZipName(f *testing.F) {
	for _, s := range []string{"bg.png", "COM¹.png", "con.mp4", "a..b.png", "x.png ", "dir/LPT9.gif", "CONIN$.webp"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		n := safeZipName(s)
		if n == "" || !mediaExt[strings.ToLower(filepath.Ext(n))] {
			return
		}
		th := render.Theme{Dir: "C:\\t"}
		if _, ok := th.SafeMediaPath(n); !ok {
			t.Fatalf("safeZipName(%q) = %q, which isn't a safe media name", s, n)
		}
	})
}

// FuzzConfig: a damaged or hand-edited config.json leaves every setting in
// its allowed range.
func FuzzConfig(f *testing.F) {
	f.Add([]byte(`{"brightness":-5,"fps":1000,"orientation":45,"weatherPlace":"` + strings.Repeat("é", 80) + `"}`))
	f.Add([]byte(`not json`))
	f.Fuzz(func(t *testing.T, b []byte) {
		c := defaultConfig()
		decodeConfig(filepath.Join(t.TempDir(), "config.json"), b, &c)
		if c.Brightness < 1 || c.Brightness > 100 || c.FPS < 1 || c.FPS > 30 || c.Quality < 40 || c.Quality > 100 {
			t.Fatalf("out of range: %+v", c)
		}
		if len(c.WeatherPlace) > 100 || !utf8Valid(c.WeatherPlace) {
			t.Fatalf("weather place %q", c.WeatherPlace)
		}
	})
}

func utf8Valid(s string) bool { return strings.ToValidUTF8(s, "\uFFFD") == s }
