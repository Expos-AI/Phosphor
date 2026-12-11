//go:build windows

package sensors

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestLHMReadingsExpire(t *testing.T) {
	l := NewLHM(func() string { return "" })
	l.store([]Reading{{Key: "cpu.temp", Value: 50}}, time.Millisecond)
	if got := l.Poll(); len(got) != 1 {
		t.Fatalf("fresh readings: %v", got)
	}
	l.mu.Lock()
	l.status = "ok"
	l.lastAt = time.Now().Add(-staleAfter - time.Second)
	l.mu.Unlock()
	if st := l.Status(); st == "ok" || !strings.HasPrefix(st, "starting") {
		t.Fatalf("status with stale readings: %q", st)
	}
	if got := l.Poll(); got != nil {
		t.Fatalf("stale readings were returned: %v", got)
	}
}

func TestLHMPollTakesLateAnswer(t *testing.T) {
	l := NewLHM(func() string { return "" })
	l.mu.Lock()
	l.ready = true
	l.mu.Unlock()
	go func() {
		<-l.reqs
		time.Sleep(50 * time.Millisecond)
		l.store([]Reading{{Key: "cpu.temp", Value: 61}}, 50*time.Millisecond)
	}()
	start := time.Now()
	got := l.Poll()
	if len(got) != 1 || got[0].Value != 61 {
		t.Fatalf("readings %v", got)
	}
	if time.Since(start) > time.Second {
		t.Fatal("Poll didn't return when the answer arrived")
	}
	// A slow sidecar is not waited for, but still asked.
	l.store(got, 2*time.Second)
	start = time.Now()
	l.Poll()
	if time.Since(start) > 500*time.Millisecond {
		t.Fatal("Poll waited for a sidecar known to be slow")
	}
	select {
	case <-l.reqs:
	default:
		t.Fatal("no request was left for the sidecar")
	}
}

// A restart asked for before the sidecar starts must not restart it again;
// one asked for after the supervisor looked must stop it from starting.
func TestLHMStaleRestartIgnored(t *testing.T) {
	l := NewLHM(func() string { return "" })
	l.Restart()
	wake, _ := l.state()
	select {
	case <-wake:
		t.Fatal("a restart from before is still pending")
	default:
	}
	l.Restart()
	select {
	case <-wake:
	default:
		t.Fatal("a restart didn't wake the supervisor")
	}
	if err := l.runOnce(context.Background(), wake, `C:\nowhere\x.dll`, "unused"); err != errKicked {
		t.Fatalf("runOnce after a restart: %v", err)
	}
}

func TestLHMPauseWaitsForSidecar(t *testing.T) {
	l := NewLHM(func() string { return "" })
	l.SetPaused(true) // nothing runs: returns at once
	l.SetPaused(false)
	exited := make(chan struct{})
	l.mu.Lock()
	l.exited = exited
	l.mu.Unlock()
	go func() { time.Sleep(100 * time.Millisecond); close(exited) }()
	start := time.Now()
	l.SetPaused(true)
	if d := time.Since(start); d < 80*time.Millisecond || d > 5*time.Second {
		t.Fatalf("SetPaused(true) returned after %v", d)
	}
	wake, paused := l.state()
	if !paused {
		t.Fatal("not paused")
	}
	if err := l.runOnce(context.Background(), wake, `C:\nowhere\x.dll`, "unused"); err != errKicked {
		t.Fatalf("runOnce while paused: %v", err)
	}
}
