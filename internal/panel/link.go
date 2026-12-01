package panel

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Expos-AI/phosphor/internal/logx"
)

// DeviceRef identifies one present panel.
type DeviceRef struct {
	Path       string // OS device path used to open it ("" if the driver isn't loaded)
	InstanceID string // PnP instance id (USB\VID_87AD&PID_70DB\...)
	Problem    uint32 // Device Manager problem code (0 = working)
}

// Broken reports whether Windows has the panel but can't use it (the yellow
// warning in Device Manager): the driver failed or never started.
func (r DeviceRef) Broken() bool { return r.Problem != 0 || r.Path == "" }

// Transport is an open connection to a panel.
type Transport interface {
	Write(ep byte, data []byte, timeout time.Duration) (int, error)
	Read(ep byte, n int, timeout time.Duration) ([]byte, error)
	ResetPipes() error
	Close() error
}

// Backend finds, opens and (if allowed) power-cycles panels.
type Backend interface {
	Find() ([]DeviceRef, error)
	Open(ref DeviceRef) (Transport, error)
	// RestartDevice disables and re-enables the device node. Needs admin.
	RestartDevice(ref DeviceRef) error
	// Reinstall removes the device and rescans for hardware, exactly like
	// "Uninstall device" + "Scan for hardware changes" in Device Manager.
	// Needs admin.
	Reinstall(ref DeviceRef) error
	// Rescan asks the OS to re-enumerate USB (recovers "Code 43" ports).
	Rescan() error
}

type State string

const (
	StateSearching  State = "searching"  // no panel present
	StateConnecting State = "connecting" // opening + handshake
	StateStreaming  State = "streaming"  // frames flowing
	StateRecovering State = "recovering" // watchdog is fixing a fault
	StatePaused     State = "paused"
)

// Status is a snapshot for the UI.
type Status struct {
	State       State     `json:"state"`
	Profile     *Profile  `json:"profile,omitempty"`
	ProfileText string    `json:"profileText"`
	Device      string    `json:"device"`
	FramesSent  uint64    `json:"framesSent"`
	FPS         float64   `json:"fps"`
	KBps        float64   `json:"kbps"`
	Recoveries  int       `json:"recoveries"`
	LastError   string    `json:"lastError"`
	LastErrorAt time.Time `json:"lastErrorAt"`
	Since       time.Time `json:"since"`
	Uptime      string    `json:"uptime"`
}

// Options tune the watchdog.
type Options struct {
	Keepalive        time.Duration // resend the last frame at least this often
	WriteTimeout     time.Duration
	AllowDeviceReset bool // escalate to disabling/enabling the device node
	// HealthInterval re-sends the handshake while streaming. A panel whose
	// controller rebooted to its logo without dropping off USB stops
	// answering it, which turns a silent "stuck on the logo" into a fault the
	// watchdog can fix. 0 disables.
	HealthInterval time.Duration
}

// Link owns one panel: it connects, streams the latest frame, and recovers
// from every failure it can without user help.
type Link struct {
	be   Backend
	opts Options

	mu       sync.Mutex
	status   Status
	profile  *Profile
	gen      uint64 // bumps on every (re)connect so stale frames are dropped
	payload  []byte
	payGen   uint64
	newFrame chan struct{}
	paused   bool
	kick     chan struct{}
	onConn   func(Profile)
	fpsWin   []time.Time
	bytesWin []int
}

func NewLink(be Backend, opts Options) *Link {
	if opts.Keepalive == 0 {
		opts.Keepalive = 150 * time.Millisecond
	}
	if opts.WriteTimeout == 0 {
		opts.WriteTimeout = 2 * time.Second
	}
	return &Link{
		be: be, opts: opts,
		newFrame: make(chan struct{}, 1),
		kick:     make(chan struct{}, 1),
		status:   Status{State: StateSearching, Since: time.Now()},
	}
}

// OnConnect registers a callback fired (from the link goroutine) after every
// successful handshake.
func (l *Link) OnConnect(f func(Profile)) { l.mu.Lock(); l.onConn = f; l.mu.Unlock() }

