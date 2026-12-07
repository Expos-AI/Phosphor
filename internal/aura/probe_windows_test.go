//go:build windows

package aura

import (
	"os"
	"testing"

	"github.com/Expos-AI/phosphor/internal/panel"
)

// Asks the real controller who it is (read-only). PHOSPHOR_AURA=1 to run.
func TestProbe(t *testing.T) {
	if os.Getenv("PHOSPHOR_AURA") == "" {
		t.Skip("set PHOSPHOR_AURA=1 to talk to the motherboard's controller")
	}
	for _, pid := range ProductIDs {
		dev, err := panel.OpenVendorHID(VendorID, pid, UsagePage, Usage)
		if err != nil {
			t.Logf("%04X: %v", pid, err)
			continue
		}
		c, err := Open(dev)
		if err != nil {
			dev.Close()
			t.Fatalf("%04X: %v", pid, err)
		}
		defer c.Close()
		t.Logf("%04X: firmware %q, %d mainboard LEDs (of which %d RGB headers), %d ARGB headers", pid, c.Info.Firmware, c.Info.MainboardLEDs, c.Info.RGBHeaders, c.Info.ARGBHeaders)
		t.Logf("config: % x", c.Info.Config)
		return
	}
	t.Fatal("no ASUS Aura controller found")
}
