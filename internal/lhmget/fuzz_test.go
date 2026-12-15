package lhmget

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// FuzzPackage: a package as downloaded (a zip with a nuspec) is unpacked
// without panicking, and only into the folder it was given.
func FuzzPackage(f *testing.F) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("x.nuspec")
	w.Write([]byte(`<package><metadata><dependencies><group targetFramework=".NETFramework4.7.2"><dependency id="A" version="[1.0,)"/></group></dependencies></metadata></package>`))
	for _, n := range []string{"lib/net472/a.dll", "lib/net472/../../b.dll", `lib\net472\c:d.dll`, "runtimes/win-x64/lib/net472/e.dll"} {
		w, _ = zw.Create(n)
		w.Write([]byte("MZ"))
	}
	zw.Close()
	f.Add(buf.Bytes())
	f.Fuzz(func(t *testing.T, b []byte) {
		spec, files, err := readPackage(b)
		if err != nil {
			return
		}
		for _, d := range pickDeps(spec) {
			_ = minVersion(d.Version)
		}
		root := t.TempDir()
		dir := filepath.Join(root, "lib")
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		_, _ = copyBestLib(files, dir)
		ents, _ := os.ReadDir(root)
		if len(ents) != 1 {
			t.Fatalf("files written outside the folder: %v", ents)
		}
	})
}

func FuzzVersion(f *testing.F) {
	for _, s := range []string{"1.0", "[1.2.3.0, 2)", "1.0.0-beta+meta", "(,", ""} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		_ = minVersion(s)
		_ = NormalizeVersion(s)
	})
}
