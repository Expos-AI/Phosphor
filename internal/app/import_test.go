package app

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

func TestSafeZipName(t *testing.T) {
	for in, want := range map[string]string{
		"theme.json":             "theme.json",
		"My Theme/bg.png":        "bg.png",
		"../../../evil.png":      "evil.png", // flattened: only the base name is kept
		`..\..\Windows\evil.png`: "evil.png",
		`C:\Windows\evil.png`:    "evil.png",
		"C:evil.png":             "",
		"con.png":                "",
		"NUL.mp4":                "",
		"com1.gif":               "",
		"lpt9.jpg":               "",
		"bg.png.":                "",
		"bg.png ":                "",
		"..":                     "",
		"dir/":                   "",
		"a\x00b.png":             "",
		"normal name (2).webp":   "normal name (2).webp",
		"console.png":            "console.png",
		"com10.png":              "com10.png",
	} {
		if got := safeZipName(in); got != want {
			t.Errorf("safeZipName(%q) = %q, want %q", in, got, want)
		}
	}
}

func zipOf(t *testing.T, files map[string][]byte) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for n, b := range files {
		w, err := zw.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		w.Write(b)
	}
	zw.Close()
	return buf.Bytes()
}

func TestReadThemeZip(t *testing.T) {
	z := zipOf(t, map[string][]byte{
		"x/theme.json":     []byte(`{"name":"x"}`),
		"x/bg.png":         []byte("png"),
		"../../escape.png": []byte("png2"),
		"x/readme.exe":     []byte("MZ"),
		"x/nul.png":        []byte("dev"),
	})
	files, err := readThemeZip(bytes.NewReader(z), int64(len(z)))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := files["readme.exe"]; ok {
		t.Error("non-media file unpacked")
	}
	if _, ok := files["nul.png"]; ok {
		t.Error("Windows device name unpacked")
	}
	for n := range files {
		if strings.ContainsAny(n, `/\`) {
			t.Errorf("unpacked a path, not a name: %q", n)
		}
	}
	if string(files["escape.png"]) != "png2" || string(files["bg.png"]) != "png" {
		t.Errorf("files: %v", files)
	}
}

func TestReadThemeZipLimits(t *testing.T) {
	// theme.json over 4 MB of zeros compresses to a few KB: a mini zip bomb.
	big := make([]byte, 5<<20)
	z := zipOf(t, map[string][]byte{"theme.json": big})
	if _, err := readThemeZip(bytes.NewReader(z), int64(len(z))); err == nil {
		t.Fatal("oversized theme.json accepted")
	}
	z = zipOf(t, map[string][]byte{"bg.png": []byte("x")})
	if _, err := readThemeZip(bytes.NewReader(z), int64(len(z))); err == nil {
		t.Fatal("zip without theme.json accepted")
	}
	if _, err := readThemeZip(bytes.NewReader(nil), maxImportZip+1); err == nil {
		t.Fatal("oversized zip accepted")
	}
}
