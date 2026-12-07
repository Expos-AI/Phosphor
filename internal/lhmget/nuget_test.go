package lhmget

import (
	"archive/zip"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"
)

func nupkg(t *testing.T, id, ver, nuspecDeps string, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create(id + ".nuspec")
	fmt.Fprintf(w, `<?xml version="1.0"?><package xmlns="http://schemas.microsoft.com/packaging/2013/05/nuspec.xsd"><metadata><id>%s</id><version>%s</version><dependencies>%s</dependencies></metadata></package>`, id, ver, nuspecDeps)
	for n, c := range files {
		w, _ := zw.Create(n)
		w.Write([]byte(c))
	}
	zw.Close()
	return buf.Bytes()
}

func TestInstallPicksNet472Tree(t *testing.T) {
	pk := map[string][]byte{
		Feed + "librehardwaremonitorlib/index.json": []byte(`{"versions":["0.9.5","0.9.6","0.9.7-beta1"]}`),
		Feed + "librehardwaremonitorlib/0.9.6/librehardwaremonitorlib.0.9.6.nupkg": nupkg(t, "LibreHardwareMonitorLib", "0.9.6", `
			<group targetFramework=".NETFramework4.7.2"><dependency id="HidSharp" version="2.6.4"/><dependency id="System.Memory" version="[4.6.3, )"/><dependency id="System.Management" version="11.0.0"/><dependency id="Microsoft.Windows.CsWin32" version="0.3.371"/></group>
			<group targetFramework="net10.0"><dependency id="Mono.Posix.NETStandard" version="1.0.0"/></group>`,
			// The real package's layout (main.nuget.target): per-RID folders plus a ref/ assembly.
			map[string]string{"runtimes/win-x64/lib/net472/LibreHardwareMonitorLib.dll": "net472",
				"runtimes/win-x64/lib/net10.0/LibreHardwareMonitorLib.dll": "net10",
				"runtimes/win-x86/lib/net472/LibreHardwareMonitorLib.dll":  "x86",
				"ref/net472/LibreHardwareMonitorLib.dll":                   "ref"}),
		Feed + "hidsharp/2.6.4/hidsharp.2.6.4.nupkg": nupkg(t, "HidSharp", "2.6.4", "", map[string]string{"lib/net35/HidSharp.dll": "x", "lib/netstandard2.0/HidSharp.dll": "ns20"}),
		Feed + "system.memory/4.6.3/system.memory.4.6.3.nupkg": nupkg(t, "System.Memory", "4.6.3",
			`<group targetFramework=".NETFramework4.6.2"><dependency id="System.Buffers" version="4.6.1"/></group><group targetFramework=".NETStandard2.0"><dependency id="System.Buffers" version="4.6.1"/></group>`,
			map[string]string{"lib/net462/System.Memory.dll": "mem"}),
		Feed + "system.buffers/4.6.1/system.buffers.4.6.1.nupkg":         nupkg(t, "System.Buffers", "4.6.1", "", map[string]string{"lib/net462/System.Buffers.dll": "buf"}),
		Feed + "system.management/11.0.0/system.management.11.0.0.nupkg": nupkg(t, "System.Management", "11.0.0", "", map[string]string{"lib/net462/_._": "", "lib/net10.0/System.Management.dll": "no"}),
	}
	fetch := func(u string) ([]byte, error) {
		if b, ok := pk[u]; ok {
			return b, nil
		}
		return nil, fmt.Errorf("404 %s", u)
	}
	dir := filepath.Join(t.TempDir(), "lhm")
	res, err := Install(fetch, "LibreHardwareMonitorLib", "", dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Version != "0.9.6" {
		t.Fatalf("version %s", res.Version)
	}
	ents, _ := os.ReadDir(dir)
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	want := []string{"HidSharp.dll", "LibreHardwareMonitorLib.dll", "System.Buffers.dll", "System.Memory.dll"}
	if fmt.Sprint(names) != fmt.Sprint(want) {
		t.Fatalf("files %v, want %v", names, want)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "LibreHardwareMonitorLib.dll")); string(b) != "net472" {
		t.Fatalf("picked wrong build: %s", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "HidSharp.dll")); string(b) != "ns20" {
		t.Fatalf("HidSharp should come from netstandard2.0 over net35, got %s", b)
	}
}

