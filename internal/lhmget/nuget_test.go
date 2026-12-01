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
