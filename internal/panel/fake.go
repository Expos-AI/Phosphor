package panel

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Fake is an in-memory panel used for development and tests. It answers the
// handshake as a FW360 Ultra (PM 6) and can be told to misbehave.
type Fake struct {
	mu          sync.Mutex
	Present     bool
	PM, SUB     byte
	FailWrites  int // fail this many upcoming writes
	GoneWrites  int // fail this many upcoming writes as "dropped off USB"
	HangUntil   time.Time
	LastPayload []byte
	Frames      int
	Restarts    int
	Reinstalls  int
	Opens       int
	Problem     uint32 // simulate a Device Manager error until reinstalled
	VetoRestart bool   // simulate CM_Disable_DevNode being refused
}

func NewFake() *Fake { return &Fake{Present: true, PM: 6} }

func (f *Fake) Find() ([]DeviceRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.Present || time.Now().Before(f.HangUntil) {
		return nil, nil
	}
	if f.Problem != 0 {
		return []DeviceRef{{InstanceID: `USB\VID_87AD&PID_70DB\FAKE0001`, Problem: f.Problem}}, nil
	}
	return []DeviceRef{{Path: "fake", InstanceID: `USB\VID_87AD&PID_70DB\FAKE0001`, Model: Lookup(0x87AD, 0x70DB)}}, nil
}

func (f *Fake) Open(DeviceRef) (Transport, error) {
	f.mu.Lock()
	f.Opens++
	f.mu.Unlock()
	return &fakeT{f: f}, nil
}

func (f *Fake) Reinstall(DeviceRef) error {
	f.mu.Lock()
	f.Reinstalls++
	f.Problem = 0
	f.VetoRestart = false
	f.FailWrites = 0
	f.mu.Unlock()
	return nil
}

func (f *Fake) RestartDevice(DeviceRef) error {
	f.mu.Lock()
	if f.VetoRestart {
		f.mu.Unlock()
		return errors.New("CM_Disable_DevNode = CR 23 (removal vetoed)")
	}
	f.Restarts++
	f.FailWrites = 0
	f.mu.Unlock()
	return nil
}

func (f *Fake) Rescan() error { return nil }

// SetFailWrites makes the next n writes fail (for demos and tests).
func (f *Fake) SetFailWrites(n int) { f.mu.Lock(); f.FailWrites = n; f.mu.Unlock() }

// SetVetoRestart makes device restarts fail until a reinstall.
func (f *Fake) SetVetoRestart(v bool) { f.mu.Lock(); f.VetoRestart = v; f.mu.Unlock() }

// Snapshot returns the last payload received and the frame count.
func (f *Fake) Snapshot() ([]byte, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.LastPayload, f.Frames
}

type fakeT struct {
	f       *Fake
	pending []byte
	need    int
	hello   bool
}

func (t *fakeT) Write(ep byte, data []byte, _ time.Duration) (int, error) {
	t.f.mu.Lock()
	defer t.f.mu.Unlock()
	if t.f.GoneWrites > 0 {
		t.f.GoneWrites--
		return 0, fmt.Errorf("simulated: device not functioning (%w)", ErrGone)
	}
	if t.f.FailWrites > 0 {
		t.f.FailWrites--
		return 0, errors.New("simulated I/O error")
	}
	if len(data) == 64 && data[0] == 0x12 && data[4] == 0 && t.need == 0 {
		t.hello = true
		return 64, nil
	}
	if t.need == 0 && len(data) >= 64 && data[0] == 0x12 {
		t.need = 64 + int(binary.LittleEndian.Uint32(data[60:]))
		t.pending = t.pending[:0]
	}
	t.pending = append(t.pending, data...)
	if t.need > 0 && len(t.pending) >= t.need {
		t.f.LastPayload = append([]byte(nil), t.pending[64:t.need]...)
		t.f.Frames++
		t.need = 0
	}
	return len(data), nil
}

func (t *fakeT) Read(ep byte, n int, _ time.Duration) ([]byte, error) {
	t.f.mu.Lock()
	defer t.f.mu.Unlock()
	if !t.hello {
		return nil, errors.New("no request")
	}
	t.hello = false
	r := make([]byte, n)
	r[24], r[36] = t.f.PM, t.f.SUB
	return r, nil
}

func (t *fakeT) ResetPipes() error { return nil }
func (t *fakeT) Close() error      { return nil }
