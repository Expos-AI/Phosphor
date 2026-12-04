package panel

import (
	"context"
	"testing"
	"time"
)

func waitFor(t *testing.T, what string, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestProfileFW360Ultra(t *testing.T) {
	p := ProfileFor(6, 0)
	if p.Width != 480 || p.Height != 480 || !p.JPEG || p.MountBase != 180 {
		t.Fatalf("unexpected profile %+v", p)
	}
	if a := p.WireAngle(0); a != 180 {
		t.Fatalf("wire angle at 0 = %d, want 180", a)
	}
	if a := p.WireAngle(90); a != 90 {
		t.Fatalf("wire angle at 90 = %d, want 90", a)
	}
}

func TestHeader(t *testing.T) {
	h := FrameHeader(ProfileFor(6, 0), 1234)
	if len(h) != 64 || h[0] != 0x12 || h[4] != 2 || h[8] != 0xE0 || h[12] != 0xE0 || h[56] != 2 {
		t.Fatalf("bad header % x", h)
	}
	if int(h[60])|int(h[61])<<8 != 1234 {
		t.Fatal("bad length")
	}
}

func TestLinkStreamsKeepsAliveAndRecovers(t *testing.T) {
	f := NewFake()
	l := NewLink(f, Options{Keepalive: 30 * time.Millisecond, AllowDeviceReset: true})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go l.Run(ctx)

	waitFor(t, "connect", 2*time.Second, func() bool { _, _, ok := l.Profile(); return ok })
	_, gen, _ := l.Profile()
	l.Submit([]byte("frame-one"), gen)
	waitFor(t, "first frame", time.Second, func() bool { p, _ := f.Snapshot(); return string(p) == "frame-one" })

	// Keepalive: the same frame keeps being resent with no new submits.
	_, n0 := f.Snapshot()
	time.Sleep(200 * time.Millisecond)
	if _, n1 := f.Snapshot(); n1-n0 < 3 {
		t.Fatalf("keepalive resent only %d frames", n1-n0)
	}

	// Fault: several writes fail -> link drops, reconnects, keeps streaming.
	f.mu.Lock()
	f.FailWrites = 3
	f.mu.Unlock()
	waitFor(t, "recovery", 8*time.Second, func() bool {
		s := l.Status()
		return s.Recoveries >= 1 && s.State == StateStreaming
	})
	_, gen2, _ := l.Profile()
	if gen2 == gen {
		t.Fatal("generation did not change after reconnect")
	}
	l.Submit([]byte("stale"), gen) // old generation must be ignored
	l.Submit([]byte("frame-two"), gen2)
	waitFor(t, "frame after recovery", time.Second, func() bool { p, _ := f.Snapshot(); return string(p) == "frame-two" })
}

func TestLinkEscalatesToDeviceRestart(t *testing.T) {
	f := NewFake()
	l := NewLink(f, Options{Keepalive: 20 * time.Millisecond, AllowDeviceReset: true})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go l.Run(ctx)
	waitFor(t, "connect", 2*time.Second, func() bool { _, _, ok := l.Profile(); return ok })
	_, gen, _ := l.Profile()
	l.Submit([]byte("x"), gen)
	f.mu.Lock()
	f.FailWrites = 1000 // a hung controller: every write fails until power-cycled
	f.mu.Unlock()
	waitFor(t, "device restart", 10*time.Second, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.Restarts >= 1
	})
	waitFor(t, "streaming again", 10*time.Second, func() bool { return l.Status().State == StateStreaming })
}

