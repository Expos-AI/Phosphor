package sensors

import "testing"

// FuzzLHMRows: the sidecar's output is parsed and mapped without panicking,
// whatever LibreHardwareMonitor (or something posing as it) prints.
func FuzzLHMRows(f *testing.F) {
	f.Add(`[{"hw":"Cpu","hn":"AMD Ryzen","t":"Temperature","n":"Core (Tctl/Tdie)","v":55.5}]`)
	f.Add(`[{"hw":"GpuNvidia","t":"Load","n":"GPU Core","v":NaN},{"v":-Infinity}]`)
	f.Add("\xef\xbb\xbf[]")
	f.Fuzz(func(t *testing.T, line string) {
		rows, err := parseRows(line)
		if err != nil {
			return
		}
		_ = mapLHM(rows)
	})
}