func TestVersions(t *testing.T) {
	for in, want := range map[string]string{"[4.6.3, )": "4.6.3", "2.6.4": "2.6.4", "[1.0.0.0]": "1.0.0", "(1.2,2.0)": "1.2.0", "11.0.0-preview.1+abc": "11.0.0-preview.1"} {
		if got := minVersion(in); got != want {
			t.Errorf("minVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func onePackage(t *testing.T, content string) Fetch {
	pk := nupkg(t, "Lib", "1.0.0", "", map[string]string{"lib/net472/Lib.dll": content})
	return func(u string) ([]byte, error) {
		if u == Feed+"lib/1.0.0/lib.1.0.0.nupkg" {
			return pk, nil
		}
		return nil, fmt.Errorf("404 %s", u)
	}
}

func TestInstallKeepsOldCopyWhenDownloadFails(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "lhm")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "Lib.dll"), []byte("old"), 0o644)
	offline := func(u string) ([]byte, error) { return nil, fmt.Errorf("offline") }
	if _, err := Install(offline, "Lib", "1.0.0", dir, nil); err == nil {
		t.Fatal("install should fail offline")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "Lib.dll")); string(b) != "old" {
		t.Fatalf("the working copy was touched: %q", b)
	}
	if ents, _ := os.ReadDir(parent); len(ents) != 1 {
		t.Fatalf("leftovers next to the install: %v", ents)
	}
}

func TestInstallReplacesAndCleansUp(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "lhm")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "Lib.dll"), []byte("old"), 0o644)
	os.WriteFile(filepath.Join(dir, "Gone.dll"), []byte("old"), 0o644)
	os.MkdirAll(filepath.Join(parent, "lhm.new-123"), 0o755) // from an earlier failed run
	os.MkdirAll(filepath.Join(parent, "lhm.old-456"), 0o755)
	os.MkdirAll(filepath.Join(parent, "lhm2"), 0o755) // not ours
	if _, err := Install(onePackage(t, "new"), "Lib", "1.0.0", dir, nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "Lib.dll")); string(b) != "new" {
		t.Fatalf("Lib.dll = %q", b)
	}
	if _, err := os.Stat(filepath.Join(dir, "Gone.dll")); err == nil {
		t.Fatal("a file from the old copy survived")
	}
	ents, _ := os.ReadDir(parent)
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	if fmt.Sprint(names) != "[lhm lhm2]" {
		t.Fatalf("folders after install: %v", names)
	}
}

func TestInstallKeepsOldCopyWhenMainDLLMissing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "lhm")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "Other.dll"), []byte("old"), 0o644)
	// The package installs Lib.dll, but Other.dll is what was asked for.
	pk := nupkg(t, "Other", "1.0.0", "", map[string]string{"lib/net472/Lib.dll": "x"})
	fetch := func(string) ([]byte, error) { return pk, nil }
	if _, err := Install(fetch, "Other", "1.0.0", dir, nil); err == nil {
		t.Fatal("install without the main DLL should fail")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "Other.dll")); string(b) != "old" {
		t.Fatal("the working copy was touched")
	}
}

func TestInstallRefusesLink(t *testing.T) {
	parent := t.TempDir()
	target := filepath.Join(parent, "elsewhere")
	os.MkdirAll(target, 0o755)
	dir := filepath.Join(parent, "lhm")
	if err := os.Symlink(target, dir); err != nil {
		t.Skip("can't create a symlink here:", err)
	}
	if _, err := Install(onePackage(t, "new"), "Lib", "1.0.0", dir, nil); err == nil {
		t.Fatal("install through a link should be refused")
	}
	if ents, _ := os.ReadDir(target); len(ents) != 0 {
		t.Fatalf("files were written through the link: %v", ents)
	}
}

func TestUnsafeFileNameRejected(t *testing.T) {
	pk := nupkg(t, "Lib", "1.0.0", "", map[string]string{"lib/net472/Lib.dll": "x", "lib/net472/x:evil.dll": "y"})
	fetch := func(string) ([]byte, error) { return pk, nil }
	dir := filepath.Join(t.TempDir(), "lhm")
	if _, err := Install(fetch, "Lib", "1.0.0", dir, nil); err == nil {
		t.Fatal("a file name with a colon should be rejected")
	}
	if _, err := os.Stat(dir); err == nil {
		t.Fatal("a failed install left the folder behind")
	}
}
