package jev

// The runtime switch: seeded from the section, reinstalled by SetSwitch,
// read through snapshots that cannot tear under the live switch's writes.
// Without an active takeover the extension's tool hooks stay inert — the
// fence's own tool admission is a different judge and sees no change.

import (
	"context"
	"sync"
	"testing"

	aop "github.com/chainreactors/cyber/aop"
	toolhooks "github.com/chainreactors/cyber/core/tool/hooks"
)

func TestRuntimeSwitchSeedsFromConfigAndValidates(t *testing.T) {
	e := New(Config{Mode: "auto", Learning: "frozen"})
	if mode, learning := e.knobsNow(); mode != "auto" || learning != "frozen" {
		t.Fatalf("seeded switches = (%q, %q), want (auto, frozen)", mode, learning)
	}
	e = New(Config{})
	if mode, learning := e.knobsNow(); mode != "off" || learning != "auto" {
		t.Fatalf("default switches = (%q, %q), want (off, auto)", mode, learning)
	}
	if err := e.SetSwitch("banana", "auto"); err == nil {
		t.Fatal("SetSwitch accepted an unknown mode")
	}
	if err := e.SetSwitch("auto", "banana"); err == nil {
		t.Fatal("SetSwitch accepted an unknown learning")
	}
	if mode, learning := e.knobsNow(); mode != "off" || learning != "auto" {
		t.Fatalf("a rejected switch edit changed the switches: (%q, %q)", mode, learning)
	}
	if err := e.SetSwitch("auto", "frozen"); err != nil {
		t.Fatalf("SetSwitch(auto, frozen): %v", err)
	}
	if !e.takeoverActive() || !e.learningFrozen() || e.learningActive() {
		t.Fatalf("switch state after (auto, frozen): takeover=%v frozen=%v learning=%v", e.takeoverActive(), e.learningFrozen(), e.learningActive())
	}
	if err := e.SetSwitch("off", "auto"); err != nil {
		t.Fatalf("SetSwitch(off, auto): %v", err)
	}
	if e.takeoverActive() || e.learningFrozen() || e.learningActive() {
		t.Fatal("an off switch must neither take over nor learn")
	}
}

func TestRuntimeSwitchConcurrentReadWrite(t *testing.T) {
	e := New(Config{})
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					mode, learning := e.knobsNow()
					if (mode != "off" && mode != "auto") || (learning != "auto" && learning != "frozen") {
						t.Errorf("torn switch snapshot: (%q, %q)", mode, learning)
						return
					}
					_ = e.takeoverActive()
					_ = e.learningActive()
					_ = e.learningFrozen()
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			if i%2 == 0 {
				if err := e.SetSwitch("auto", "frozen"); err != nil {
					t.Errorf("SetSwitch: %v", err)
					return
				}
			} else {
				if err := e.SetSwitch("off", "auto"); err != nil {
					t.Errorf("SetSwitch: %v", err)
					return
				}
			}
		}
	}()
	// Let the readers and the writer collide for a bounded moment.
	for i := 0; i < 20000; i++ {
		if _, learning := e.knobsNow(); learning == "banana" {
			t.Fatal("impossible value observed")
		}
	}
	close(stop)
	wg.Wait()
}

func TestSupplementHooksStayInertWithoutTakeover(t *testing.T) {
	e := New(Config{Mode: "off"})
	event := toolhooks.CallEvent{Call: &aop.ToolCall{Id: "call", Name: "bash"}}
	if admission, err := e.admitSupplement(context.Background(), event); err != nil || admission.Deny != nil {
		t.Fatalf("admitSupplement acted without a takeover: %v %v", admission.Deny, err)
	}
	if _, err := e.observeSupplement(context.Background(), toolhooks.Completion{Call: event.Call}); err != nil {
		t.Fatalf("observeSupplement failed without a takeover: %v", err)
	}
}