// Profile returns the connected panel's profile and the connection generation.
func (l *Link) Profile() (Profile, uint64, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.profile == nil {
		return Profile{}, l.gen, false
	}
	return *l.profile, l.gen, true
}

// Submit hands the link an encoded payload built for connection gen.
func (l *Link) Submit(payload []byte, gen uint64) {
	l.mu.Lock()
	if gen != l.gen {
		l.mu.Unlock()
		return
	}
	l.payload, l.payGen = payload, gen
	l.mu.Unlock()
	select {
	case l.newFrame <- struct{}{}:
	default:
	}
}

func (l *Link) SetPaused(p bool) {
	l.mu.Lock()
	l.paused = p
	l.mu.Unlock()
	l.Kick()
}

func (l *Link) SetAllowDeviceReset(v bool) { l.mu.Lock(); l.opts.AllowDeviceReset = v; l.mu.Unlock() }

func (l *Link) SetHealthInterval(d time.Duration) {
	l.mu.Lock()
	l.opts.HealthInterval = d
	l.mu.Unlock()
}

func (l *Link) healthInterval() time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.opts.HealthInterval
}

// Kick makes the link drop its connection and reconnect immediately.
func (l *Link) Kick() {
	select {
	case l.kick <- struct{}{}:
	default:
	}
}

func (l *Link) Status() Status {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := l.status
	if l.profile != nil {
		p := *l.profile
		s.Profile = &p
		s.ProfileText = p.String()
	}
	now := time.Now()
	cut := now.Add(-2 * time.Second)
	n, b := 0, 0
	for i, t := range l.fpsWin {
		if t.After(cut) {
			n++
			b += l.bytesWin[i]
		}
	}
	s.FPS = float64(n) / 2
	s.KBps = float64(b) / 2048
	s.Uptime = now.Sub(s.Since).Truncate(time.Second).String()
	return s
}

func (l *Link) setState(st State, dev string) {
	l.mu.Lock()
	if l.status.State != st {
		l.status.Since = time.Now()
		logx.Info("panel: %s -> %s %s", l.status.State, st, dev)
	}
	l.status.State = st
	if dev != "" || st == StateSearching {
		l.status.Device = dev
	}
	l.mu.Unlock()
}

func (l *Link) noteError(err error) {
	l.mu.Lock()
	l.status.LastError = err.Error()
	l.status.LastErrorAt = time.Now()
	l.mu.Unlock()
}

func (l *Link) isPaused() bool { l.mu.Lock(); defer l.mu.Unlock(); return l.paused }

