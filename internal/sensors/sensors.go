// Package sensors collects hardware readings from several providers into one
// keyed snapshot that themes bind to.
package sensors

import (
	"context"
	"fmt"
	"runtime/debug"
	"sort"
	"sync"
	"time"

	"github.com/Expos-AI/phosphor/internal/logx"
)

// Reading is one sensor value.
type Reading struct {
	Key   string  `json:"key"`
	Label string  `json:"label"`
	Group string  `json:"group"`
	Unit  string  `json:"unit"`
	Value float64 `json:"value"`
}

// Provider is polled once per Hub tick.
type Provider interface {
	Name() string
	Start(ctx context.Context) error
	Poll() []Reading
	Status() string
}

// Hub merges providers. Later providers override earlier ones on the same key,
// so "friendly" keys from LibreHardwareMonitor win over coarser built-ins.
type Hub struct {
	providers []Provider
	mu        sync.RWMutex
	snap      map[string]Reading
	order     []string
	interval  time.Duration
	panics    map[string]string // provider -> last panic, shown as its status until a poll succeeds
	logged    map[string]string // provider -> last panic written to the log
	version   uint64            // bumps on every tick
}

// Version changes whenever a new snapshot is published, so callers can tell
// whether anything could have changed since they last looked.
func (h *Hub) Version() uint64 { h.mu.RLock(); defer h.mu.RUnlock(); return h.version }

func NewHub(interval time.Duration, ps ...Provider) *Hub {
	return &Hub{providers: ps, snap: map[string]Reading{}, interval: interval}
}

func (h *Hub) Run(ctx context.Context) {
	for _, p := range h.providers {
		_ = p.Start(ctx)
	}
	t := time.NewTicker(h.interval)
	defer t.Stop()
	for {
		h.tick()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (h *Hub) tick() {
	next := make(map[string]Reading, len(h.snap))
	for _, p := range h.providers {
		for _, r := range h.poll(p) {
			next[r.Key] = r
		}
	}
	keys := make([]string, 0, len(next))
	for k := range next {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := next[keys[i]], next[keys[j]]
		if a.Group != b.Group {
			return groupRank(a.Group) < groupRank(b.Group)
		}
		return a.Key < b.Key
	})
	h.mu.Lock()
	h.snap, h.order = next, keys
	h.version++
	h.mu.Unlock()
}

// poll calls one provider, containing a panic so a bug in one sensor source
// can't take down the app (and the screen with it).
func (h *Hub) poll(p Provider) (out []Reading) {
	defer func() {
		if r := recover(); r != nil {
			msg := fmt.Sprint(r)
			h.mu.Lock()
			if h.panics == nil {
				h.panics, h.logged = map[string]string{}, map[string]string{}
			}
			h.panics[p.Name()] = msg
			// Logged once per distinct panic, not on every tick, even when
			// good polls in between clear the status.
			first := h.logged[p.Name()] != msg
			h.logged[p.Name()] = msg
			h.mu.Unlock()
			if first {
				logx.Error("sensors: %s crashed and was skipped: %s\n%s", p.Name(), msg, debug.Stack())
			}
			out = nil
		}
	}()
	out = p.Poll()
	// It works again: stop reporting the old panic as its status.
	h.mu.RLock()
	failed := h.panics[p.Name()] != ""
	h.mu.RUnlock()
	if failed {
		h.mu.Lock()
		delete(h.panics, p.Name())
		h.mu.Unlock()
	}
	return out
}

var groups = []string{"CPU", "GPU", "Memory", "Storage", "Network", "Fans", "Motherboard", "Other", "Weather"}

func groupRank(g string) int {
	for i, x := range groups {
		if x == g {
			return i
		}
	}
	return len(groups)
}

// Get returns a reading by key.
func (h *Hub) Get(key string) (Reading, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	r, ok := h.snap[key]
	return r, ok
}

// All returns every reading in display order.
func (h *Hub) All() []Reading {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]Reading, 0, len(h.order))
	for _, k := range h.order {
		out = append(out, h.snap[k])
	}
	return out
}

// Statuses reports each provider's health line.
func (h *Hub) Statuses() map[string]string {
	m := map[string]string{}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, p := range h.providers {
		if e := h.panics[p.Name()]; e != "" {
			m[p.Name()] = "error: " + e
			continue
		}
		m[p.Name()] = p.Status()
	}
	return m
}

// rate turns a monotonically increasing counter into a per-second rate.
type rate struct {
	last  float64
	at    time.Time
	valid bool
}

func (r *rate) update(v float64) float64 {
	now := time.Now()
	defer func() { r.last, r.at, r.valid = v, now, true }()
	if !r.valid || v < r.last {
		return 0
	}
	dt := now.Sub(r.at).Seconds()
	if dt <= 0 {
		return 0
	}
	return (v - r.last) / dt
}
