package panel

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Expos-AI/phosphor/internal/logx"
)

// DeviceRef identifies one present panel.
type DeviceRef struct {
	Path       string // OS device path used to open it ("" if the driver isn't loaded)
	InstanceID string // PnP instance id (USB\VID_87AD&PID_70DB\...)
	Problem    uint32 // Device Manager problem code (0 = working)
	Model      *Model // catalog entry (nil = Thermalright bulk, for tests)
	HIDPath    string // HID interface path, for HID-controlled panels
	BulkPath   string // WinUSB bulk interface path (NZXT image pipe)
}

func (r DeviceRef) driver() Driver {
	if r.Model == nil || r.Model.Driver == nil {
		return trBulk{}
	}
	return r.Model.Driver
}

// repairable reports whether the watchdog may restart or reinstall the USB
// device. That repair exists for Thermalright's controller hangs; other
// brands just get reconnects, so a vendor app holding the device can't
// trigger a restart loop.
func (r DeviceRef) repairable() bool {
	return r.Model == nil || r.Model.Vendor == "Thermalright"
}

func (r DeviceRef) name() string {
	if r.Model == nil {
		return "panel"
	}
	return r.Model.String()
}

// Broken reports whether Windows has the panel but can't use it (the yellow
// warning in Device Manager): the driver failed or never started.
func (r DeviceRef) Broken() bool {
	if r.Problem != 0 {
		return true
	}
	return r.Path == "" && r.HIDPath == ""
}

// Transport is an open connection to a panel.
type Transport interface {
	Write(ep byte, data []byte, timeout time.Duration) (int, error)
	Read(ep byte, n int, timeout time.Duration) ([]byte, error)
	ResetPipes() error
	Close() error
}

// Select limits a backend to one device (vid/pid non-zero), or, with vid 0,
// to every device that isn't opt-in.
func Select(b Backend, vid, pid uint16) Backend {
	return SelectFunc(b, func(m *Model) bool {
		if vid != 0 {
			return m.VID == vid && m.PID == pid
		}
		return !m.OptIn
	})
}

// SelectFunc limits a backend to the models keep accepts. One Link drives
// one screen, so an app driving several gives each Link its own selection.
// keep is called on every Find and may change its answer over time.
func SelectFunc(b Backend, keep func(*Model) bool) Backend { return selectBackend{b, keep} }

type selectBackend struct {
	Backend
	keep func(*Model) bool
}

func (s selectBackend) Find() ([]DeviceRef, error) {
	refs, err := s.Backend.Find()
	out := refs[:0:0]
	for _, r := range refs {
		if r.Model != nil && s.keep(r.Model) {
			out = append(out, r)
		}
	}
	return out, err
}

