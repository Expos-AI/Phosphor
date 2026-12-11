package sensors

import "testing"

func TestMapLHMPicksDiscreteGPUAndRyzenTemp(t *testing.T) {
	rows := []lhmSensor{
		{ID: "/amdcpu/0/temperature/2", Name: "Core (Tctl/Tdie)", HW: "AMD Ryzen 7 7800X3D", HWType: "Cpu", Type: "Temperature", Value: 61.5},
		{ID: "/amdcpu/0/power/0", Name: "Package", HW: "AMD Ryzen 7 7800X3D", HWType: "Cpu", Type: "Power", Value: 55},
		{ID: "/amdcpu/0/clock/1", Name: "Core #1", HW: "AMD Ryzen 7 7800X3D", HWType: "Cpu", Type: "Clock", Value: 4800},
		{ID: "/amdcpu/0/clock/2", Name: "Core #2", HW: "AMD Ryzen 7 7800X3D", HWType: "Cpu", Type: "Clock", Value: 4600},
		{ID: "/gpu-amd/0/temperature/0", Name: "GPU Core", HW: "AMD Radeon(TM) Graphics", HWType: "GpuAmd", Type: "Temperature", Value: 40},
		{ID: "/gpu-nvidia/0/temperature/0", Name: "GPU Core", HW: "NVIDIA GeForce RTX 4070", HWType: "GpuNvidia", Type: "Temperature", Value: 47},
		{ID: "/gpu-nvidia/0/load/0", Name: "GPU Core", HW: "NVIDIA GeForce RTX 4070", HWType: "GpuNvidia", Type: "Load", Value: 30},
		{ID: "/gpu-nvidia/0/fan/0", Name: "GPU Fan", HW: "NVIDIA GeForce RTX 4070", HWType: "GpuNvidia", Type: "Fan", Value: 896},
		{ID: "/lpc/nct6799d/0/fan/1", Name: "CPU Fan", HW: "Nuvoton NCT6799D", HWType: "SuperIO", Type: "Fan", Value: 1150},
		{ID: "/lpc/nct6799d/0/fan/2", Name: "AIO Pump", HW: "Nuvoton NCT6799D", HWType: "SuperIO", Type: "Fan", Value: 2650},
		{ID: "/gpu-nvidia/0/clock/4", Name: "GPU Memory", HW: "NVIDIA GeForce RTX 4070", HWType: "GpuNvidia", Type: "Clock", Value: 10500},
		{ID: "/nic/0/data/2", Name: "Data Downloaded", HW: "Ethernet", HWType: "Network", Type: "Data", Value: 2.5},
		{ID: "/nvme/0/temperature/0", Name: "Temperature", HW: "Samsung 990", HWType: "Storage", Type: "Temperature", Value: 52},
	}
	got := map[string]float64{}
	for _, r := range mapLHM(rows) {
		got[r.Key] = r.Value
	}
	want := map[string]float64{"cpu.temp": 61.5, "cpu.power": 55, "cpu.clock": 4700, "gpu.temp": 47, "gpu.usage": 30, "gpu.fan": 896, "fan.cpu": 1150, "fan.pump": 2650, "disk.temp": 52, "gpu.memClock": 10500, "net.totalDown": 2560}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %v, want %v", k, got[k], v)
		}
	}
	if _, ok := got["lhm:/gpu-amd/0/temperature/0"]; !ok {
		t.Error("raw sensors should be exposed too")
	}
}

func TestParseRowsToleratesNonFinite(t *testing.T) {
	rows, err := parseRows(`[{"id":"/a","n":"A","h":"H","ht":"Cpu","t":"Temperature","v":41.5},{"id":"/b","n":"B","v":NaN},{"id":"/c","n":"C","v": -Infinity},{"id":"/d","n":"D","v":Infinity},{"id":"/e","n":"E"},{"id":"/f","n":"F","v":0}]`)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].ID != "/a" || rows[0].Value != 41.5 || rows[0].HWType != "Cpu" || rows[1].ID != "/f" || rows[1].Value != 0 {
		t.Fatalf("rows %+v", rows)
	}
	if rows, err := parseRows("[]"); err != nil || len(rows) != 0 {
		t.Fatalf("empty list: %v %v", rows, err)
	}
	if _, err := parseRows("WARNING: something"); err == nil {
		t.Fatal("a non-JSON line should be an error")
	}
}
