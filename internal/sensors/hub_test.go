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
