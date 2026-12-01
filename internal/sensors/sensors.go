// Package sensors collects hardware readings from several providers into one
// keyed snapshot that themes bind to.
package sensors

import (
	"context"
	"sort"
	"sync"
	"time"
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
}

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
	next := map[string]Reading{}
	for _, p := range h.providers {
		for _, r := range p.Poll() {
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
	h.mu.Unlock()
}

var groups = []string{"CPU", "GPU", "Memory", "Storage", "Network", "Fans", "Motherboard", "Other"}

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
	for _, p := range h.providers {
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
