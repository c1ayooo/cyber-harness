package jev

// The private evidence projection budget (4zrcin ticket 34-16). One knob
// covers the entry gate, the in-takeover re-projections, the evidence-cache
// bound and the learning gate: a deployment whose system prompt and task book
// alone exceed the upstream 32 KiB default (4zrcin's dispatch brief does) can
// raise it explicitly. The default stays upstream's 32 KiB; the ceiling is the
// JEV provider's own request limit, beyond which a judgment cannot succeed.

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/chainreactors/cyber/agent"
	"github.com/chainreactors/cyber/agent/hooks"
	"github.com/chainreactors/cyber/agent/provider"
	aop "github.com/chainreactors/cyber/aop"
)

func TestProjectionBudgetDefaultsToUpstream(t *testing.T) {
	e := New(Config{})
	if got := e.projectionBytes(); got != 32<<10 {
		t.Fatalf("default projection budget = %d, want upstream's 32 KiB", got)
	}
	if got := defaults(Config{}).ProjectionBytes; got != 32<<10 {
		t.Fatalf("defaulted config projection_bytes = %d, want 32768 visible in the section", got)
	}
}

func TestProjectionBudgetIsConfigurable(t *testing.T) {
	e := New(Config{ProjectionBytes: 48 << 10})
	if got := e.projectionBytes(); got != 48<<10 {
		t.Fatalf("configured projection budget = %d, want 49152", got)
	}
}

func TestProjectionBudgetValidation(t *testing.T) {
	for _, test := range []struct {
		name  string
		value int
		ok    bool
	}{
		{"unset keeps the default", 0, true},
		{"raised", 48 << 10, true},
		{"provider ceiling", 64 << 10, true},
		{"negative", -1, false},
		{"beyond the provider limit", 64<<10 + 1, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := Config{ProjectionBytes: test.value}.validate()
			if (err == nil) != test.ok {
				t.Fatalf("validate(%d) = %v, want ok=%v", test.value, err, test.ok)
			}
		})
	}
}

// TestProjectionBudgetLetsPlatformSizedConstraintsEngage is the ticket's
// behavior: constraints (system prompt plus the unnamed user task book) are
// never evicted, so when they alone exceed the budget the gate silently
// disengages JEV — no event, no judgment, nothing to observe. Raised to fit
// them, the same turn engages and emits its boundary event.
func TestProjectionBudgetLetsPlatformSizedConstraintsEngage(t *testing.T) {
	for _, test := range []struct {
		name    string
		budget  int
		engages bool
		system  string
	}{
		{name: "upstream default", budget: 0},
		{name: "raised for the platform", budget: 48 << 10, engages: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := fakeJEV(t, func(inferenceRequest) map[string]inferenceAnswer { return map[string]inferenceAnswer{} })
			e, cfg, _ := testInstallation(t, Config{Mode: "auto", Learning: "frozen", ProjectionBytes: test.budget}, client)
			// ~40 KiB of constraints: over 32 KiB, under 48 KiB.
			cfg.SystemPrompt = strings.Repeat("x", 40<<10)
			cfg.Provider = testProvider(func(context.Context, *provider.ChatCompletionRequest) (*provider.ChatCompletionResponse, error) {
				t.Error("beforeModel must not call the main model")
				return reply(provider.TextMessage("assistant", "unexpected")), nil
			})
			var mu sync.Mutex
			var reasons []string
			sub := e.stream.Observe(func(event *aop.Event) {
				packed := event.GetExtension()
				if packed == nil || !packed.MessageIs(&RuntimeEvent{}) {
					return
				}
				var runtime RuntimeEvent
				if err := packed.UnmarshalTo(&runtime); err != nil {
					t.Error(err)
					return
				}
				if boundary := runtime.GetBoundary(); boundary != nil {
					mu.Lock()
					reasons = append(reasons, boundary.GetReason())
					mu.Unlock()
				}
			})
			defer func() {
				if err := sub.Close(context.Background()); err != nil {
					t.Error(err)
				}
			}()
			ev := hooks.ContextEvent{SessionID: "platform-brief", TurnID: "turn-1", Messages: []*aop.Message{provider.TextMessage("user", "Follow the supplied task book.")}}
			ctx := agent.ContextWithToolAgentConfig(t.Context(), cfg)
			first, err := e.beforeModel(ctx, ev)
			if err != nil || first != nil {
				t.Fatalf("beforeModel = %v, %v; want no injected messages", first, err)
			}
			mu.Lock()
			got := append([]string(nil), reasons...)
			mu.Unlock()
			if test.engages {
				if len(got) != 1 || got[0] != "no_reflex" {
					t.Fatalf("boundary events = %v, want one no_reflex: the raised budget did not admit the turn", got)
				}
				return
			}
			if len(got) != 0 {
				t.Fatalf("boundary events = %v, want none: the default budget must skip silently", got)
			}
		})
	}
}
