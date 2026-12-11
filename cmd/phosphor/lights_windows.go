//go:build windows

package main

import (
	"context"
	"time"

	"github.com/Expos-AI/phosphor/internal/app"
	"github.com/Expos-AI/phosphor/internal/aura"
	"github.com/Expos-AI/phosphor/internal/logx"
	"github.com/Expos-AI/phosphor/internal/panel"
)

// openAura opens the motherboard's lighting controller, if there is one.
func openAura() (*aura.Controller, error) {
	var last error
	for _, pid := range aura.ProductIDs {
		dev, err := panel.OpenVendorHID(aura.VendorID, pid, aura.UsagePage, aura.Usage)
		if err != nil {
			last = err
			continue
		}
		c, err := aura.Open(dev)
		if err != nil {
			dev.Close()
			last = err
			continue
		}
		return c, nil
	}
	return nil, last
}

// runLights keeps the motherboard's lights on the colour of a screen: the
// first one (main screen first) whose settings ask for it. The colour comes
// from the frame that screen is showing, so any theme works, animated ones
// included, and a blanked screen turns the lights off with it.
//
// Nothing is saved in the controller: after a power cycle the lights are
// back to what the vendor's software set.
func runLights(ctx context.Context, apps func() []*app.App) {
	const tick = 150 * time.Millisecond
	var (
		ctl     *aura.Controller
		retry   time.Time
		shown   aura.RGB
		sent    bool
		warned  bool
		ticker  = time.NewTicker(tick)
		release = func() {
			if ctl != nil {
				ctl.Close()
				ctl, sent = nil, false
			}
		}
	)
	defer ticker.Stop()
	defer release()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		var src *app.App
		for _, a := range apps() {
			if a.Config().LightSync {
				src = a
				break
			}
		}
		if src == nil {
			if ctl != nil {
				logx.Info("lights: no longer following the screen (they keep their last colour until the PC is powered off)")
			}
			release()
			warned = false
			continue
		}
		if ctl == nil {
			if time.Now().Before(retry) {
				continue
			}
			c, err := openAura()
			if err == nil {
				err = c.Direct()
				if err != nil {
					c.Close()
				}
			}
			if err != nil {
				retry = time.Now().Add(15 * time.Second)
				if !warned {
					logx.Warn("lights: can't use the motherboard's lighting controller: %v", err)
					warned = true
				}
				continue
			}
			ctl, warned = c, false
			logx.Info("lights: following the screen on the ASUS Aura controller (firmware %s, %d board lights, %d addressable headers)",
				c.Info.Firmware, c.Info.MainboardLEDs, c.Info.ARGBHeaders)
		}
		frame := src.Preview()
		if frame == nil {
			continue
		}
		want := aura.Blend(shown, aura.Dominant(frame), 0.3)
		if sent && want == shown {
			continue
		}
		if err := ctl.Fill(want, 0); err != nil {
			logx.Warn("lights: %v; trying again shortly", err)
			release()
			retry = time.Now().Add(5 * time.Second)
			continue
		}
		shown, sent = want, true
	}
}
