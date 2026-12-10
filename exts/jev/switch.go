package jev

// The JEV runtime switch (the JEV takeover live switch, 4zrcin ticket 34-08):
// mode (off/auto) gates takeover and background learning, learning (auto/
// frozen) gates declaration and compilation only. The knobs are seeded from
// the section at construction and reinstalled at runtime by SetSwitch — the
// reload path's settings entry, so flipping them never rebuilds the profile.

import (
	"context"
	"fmt"
	"sync"

	"github.com/chainreactors/cyber/agent/hooks"
	aop "github.com/chainreactors/cyber/aop"
)

type runtimeKnobs struct {
	mu       sync.Mutex
	mode     string
	learning string
}

func newRuntime(config Config) runtimeKnobs {
	config = defaults(config)
	return runtimeKnobs{mode: config.Mode, learning: config.Learning}
}

// knobsNow snapshots both switches. SetSwitch writes them from the live
// switch, so a read that copied the fields while the switch wrote them could
// run one turn on a torn judgment.
func (e *Extension) knobsNow() (string, string) {
	e.runtime.mu.Lock()
	defer e.runtime.mu.Unlock()
	return e.runtime.mode, e.runtime.learning
}

// Switch reports the live switches; SetSwitch is the write side.
func (e *Extension) Switch() (string, string) { return e.knobsNow() }

// SetSwitch validates and reinstalls both switches at once. A takeover that
// already crossed its boundary keeps its turn (it was judged under the mode
// that admitted it); the next turn sees the new mode at once. Freezing
// learning stops queued work at its next gate; published Claims stay.
func (e *Extension) SetSwitch(mode, learning string) error {
	if mode != "off" && mode != "auto" {
		return fmt.Errorf("jev mode must be off or auto")
	}
	if learning != "auto" && learning != "frozen" {
		return fmt.Errorf("jev learning must be auto or frozen")
	}
	e.runtime.mu.Lock()
	defer e.runtime.mu.Unlock()
	e.runtime.mode, e.runtime.learning = mode, learning
	return nil
}

// takeoverActive reports whether a turn may enter the takeover path.
func (e *Extension) takeoverActive() bool {
	mode, _ := e.knobsNow()
	return mode == "auto"
}

// learningActive reports whether background declaration may enqueue: takeover
// is the extension's master switch, so an off mode learns nothing — the
// historical semantics of a mode the node assembled without.
func (e *Extension) learningActive() bool {
	mode, learning := e.knobsNow()
	return mode == "auto" && learning == "auto"
}

// learningFrozen reports the frozen gate inside queued work. Freezing stops
// the pipeline at its next gate; takeover reuse is unaffected.
func (e *Extension) learningFrozen() bool {
	_, learning := e.knobsNow()
	return learning == "frozen"
}

// beforeModelIfActive is the hook the composition subscribes: an off switch
// returns before the controller touches the turn.
func (e *Extension) beforeModelIfActive(ctx context.Context, ev hooks.ContextEvent) ([]*aop.Message, error) {
	if !e.takeoverActive() {
		return nil, nil
	}
	return e.beforeModel(ctx, ev)
}
