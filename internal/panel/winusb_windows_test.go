//go:build windows

package panel

import (
	"errors"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestWinUSBPipeRemap(t *testing.T) {
	tr := &winusbTransport{outs: []byte{0x09}, ins: []byte{0x81}}
	cases := []struct{ ask, want byte }{
		{0x01, 0x09}, // Trofeo Vision 9.16: the documented OUT pipe is missing
		{0x09, 0x09},
		{0x81, 0x81},
		{0x82, 0x81},
	}
	for _, c := range cases {
		if got := tr.pipe(c.ask); got != c.want {
			t.Errorf("pipe(0x%02x) = 0x%02x, want 0x%02x", c.ask, got, c.want)
		}
	}
	unknown := &winusbTransport{}
	if got := unknown.pipe(0x01); got != 0x01 {
		t.Errorf("without pipe info, pipe(0x01) = 0x%02x, want it unchanged", got)
	}
}

func TestBoundedGivesUpAndDoesNotPileUp(t *testing.T) {
	release := make(chan struct{})
	calls := 0
	stall := func() error { calls++; <-release; return nil }
	start := time.Now()
	if err := bounded("test call", 50*time.Millisecond, stall); err == nil || time.Since(start) > time.Second {
		t.Fatalf("err %v after %v; want a timeout after 50 ms", err, time.Since(start))
	}
	// Still stuck in "Windows": a retry must not start a second one.
	if err := bounded("test call", 50*time.Millisecond, stall); err == nil || !strings.Contains(err.Error(), "previous attempt") {
		t.Fatalf("retry while stuck: %v", err)
	}
	close(release)
	deadline := time.Now().Add(time.Second)
	for {
		err := bounded("test call", 50*time.Millisecond, func() error { return nil })
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("still refused after the stuck call returned: %v", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if calls != 1 {
		t.Fatalf("stalled call started %d times, want 1", calls)
	}
}

func TestOpenErrorsThatMeanGone(t *testing.T) {
	for _, e := range []error{windows.ERROR_FILE_NOT_FOUND, windows.ERROR_GEN_FAILURE, windows.ERROR_DEVICE_NOT_CONNECTED, windows.ERROR_NO_SUCH_DEVICE} {
		if err := wrapGoneOpen("CreateFile", e); !errors.Is(err, ErrGone) || !errors.Is(err, e) {
			t.Errorf("%v: not tagged as gone, or the cause was lost: %v", e, err)
		}
	}
	if err := wrapGoneOpen("CreateFile", windows.ERROR_INVALID_PARAMETER); errors.Is(err, ErrGone) {
		t.Errorf("an unrelated error was tagged as gone: %v", err)
	}
}
