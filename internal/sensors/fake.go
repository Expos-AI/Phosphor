package sensors

import (
	"context"
	"math"
	"time"
)

// Fake produces plausible moving values; used for development off Windows.
type Fake struct{ start time.Time }

func NewFake() *Fake                        { return &Fake{start: time.Now()} }
func (f *Fake) Name() string                { return "Simulated" }
func (f *Fake) Status() string              { return "simulated values" }
func (f *Fake) Start(context.Context) error { return nil }

func (f *Fake) Poll() []Reading {
	t := time.Since(f.start).Seconds()
	w := func(base, amp, period, phase float64) float64 {
		return base + amp*math.Sin(2*math.Pi*t/period+phase)
	}
	return []Reading{
		{Key: "cpu.temp", Label: "CPU temperature", Group: "CPU", Unit: "°C", Value: w(52, 9, 20, 0)},
		{Key: "weather.temp", Label: "Temperature (Simulated City)", Group: "Weather", Unit: "°C", Value: 18},
		{Key: "weather.high", Label: "Today's high", Group: "Weather", Unit: "°C", Value: 22},
		{Key: "weather.low", Label: "Today's low", Group: "Weather", Unit: "°C", Value: 11},
		{Key: "weather.code", Label: "Condition code (WMO)", Group: "Weather", Value: 2},
		{Key: "weather.isDay", Label: "Daytime (1 = day)", Group: "Weather", Value: 1},
		{Key: "weather.humidity", Label: "Humidity", Group: "Weather", Unit: "%", Value: 55},
		{Key: "cpu.usage", Label: "CPU usage", Group: "CPU", Unit: "%", Value: w(28, 22, 11, 1)},
		{Key: "cpu.clock", Label: "CPU clock", Group: "CPU", Unit: "MHz", Value: w(4650, 300, 7, 2)},
		{Key: "cpu.power", Label: "CPU power", Group: "CPU", Unit: "W", Value: w(70, 30, 13, 0.5)},
		{Key: "gpu.temp", Label: "GPU temperature", Group: "GPU", Unit: "°C", Value: w(58, 12, 25, 2)},
		{Key: "gpu.usage", Label: "GPU usage", Group: "GPU", Unit: "%", Value: w(45, 40, 17, 0)},
		{Key: "gpu.clock", Label: "GPU clock", Group: "GPU", Unit: "MHz", Value: w(2100, 400, 9, 1)},
		{Key: "gpu.power", Label: "GPU power", Group: "GPU", Unit: "W", Value: w(180, 90, 15, 1)},
		{Key: "gpu.fan", Label: "GPU fan", Group: "Fans", Unit: "RPM", Value: w(1300, 400, 30, 0)},
		{Key: "mem.usage", Label: "Memory usage", Group: "Memory", Unit: "%", Value: w(41, 4, 60, 0)},
		{Key: "mem.used", Label: "Memory used", Group: "Memory", Unit: "GB", Value: w(13.1, 1.2, 60, 0)},
		{Key: "mem.total", Label: "Memory total", Group: "Memory", Unit: "GB", Value: 64},
		{Key: "disk.temp", Label: "Disk temperature", Group: "Storage", Unit: "°C", Value: w(44, 2, 90, 0)},
		{Key: "disk.activity", Label: "Disk activity", Group: "Storage", Unit: "%", Value: math.Max(0, w(5, 15, 8, 0))},
		{Key: "net.down", Label: "Download", Group: "Network", Unit: "KB/s", Value: math.Max(0, w(300, 600, 5, 0))},
		{Key: "net.up", Label: "Upload", Group: "Network", Unit: "KB/s", Value: math.Max(0, w(40, 60, 6, 0))},
		{Key: "fan.cpu", Label: "CPU fan", Group: "Fans", Unit: "RPM", Value: w(1100, 150, 40, 0)},
		{Key: "fan.pump", Label: "AIO pump", Group: "Fans", Unit: "RPM", Value: w(2700, 50, 40, 0)},
		{Key: "gpu.hotspot", Label: "GPU hot spot", Group: "GPU", Unit: "°C", Value: w(70, 12, 25, 2)},
		{Key: "gpu.memUsage", Label: "GPU memory usage", Group: "GPU", Unit: "%", Value: w(38, 5, 50, 0)},
		{Key: "gpu.memClock", Label: "GPU memory clock", Group: "GPU", Unit: "MHz", Value: 2500},
		{Key: "mem.clock", Label: "Memory clock", Group: "Memory", Unit: "MHz", Value: 3000},
		{Key: "mem.temp", Label: "Memory temperature", Group: "Memory", Unit: "°C", Value: w(41, 2, 80, 0)},
		{Key: "mb.temp", Label: "Motherboard temperature", Group: "Motherboard", Unit: "°C", Value: w(36, 1, 90, 0)},
		{Key: "cpu.voltage", Label: "CPU core voltage", Group: "CPU", Unit: "V", Value: w(1.15, 0.08, 9, 0)},
		{Key: "disk.used", Label: "Disk space used", Group: "Storage", Unit: "%", Value: 63},
	}
}
