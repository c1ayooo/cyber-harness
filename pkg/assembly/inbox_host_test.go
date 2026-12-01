package assembly_test

// Fork-owned test (4zrcin 38-01). It pins the embedded host's process edge:
// the export starts the real inbox profile, submits through the real router,
// and closes without a CLI process or stdin. Routing semantics themselves are
// upstream's (exts/inbox); the fake model here only answers the probe and one
// record action.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	mailbox "github.com/chainreactors/cyber/agent/inbox"
	"github.com/chainreactors/cyber/core/telemetry"
	inboxext "github.com/chainreactors/cyber/exts/inbox"
	"github.com/chainreactors/cyber/pkg/assembly"
	cfg "github.com/chainreactors/cyber/pkg/config"
)

// fakeModel answers the startup probe and the inbox routing turn. The router
// uses the non-streaming ChatCompletion path, so plain JSON is enough.
type fakeModel struct {
	server   *httptest.Server
	requests atomic.Int64
	routing  atomic.Int64
}

func newFakeModel(t *testing.T) *fakeModel {
	t.Helper()
	f := &fakeModel{}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		text := string(body)
		switch {
		case strings.Contains(text, "Current routing context"):
			if strings.Contains(text, `"role":"tool"`) || strings.Contains(text, `"role": "tool"`) {
				_, _ = fmt.Fprint(w, `{"choices":[{"index":0,"message":{"role":"assistant","content":"recorded"},"finish_reason":"stop"}]}`)
				return
			}
			f.routing.Add(1)
			_, _ = fmt.Fprint(w, `{"choices":[{"index":0,"message":{"role":"assistant","content":"","tool_calls":[{"id":"call-1","type":"function","function":{"name":"inbox_route","arguments":"{\"action\":\"record\"}"}}]},"finish_reason":"tool_calls"}]}`)
		default:
			// The provider probe sends a one-line "ping" chat request.
			_, _ = fmt.Fprint(w, `{"choices":[{"index":0,"message":{"role":"assistant","content":"pong"},"finish_reason":"stop"}]}`)
		}
	}))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeModel) option(t *testing.T) *cfg.Option {
	t.Helper()
	return &cfg.Option{
		LLMOptions: cfg.LLMOptions{
			Provider: "openai",
			BaseURL:  f.server.URL,
			APIKey:   "test-key",
			Model:    "test-model",
		},
		InboxOptions: cfg.InboxOptions{
			StateDir:  t.TempDir(),
			MaxActive: 4,
		},
		MiscOptions: cfg.MiscOptions{DataDir: t.TempDir()},
	}
}

func TestInboxHostIsIdleAndRoutesOneEnvelope(t *testing.T) {
	model := newFakeModel(t)
	option := model.option(t)
	host, err := assembly.StartInboxHost(t.Context(), option, telemetry.NopLogger())
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() {
		if err := host.Close(context.Background()); err != nil {
			t.Fatalf("close: %v", err)
		}
	}()

	// Idle means no model traffic: only the startup probe may have run before
	// Start returned. A poll, heartbeat or empty routing turn here would bump
	// the count.
	baseline := model.requests.Load()
	if baseline == 0 {
		t.Fatal("startup made no model request; the probe did not run")
	}
	time.Sleep(300 * time.Millisecond)
	if got := model.requests.Load(); got != baseline {
		t.Fatalf("idle host made %d model requests, want 0 after the %d startup requests", got-baseline, baseline)
	}

	message := mailbox.NewSystemMessage("node joined the hub")
	message.Meta.MessageID = "msg-1"
	receipt, err := host.Submit(t.Context(), message)
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	targets, err := receipt.Wait(t.Context())
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if len(targets) != 1 || targets[0] != "record" {
		t.Fatalf("targets = %v, want [record]", targets)
	}
	if got := model.routing.Load(); got != 1 {
		t.Fatalf("routing turns = %d, want 1", got)
	}

	// The same envelope again is the router's deduplication contract: the
	// stored receipt is returned and no second routing turn runs.
	replay, err := host.Submit(t.Context(), message)
	if err != nil {
		t.Fatalf("replay submit: %v", err)
	}
	if replay.ID != receipt.ID {
		t.Fatalf("replay id = %q, want %q", replay.ID, receipt.ID)
	}
	if _, err := replay.Wait(t.Context()); err != nil {
		t.Fatalf("replay wait: %v", err)
	}
	if got := model.routing.Load(); got != 1 {
		t.Fatalf("replay ran %d routing turns, want 0 more (total 1)", got)
	}
}

// A second host on the same state directory must fail before it admits
// anything: the upstream store takes an exclusive lock on owner.sqlite, and two
// loops would plan routes against one SQLite file.
func TestInboxHostOwnsItsStateDirectory(t *testing.T) {
	model := newFakeModel(t)
	option := model.option(t)

	first, err := assembly.StartInboxHost(t.Context(), option, telemetry.NopLogger())
	if err != nil {
		t.Fatalf("first start: %v", err)
	}
	second, err := assembly.StartInboxHost(t.Context(), option, telemetry.NopLogger())
	if err == nil {
		_ = second.Close(context.Background())
		t.Fatal("a second host opened the same state directory")
	}
	if !strings.Contains(err.Error(), "already owned") {
		t.Fatalf("second start error = %v, want the state-directory ownership refusal", err)
	}

	if err := first.Close(context.Background()); err != nil {
		t.Fatalf("close first: %v", err)
	}
	if err := first.Close(context.Background()); err != nil {
		t.Fatalf("second close: %v", err)
	}
	if _, err := first.Submit(t.Context(), mailbox.NewSystemMessage("after close")); !errors.Is(err, inboxext.ErrUnavailable) {
		t.Fatalf("submit after close = %v, want ErrUnavailable", err)
	}

	// Releasing the lock must let a replacement host start on the same
	// directory; a crashed or stopped control plane is not a permanent lease.
	again, err := assembly.StartInboxHost(t.Context(), option, telemetry.NopLogger())
	if err != nil {
		t.Fatalf("restart on the same state directory: %v", err)
	}
	if err := again.Close(context.Background()); err != nil {
		t.Fatalf("close restart: %v", err)
	}
	if again.SessionID() == "" {
		t.Fatal("router session id is empty")
	}
}

// The probe is a real model request. Upstream keeps a failed probe non-fatal
// (a node starts degraded and can be fixed remotely), so the embedded host must
// start and report the engine's own error instead of pretending it is healthy.
func TestInboxHostReportsUnreachableModel(t *testing.T) {
	option := &cfg.Option{
		LLMOptions:   cfg.LLMOptions{Provider: "openai", BaseURL: "http://127.0.0.1:1", Model: "m", APIKey: "k"},
		InboxOptions: cfg.InboxOptions{StateDir: t.TempDir(), MaxActive: 4},
		MiscOptions:  cfg.MiscOptions{DataDir: t.TempDir()},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	host, err := assembly.StartInboxHost(ctx, option, telemetry.NopLogger())
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = host.Close(context.Background()) }()
	if host.ModelError() == "" {
		t.Fatal("host with an unreachable model reports no provider error")
	}
}