func TestLinkWaitsForAbsentPanel(t *testing.T) {
	f := NewFake()
	f.Present = false
	l := NewLink(f, Options{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go l.Run(ctx)
	time.Sleep(100 * time.Millisecond)
	if s := l.Status(); s.State != StateSearching {
		t.Fatalf("state %s, want searching", s.State)
	}
	f.mu.Lock()
	f.Present = true
	f.mu.Unlock()
	l.Kick()
	waitFor(t, "connect after plug-in", 3*time.Second, func() bool { return l.Status().State == StateStreaming })
}

func TestHealthCheckCatchesSilentPanel(t *testing.T) {
	f := NewFake()
	l := NewLink(f, Options{Keepalive: 20 * time.Millisecond, HealthInterval: time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go l.Run(ctx)
	waitFor(t, "connect", 2*time.Second, func() bool { return l.Status().State == StateStreaming })
	// Panel identity changes (as after a firmware reset to a different mode):
	f.mu.Lock()
	f.PM = 7
	f.mu.Unlock()
	waitFor(t, "reconnect with new profile", 8*time.Second, func() bool {
		p, _, ok := l.Profile()
		return ok && p.PM == 7
	})
}

func TestBrokenDriverIsReinstalled(t *testing.T) {
	f := NewFake()
	f.Problem = 10 // "This device cannot start.", the state from a cold boot
	l := NewLink(f, Options{Keepalive: 20 * time.Millisecond, AllowDeviceReset: true})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go l.Run(ctx)
	waitFor(t, "recovering state", 2*time.Second, func() bool { return l.Status().State == StateRecovering })
	if s := l.Status(); s.LastError == "" {
		t.Fatal("expected a Device Manager problem message")
	}
	waitFor(t, "reinstall + stream", 15*time.Second, func() bool { return l.Status().State == StateStreaming })
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Reinstalls != 1 {
		t.Fatalf("reinstalls = %d, want 1", f.Reinstalls)
	}
}

func TestVetoedRestartFallsBackToReinstall(t *testing.T) {
	f := NewFake()
	f.VetoRestart = true
	l := NewLink(f, Options{Keepalive: 20 * time.Millisecond, AllowDeviceReset: true})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go l.Run(ctx)
	waitFor(t, "connect", 2*time.Second, func() bool { return l.Status().State == StateStreaming })
	_, gen, _ := l.Profile()
	l.Submit([]byte("x"), gen)
	f.mu.Lock()
	f.FailWrites = 1000
	f.mu.Unlock()
	waitFor(t, "reinstall after vetoed restart", 15*time.Second, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.Reinstalls >= 1
	})
	waitFor(t, "streaming again", 10*time.Second, func() bool { return l.Status().State == StateStreaming })
}

func TestNoRepairWhileBlocked(t *testing.T) {
	f := NewFake()
	f.FailWrites = 1 << 20 // every write fails, as when TRCC fights for the panel
	l := NewLink(f, Options{Keepalive: 20 * time.Millisecond, AllowDeviceReset: true,
		Blocked: func() string { return "TRCC.exe" }})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go l.Run(ctx)
	go func() {
		for ctx.Err() == nil {
			if _, gen, ok := l.Profile(); ok {
				l.Submit([]byte{1, 2, 3}, gen)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	time.Sleep(4 * time.Second)
	f.mu.Lock()
	r, ri := f.Restarts, f.Reinstalls
	f.mu.Unlock()
	if r != 0 || ri != 0 {
		t.Fatalf("repaired a device another program holds: %d restarts, %d reinstalls", r, ri)
	}
	if st := l.Status(); st.LastError != "TRCC.exe is using the screen" {
		t.Fatalf("last error %q", st.LastError)
	}
}

func TestRepairsAreRateLimited(t *testing.T) {
	f := NewFake()
	f.FailWrites = 1 << 20
	f.VetoRestart = true
	l := NewLink(f, Options{Keepalive: 20 * time.Millisecond, AllowDeviceReset: true})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go l.Run(ctx)
	go func() {
		for ctx.Err() == nil {
			if _, gen, ok := l.Profile(); ok {
				l.Submit([]byte{1, 2, 3}, gen)
			}
			// keep the panel failing even after a reinstall resets it
			f.mu.Lock()
			f.FailWrites = 1 << 20
			f.mu.Unlock()
			time.Sleep(10 * time.Millisecond)
		}
	}()
	time.Sleep(12 * time.Second)
	f.mu.Lock()
	ri := f.Reinstalls
	f.mu.Unlock()
	if ri > 1 {
		t.Fatalf("%d reinstalls in 12s; a failing panel must not be hammered", ri)
	}
}

func TestDropOffWaitsInsteadOfRepairing(t *testing.T) {
	f := NewFake()
	l := NewLink(f, Options{Keepalive: 20 * time.Millisecond, AllowDeviceReset: true})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go l.Run(ctx)
	go func() {
		for ctx.Err() == nil {
			if _, gen, ok := l.Profile(); ok {
				l.Submit([]byte{1, 2, 3}, gen)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	waitFor(t, "connect", 3*time.Second, func() bool { return l.Status().State == StateStreaming })
	// Two self-inflicted drops, like a cooler screen settling after a cold boot.
	for i := 0; i < 2; i++ {
		f.mu.Lock()
		f.GoneWrites = 1
		f.mu.Unlock()
		waitFor(t, "drop", 3*time.Second, func() bool { return l.Status().State != StateStreaming })
		waitFor(t, "back", 8*time.Second, func() bool { return l.Status().State == StateStreaming })
	}
	f.mu.Lock()
	r, ri := f.Restarts, f.Reinstalls
	f.mu.Unlock()
	if r != 0 || ri != 0 {
		t.Fatalf("restarted/reinstalled a screen that came back on its own: %d restarts, %d reinstalls", r, ri)
	}
}