// Run blocks until ctx is cancelled.
func (l *Link) Run(ctx context.Context) {
	backoff := time.Second
	failures := 0
	var brokenSince time.Time
	restartsInARow := 0
	for ctx.Err() == nil {
		if l.isPaused() {
			l.setState(StatePaused, "")
			if !sleepCtx(ctx, 500*time.Millisecond, l.kick) {
				return
			}
			continue
		}
		refs, err := l.be.Find()
		if err != nil || len(refs) == 0 {
			if err != nil {
				logx.Debug("panel: enumerate: %v", err)
			}
			l.setState(StateSearching, "")
			failures++
			// A port stuck in "Code 43" never shows the panel's VID/PID;
			// a USB rescan is the only software fix, so try it now and then.
			if failures%15 == 5 {
				logx.Info("panel: not found for a while, asking Windows to rescan USB")
				_ = l.be.Rescan()
			}
			if !sleepCtx(ctx, 2*time.Second, l.kick) {
				return
			}
			continue
		}
		ref := refs[0]
		for _, r := range refs { // prefer a working one if Windows lists several
			if !r.Broken() {
				ref = r
				break
			}
		}

		// Windows sees the panel but its driver failed (yellow warning in
		// Device Manager). Opening it can't work; repair it the way you would
		// by hand: uninstall the device and scan for hardware changes.
		if ref.Broken() {
			if brokenSince.IsZero() {
				brokenSince = time.Now()
			}
			msg := "Windows has the panel but its driver isn't running"
			if ref.Problem != 0 {
				msg = fmt.Sprintf("Device Manager reports a problem with the panel (code %d)", ref.Problem)
			}
			l.noteError(errors.New(msg))
			l.setState(StateRecovering, ref.InstanceID)
			l.mu.Lock()
			allowReset := l.opts.AllowDeviceReset
			l.mu.Unlock()
			// give a freshly plugged/booting device a few seconds to settle
			if allowReset && time.Since(brokenSince) > 4*time.Second {
				logx.Warn("panel: %s; reinstalling the device", msg)
				l.mu.Lock()
				l.status.Recoveries++
				l.mu.Unlock()
				if rerr := l.be.Reinstall(ref); rerr != nil {
					logx.Warn("panel: reinstall failed: %v", rerr)
				} else {
					logx.Info("panel: device reinstalled, waiting for Windows to bring it back")
				}
				brokenSince = time.Time{}
				if !sleepCtx(ctx, backoff+3*time.Second, l.kick) {
					return
				}
				if backoff < 30*time.Second {
					backoff *= 2
				}
				continue
			}
			if !allowReset {
				logx.Debug("panel: %s (automatic repair is off)", msg)
			}
			if !sleepCtx(ctx, 2*time.Second, l.kick) {
				return
			}
			continue
		}
		brokenSince = time.Time{}

		started := time.Now()
		err = l.session(ctx, ref)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) > 2*time.Minute {
			restartsInARow = 0
		}
		if err == nil { // kicked / paused: reconnect straight away
			backoff = time.Second
			restartsInARow = 0
			continue
		}
		l.noteError(err)
		logx.Warn("panel: session ended: %v", err)
		l.mu.Lock()
		l.status.Recoveries++
		allowReset := l.opts.AllowDeviceReset
		l.mu.Unlock()
		l.setState(StateRecovering, ref.InstanceID)

		// Escalation: a plain reconnect first; if the panel keeps failing,
		// power-cycle its device node, which clears the controller hangs
		// that otherwise needed "uninstall device + scan for changes".
		var fe *failErr
		repeated := errors.As(err, &fe) && fe.attempt >= 2
		if allowReset && (repeated || backoff >= 4*time.Second) {
			// First a restart (disable + enable); if that's refused or
			// didn't help, a full reinstall (uninstall + rescan).
			var rerr error
			if restartsInARow < 2 {
				logx.Warn("panel: restarting device node %s", ref.InstanceID)
				rerr = l.be.RestartDevice(ref)
				if rerr != nil {
					logx.Warn("panel: device restart failed: %v; reinstalling instead", rerr)
				}
			}
			if restartsInARow >= 2 || rerr != nil {
				logx.Warn("panel: reinstalling device %s", ref.InstanceID)
				rerr = l.be.Reinstall(ref)
				if rerr != nil {
					logx.Warn("panel: reinstall failed: %v", rerr)
				}
				restartsInARow = 0
			} else {
				restartsInARow++
			}
			if rerr == nil {
				backoff = time.Second
				if !sleepCtx(ctx, 3*time.Second, nil) {
					return
				}
				continue
			}
		}
		if !sleepCtx(ctx, backoff, l.kick) {
			return
		}
		if backoff < 10*time.Second {
			backoff *= 2
		}
	}
}

type failErr struct {
	attempt int
	err     error
}

func (f *failErr) Error() string { return f.err.Error() }
func (f *failErr) Unwrap() error { return f.err }

