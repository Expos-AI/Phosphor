package sensors

import (
	"context"
	"strings"
	"testing"
)

type panicky struct{}

func (panicky) Name() string                { return "broken" }
func (panicky) Start(context.Context) error { return nil }
func (panicky) Poll() []Reading             { var m map[string]int; m["x"]++; return nil }
func (panicky) Status() string              { return "ok" }

func TestHubSurvivesProviderPanic(t *testing.T) {
	h := NewHub(0, NewFake(), panicky{})
	h.tick() // must not panic
	if _, ok := h.Get("cpu.usage"); !ok {
		t.Fatal("readings from the healthy provider are missing")
	}
	if st := h.Statuses()["broken"]; !strings.HasPrefix(st, "error:") {
		t.Fatalf("broken provider status %q", st)
	}
}

type flaky struct{ fail bool }

func (*flaky) Name() string                { return "flaky" }
func (*flaky) Start(context.Context) error { return nil }
func (*flaky) Status() string              { return "ok" }
func (f *flaky) Poll() []Reading {
	if f.fail {
		panic("boom")
	}
	return nil
}

func TestHubForgetsPanicAfterGoodPoll(t *testing.T) {
	p := &flaky{fail: true}
	h := NewHub(0, p)
	h.tick()
	if st := h.Statuses()["flaky"]; !strings.HasPrefix(st, "error:") {
		t.Fatalf("status after a panic: %q", st)
	}
	p.fail = false
	h.tick()
	if st := h.Statuses()["flaky"]; st != "ok" {
		t.Fatalf("status after a good poll: %q", st)
	}
}