// FailedPorts passes through to the wrapped backend when it has it.
func (s selectBackend) FailedPorts() ([]DeviceRef, error) {
	if f, ok := s.Backend.(interface{ FailedPorts() ([]DeviceRef, error) }); ok {
		return f.FailedPorts()
	}
	return nil, nil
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

// Stats are the transport numbers shown under Diagnostics.
type Stats struct {
	Sessions      int     `json:"sessions"`      // successful handshakes since start
	FramesSent    uint64  `json:"framesSent"`    // writes that reached the screen
	WriteFailures int     `json:"writeFailures"` // writes that failed or timed out
	Superseded    uint64  `json:"superseded"`    // frames replaced by a newer one before they were sent
	Duplicates    uint64  `json:"duplicates"`    // frames identical to the previous one (not re-sent early)
	LatencyAvgMs  float64 `json:"latencyAvgMs"`  // over the last 256 writes
	LatencyP95Ms  float64 `json:"latencyP95Ms"`
	LatencyMaxMs  float64 `json:"latencyMaxMs"`
	BusyWaits     int     `json:"busyWaits"` // times another program held the screen
	DropOffs      int     `json:"dropOffs"`  // times the screen fell off USB by itself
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
	// Blocked names another program that currently holds the screen (TRCC,
	// NZXT CAM, iCUE), or returns "". While it does, the watchdog waits
	// instead of restarting or reinstalling a device that isn't broken.
	Blocked func() string
	// Suspects names running programs that might hold the screen (RGB
	// suites such as SignalRGB or OpenRGB). Only used to word the message
	// when Windows refuses access.
	Suspects func() string
}

// ErrBusy marks an open that failed because another program holds the device.
var ErrBusy = errors.New("device busy")

// ErrGone marks a transfer that failed because the device dropped off the
// bus by itself. It re-enumerates within seconds, so the right move is to
// wait for it, not to restart or reinstall it (each of those is one more
// disconnect).
var ErrGone = errors.New("device dropped off USB")

// repairBudget keeps the watchdog from hammering a device. Repeated
// restarts and reinstalls in quick succession can push a struggling
// controller into a full lockup ("Port Reset Failed"), so they are spaced
// out and capped.
type repairBudget struct {
	lastRestart time.Time
	reinstalls  []time.Time
	paused      bool
}

const (
	minRestartGap   = 30 * time.Second
	minReinstallGap = 90 * time.Second
	reinstallWindow = 20 * time.Minute
	maxReinstalls   = 3
)

func (b *repairBudget) canRestart(now time.Time) bool {
	return now.Sub(b.lastRestart) >= minRestartGap
}

func (b *repairBudget) canReinstall(now time.Time) bool {
	n := 0
	for _, t := range b.reinstalls {
		if now.Sub(t) < reinstallWindow {
			n++
		}
	}
	last := time.Time{}
	if len(b.reinstalls) > 0 {
		last = b.reinstalls[len(b.reinstalls)-1]
	}
	return n < maxReinstalls && now.Sub(last) >= minReinstallGap
}

func (b *repairBudget) noteReinstall(now time.Time) {
	b.reinstalls = append(b.reinstalls, now)
	if len(b.reinstalls) > 10 {
		b.reinstalls = b.reinstalls[len(b.reinstalls)-10:]
	}
}

// Link owns one panel: it connects, streams the latest frame, and recovers
// from every failure it can without user help.
type Link struct {
	be   Backend
	opts Options

	mu      sync.Mutex
	status  Status
	stats   Stats
	profile *Profile
	gen     uint64 // bumps on every (re)connect so stale frames are dropped
	// The render loop's payload is copied into next (Submit), and the I/O
	// goroutine copies next into cur before writing. Both buffers are reused,
	// so streaming doesn't allocate, and the render side may reuse its own
	// buffer as soon as Submit returns.
	next     []byte
	cur      []byte
	hasNext  bool
	dirty    bool // next holds a frame the I/O goroutine hasn't picked up
	payGen   uint64
	newFrame chan struct{}
	paused   bool
	kick     chan struct{} // drop the session and reconnect
	nudge    chan struct{} // cut a wait short (device arrived); never ends a session
	curDev   string        // instance id of the open session's device
	onConn   func(Profile)
	win      ring // write times and sizes, for FPS/KBps
	lat      [256]time.Duration
	latN     int
}

// ring keeps the last 256 writes without allocating.
type ring struct {
	at   [256]time.Time
	size [256]int
	n    int
}

func (r *ring) add(t time.Time, sz int) {
	i := r.n % len(r.at)
	r.at[i], r.size[i] = t, sz
	r.n++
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
		nudge:    make(chan struct{}, 1),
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

// Submit hands the link an encoded payload built for connection gen. The
// payload is copied, so the caller may reuse its buffer straight away. A
// payload identical to the previous one is not pushed early; the keepalive
// still repeats it at the driver's rate.
func (l *Link) Submit(payload []byte, gen uint64) {
	l.mu.Lock()
	if gen != l.gen {
		l.mu.Unlock()
		return
	}
	if l.hasNext && l.payGen == gen && bytes.Equal(l.next, payload) {
		l.stats.Duplicates++
		l.mu.Unlock()
		return
	}
	if l.dirty {
		l.stats.Superseded++
	}
	l.next = append(l.next[:0], payload...)
	l.hasNext, l.dirty, l.payGen = true, true, gen
	l.mu.Unlock()
	select {
	case l.newFrame <- struct{}{}:
	default:
	}
}

// Nudge cuts the watchdog's current wait short (a USB device arrived, or
// another program may have let go of the screen). A healthy session is left
// alone.
func (l *Link) Nudge() {
	select {
	case l.nudge <- struct{}{}:
	default:
	}
}

// DeviceRemoved tells the link Windows reported a USB device removal. If it
// is the screen being streamed to, the session ends now instead of at the
// next failed write.
func (l *Link) DeviceRemoved(ifacePath string) {
	id := instanceFromInterface(ifacePath)
	l.mu.Lock()
	cur := l.curDev
	l.mu.Unlock()
	if id != "" && cur != "" && strings.EqualFold(id, cur) {
		logx.Info("panel: Windows reports the screen was removed")
		l.Kick()
		return
	}
	l.Nudge()
}

// instanceFromInterface turns a device interface path
// (\\?\USB#VID_87AD&PID_70DB#SERIAL#{guid}) into its instance id
// (USB\VID_87AD&PID_70DB\SERIAL).
func instanceFromInterface(p string) string {
	p = strings.TrimPrefix(strings.TrimPrefix(p, `\\?\`), `\\.\`)
	if i := strings.Index(p, "#{"); i >= 0 {
		p = p[:i]
	}
	if p == "" {
		return ""
	}
	return strings.ToUpper(strings.ReplaceAll(p, "#", `\`))
}

// Stats returns the transport counters.
func (l *Link) Stats() Stats {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := l.stats
	n := min(l.latN, len(l.lat))
	if n == 0 {
		return s
	}
	d := make([]time.Duration, n)
	copy(d, l.lat[:n])
	sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
	var sum time.Duration
	for _, v := range d {
		sum += v
	}
	ms := func(v time.Duration) float64 { return float64(v.Microseconds()) / 1000 }
	s.LatencyAvgMs = ms(sum / time.Duration(n))
	s.LatencyP95Ms = ms(d[min(n-1, n*95/100)])
	s.LatencyMaxMs = ms(d[n-1])
	return s
}

func (l *Link) SetPaused(p bool) {
	l.mu.Lock()
	l.paused = p
	l.mu.Unlock()
	l.Kick()
}

func (l *Link) SetAllowDeviceReset(v bool) { l.mu.Lock(); l.opts.AllowDeviceReset = v; l.mu.Unlock() }

// SetBlocked sets the "another program holds the screen" check.
func (l *Link) SetBlocked(f func() string) { l.mu.Lock(); l.opts.Blocked = f; l.mu.Unlock() }

// SetSuspects sets the "which running programs might hold it" hint.
func (l *Link) SetSuspects(f func() string) { l.mu.Lock(); l.opts.Suspects = f; l.mu.Unlock() }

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
	for i := range min(l.win.n, len(l.win.at)) {
		if l.win.at[i].After(cut) {
			n++
			b += l.win.size[i]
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
	var budget repairBudget
	blockedNoted := ""
	goneInARow := 0
	busyWait := 3 * time.Second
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
			if !l.wait(ctx, 2*time.Second) {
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
			allowReset := l.opts.AllowDeviceReset && ref.repairable()
			l.mu.Unlock()
			// give a freshly plugged/booting device a few seconds to settle
			if allowReset && time.Since(brokenSince) > 4*time.Second && budget.canReinstall(time.Now()) {
				logx.Warn("panel: %s; reinstalling the device", msg)
				l.mu.Lock()
				l.status.Recoveries++
				l.mu.Unlock()
				budget.noteReinstall(time.Now())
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
			backoff = time.Second // it ran fine for a while; start the ladder over
			goneInARow = 0
		}
		if time.Since(started) > 30*time.Second {
			busyWait = 3 * time.Second
		}
		if err == nil { // kicked / paused: reconnect straight away
			backoff = time.Second
			continue
		}
		l.noteError(err)
		logx.Warn("panel: session ended: %v", err)
		l.mu.Lock()
		l.status.Recoveries++
		allowReset := l.opts.AllowDeviceReset && ref.repairable()
		blockedFn := l.opts.Blocked
		suspectsFn := l.opts.Suspects
		l.mu.Unlock()
		l.setState(StateRecovering, ref.InstanceID)

		// Another program holds the screen: repairing the device would only
		// fight it. Wait for it to go away (the app can close it).
		blocker := ""
		if blockedFn != nil {
			blocker = blockedFn()
		}
		if blocker != "" || errors.Is(err, ErrBusy) {
			if blocker == "" && suspectsFn != nil {
				if s := suspectsFn(); s != "" {
					blocker = "another program (maybe " + s + ")"
				}
			}
			if blocker == "" {
				blocker = "another program"
			}
			if blockedNoted != blocker {
				logx.Warn("panel: %s is using the screen; waiting instead of repairing the device", blocker)
				blockedNoted = blocker
			}
			l.noteError(fmt.Errorf("%s is using the screen", blocker))
			l.mu.Lock()
			l.stats.BusyWaits++
			l.mu.Unlock()
			// Back off exponentially (3s up to 30s) so a program that keeps
			// the device open isn't polled every few seconds forever.
			if !l.wait(ctx, busyWait) {
				return
			}
			busyWait = min(busyWait*2, 30*time.Second)
			continue
		}
		blockedNoted = ""

		if errors.Is(err, ErrGone) {
			goneInARow++
			l.mu.Lock()
			l.stats.DropOffs++
			l.mu.Unlock()
			if goneInARow <= 4 {
				logx.Info("panel: the screen dropped off USB by itself; waiting for it to come back")
				if !l.wait(ctx, 4*time.Second) {
					return
				}
				continue
			}
			// It keeps vanishing: fall through to the normal (rate-limited) repairs.
		}

		// Escalation: plain reconnects first; if the panel keeps failing,
		// restart its device node, then reinstall it. Both are spaced out
		// and capped (see repairBudget).
		var fe *failErr
		repeated := errors.As(err, &fe) && fe.attempt >= 2
		now := time.Now()
		if allowReset && (repeated || backoff >= 4*time.Second) {
			repaired := false
			if budget.canRestart(now) {
				budget.lastRestart = now
				logx.Warn("panel: restarting device node %s", ref.InstanceID)
				if rerr := l.be.RestartDevice(ref); rerr != nil {
					logx.Warn("panel: device restart failed: %v", rerr)
				} else {
					repaired = true
				}
			}
			if !repaired && budget.canReinstall(now) {
				budget.noteReinstall(now)
				logx.Warn("panel: reinstalling device %s", ref.InstanceID)
				if rerr := l.be.Reinstall(ref); rerr != nil {
					logx.Warn("panel: reinstall failed: %v", rerr)
				} else {
					repaired = true
				}
			}
			if repaired {
				budget.paused = false
				if !sleepCtx(ctx, 3*time.Second, nil) {
					return
				}
				continue
			}
			if !budget.canReinstall(now) && !budget.paused {
				budget.paused = true
				logx.Warn("panel: the screen keeps failing; device repairs paused for a while so they don't make it worse. If Device Manager shows \"Port Reset Failed\", switch the PSU off for 30 seconds.")
				l.noteError(errors.New("the screen keeps failing; repairs paused. If Device Manager shows \"Port Reset Failed\", switch the PSU off for 30 seconds"))
			}
		}
		if !sleepCtx(ctx, backoff, l.kick) {
			return
		}
		if backoff < 15*time.Second {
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
	drv := ref.driver()
	if se, ok := drv.(sessionEnder); ok {
		defer se.End(t)
	}

	var prof Profile
	for attempt := 1; ; attempt++ {
		prof, err = drv.Handshake(t, ref.Model)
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
	if prof.Vendor == "" && ref.Model != nil {
		prof.Vendor = ref.Model.Vendor
	}
	logx.Info("panel: connected %s via %s", prof, ref.name())

	l.mu.Lock()
	l.gen++
	gen := l.gen
	l.profile = &prof
	l.next, l.cur = l.next[:0], l.cur[:0]
	l.hasNext, l.dirty = false, false
	l.curDev = ref.InstanceID
	l.stats.Sessions++
	cb := l.onConn
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		l.profile = nil
		l.curDev = ""
		l.gen++
		l.mu.Unlock()
	}()
	if cb != nil {
		cb(prof)
	}
	l.setState(StateStreaming, ref.InstanceID)

	ka := l.opts.Keepalive
	if d := drv.Keepalive(); d > 0 {
		ka = d
	}
	keep := time.NewTicker(ka)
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
				if err := drv.Check(t, prof); err != nil {
					return &failErr{1, fmt.Errorf("health check: panel stopped answering: %w", err)}
				}
				logx.Debug("panel: health check ok")
			}
			continue
		case <-l.newFrame:
		case <-keep.C:
		}
		l.mu.Lock()
		ok := l.hasNext && l.payGen == gen
		if ok && l.dirty {
			l.cur = append(l.cur[:0], l.next...)
			l.dirty = false
		}
		payload := l.cur
		l.mu.Unlock()
		if !ok || len(payload) == 0 {
			continue
		}
		if err := l.writeFrame(t, drv, prof, payload); err != nil {
			writeFails++
			l.mu.Lock()
			l.stats.WriteFailures++
			l.mu.Unlock()
			logx.Warn("panel: write failed (%d in a row): %v", writeFails, err)
			if errors.Is(err, ErrGone) {
				// The screen dropped off USB on its own; retrying the stale
				// handle just produces "unrecognised command" errors.
				return fmt.Errorf("write: %w", err)
			}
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

func (l *Link) writeFrame(t Transport, drv Driver, p Profile, payload []byte) error {
	start := time.Now()
	if err := drv.WriteFrame(t, p, payload, l.opts.WriteTimeout); err != nil {
		return err
	}
	now := time.Now()
	l.mu.Lock()
	l.status.FramesSent++
	l.stats.FramesSent++
	l.win.add(now, len(payload))
	l.lat[l.latN%len(l.lat)] = now.Sub(start)
	l.latN++
	l.mu.Unlock()
	return nil
}

// wait sleeps for d, returning early on a kick or a nudge. It reports false
// when ctx is done.
func (l *Link) wait(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
	case <-l.kick:
	case <-l.nudge:
	}
	return true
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