// session opens the panel, handshakes, and streams until something breaks.
// It returns nil only when asked to reconnect (kick) or pause.
func (l *Link) session(ctx context.Context, ref DeviceRef) error {
	l.setState(StateConnecting, ref.InstanceID)
	t, err := l.be.Open(ref)
	if err != nil {
		return &failErr{2, fmt.Errorf("open: %w", err)}
	}
	defer t.Close()

	var prof Profile
	for attempt := 1; ; attempt++ {
		prof, err = handshake(t)
		if err == nil {
			break
		}
		logx.Warn("panel: handshake attempt %d: %v", attempt, err)
		if attempt == 3 {
			return &failErr{attempt, fmt.Errorf("handshake: %w", err)}
		}
		_ = t.ResetPipes()
		time.Sleep(300 * time.Millisecond)
	}
	logx.Info("panel: connected %s", prof)

	l.mu.Lock()
	l.gen++
	gen := l.gen
	l.profile = &prof
	l.payload = nil
	cb := l.onConn
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		l.profile = nil
		l.gen++
		l.mu.Unlock()
	}()
	if cb != nil {
		cb(prof)
	}
	l.setState(StateStreaming, ref.InstanceID)

	keep := time.NewTicker(l.opts.Keepalive)
	defer keep.Stop()
	present := time.NewTicker(3 * time.Second)
	defer present.Stop()
	lastHealth := time.Now()
	writeFails := 0
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-l.kick:
			logx.Info("panel: reconnect requested")
			return nil
		case <-present.C:
			if l.isPaused() {
				return nil
			}
			if hi := l.healthInterval(); hi > 0 && time.Since(lastHealth) >= hi {
				lastHealth = time.Now()
				p2, err := handshake(t)
				if err != nil {
					return &failErr{1, fmt.Errorf("health check: panel stopped answering: %w", err)}
				}
				if p2.PM != prof.PM || p2.SUB != prof.SUB {
					logx.Warn("panel: identity changed (%s -> %s), reconnecting", prof, p2)
					return nil
				}
				logx.Debug("panel: health check ok")
			}
			continue
		case <-l.newFrame:
		case <-keep.C:
		}
		l.mu.Lock()
		payload := l.payload
		ok := l.payGen == gen
		l.mu.Unlock()
		if !ok || payload == nil {
			continue
		}
		if err := l.writeFrame(t, prof, payload); err != nil {
			writeFails++
			logx.Warn("panel: write failed (%d in a row): %v", writeFails, err)
			if writeFails == 1 {
				// One soft retry after clearing the pipe's halt/stall state.
				_ = t.ResetPipes()
				continue
			}
			return &failErr{writeFails, fmt.Errorf("write: %w", err)}
		}
		writeFails = 0
	}
}

func handshake(t Transport) (Profile, error) {
	if _, err := t.Write(EPOut, HandshakeRequest(), time.Second); err != nil {
		return Profile{}, err
	}
	resp, err := t.Read(EPIn, HandshakeReadSize, time.Second)
	if err != nil {
		return Profile{}, err
	}
	return ParseHandshake(resp)
}

func (l *Link) writeFrame(t Transport, p Profile, payload []byte) error {
	frame := append(FrameHeader(p, len(payload)), payload...)
	for off := 0; off < len(frame); off += WriteChunkSize {
		end := off + WriteChunkSize
		if end > len(frame) {
			end = len(frame)
		}
		n, err := t.Write(EPOut, frame[off:end], l.opts.WriteTimeout)
		if err != nil {
			return err
		}
		if n < end-off {
			return fmt.Errorf("short write at %d: %d of %d bytes", off, n, end-off)
		}
	}
	if len(frame)%512 == 0 {
		if _, err := t.Write(EPOut, nil, l.opts.WriteTimeout); err != nil {
			return err
		}
	}
	now := time.Now()
	l.mu.Lock()
	l.status.FramesSent++
	l.fpsWin = append(l.fpsWin, now)
	l.bytesWin = append(l.bytesWin, len(frame))
	if len(l.fpsWin) > 256 {
		l.fpsWin = l.fpsWin[128:]
		l.bytesWin = l.bytesWin[128:]
	}
	l.mu.Unlock()
	return nil
}

func sleepCtx(ctx context.Context, d time.Duration, wake <-chan struct{}) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
	case <-wake:
	}
	return true
}
