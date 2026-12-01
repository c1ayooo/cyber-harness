package assembly

// Fork-owned embedded inbox host (4zrcin 38-01). Upstream's inbox loop is a CLI
// process: runInbox owns stdin, prints to stdout and is stopped by /exit or the
// process context. 4zrcin hosts the router inside the control plane instead of
// spawning `zrcin node inbox`; the routing loop, store exclusivity and crash
// reset are the upstream ones, only the process edge changes.
//
// The host keeps the same profile as `cyber-scan inbox` (newCyberScanProfile in
// inbox mode), so the routing prompt, active-runtime store and subagent tooling
// are exactly the tested ones. Submit is the engine's Router.Submit; callers
// observe routing completion through the returned Receipt, not through a
// second channel that could diverge from it.

import (
	"context"
	"fmt"
	"sync"

	"github.com/chainreactors/cyber/agent"
	mailbox "github.com/chainreactors/cyber/agent/inbox"
	agentsession "github.com/chainreactors/cyber/agent/session"
	aop "github.com/chainreactors/cyber/aop"
	"github.com/chainreactors/cyber/core/telemetry"
	inboxext "github.com/chainreactors/cyber/exts/inbox"
	cfg "github.com/chainreactors/cyber/pkg/config"
	profilepkg "github.com/chainreactors/cyber/pkg/profile"
)

// InboxHost is one in-process inbox routing loop. It owns a whole scan profile
// in inbox mode: Load starts the router and its active store, Close tears the
// same graph down. The state directory stays single-host exclusive through the
// router's own store lock, so a second host pointed at the same directory
// fails at start.
type InboxHost struct {
	profile profilepkg.Profile
	router  *inboxext.Router
	cancel  context.CancelFunc

	closeMu  sync.Mutex
	closeErr error
	closed   bool
}

// StartInboxHost loads the scan profile in inbox mode and returns its router.
// option.StateDir should be absolute: the host resolves it against the process
// working directory exactly like the CLI does, and the control plane does not
// share that directory with the node.
//
// provider.StartupRequired is deliberate: a router with no reachable model
// cannot route, and a host that starts anyway would accept messages it can
// never deliver. Start fails and the caller reports the reason.
func StartInboxHost(ctx context.Context, option *cfg.Option, logger telemetry.Logger) (*InboxHost, error) {
	if option == nil {
		return nil, fmt.Errorf("inbox host option is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if logger == nil {
		logger = telemetry.NopLogger()
	}
	hostCtx, cancel := context.WithCancel(ctx)
	value := *option
	// NewCyberScanProfile installs the inbox router only in inbox mode; the
	// caller supplies connection, state directory and max-active, not the mode.
	value.Command = cfg.RunModeInbox
	p, _, err := loadAgentProfile(hostCtx, newCyberScanProfile, &value, logger, &agentsession.Config{Loop: agent.StandardLoop{}})
	if err != nil {
		cancel()
		return nil, err
	}
	active, ok := p.(interface{ InboxRouter() *inboxext.Router })
	if !ok || active.InboxRouter() == nil {
		finish := profilepkg.CloseOnce(hostCtx, p.Close)
		cancel()
		return nil, finish(fmt.Errorf("inbox profile does not provide a router"))
	}
	return &InboxHost{profile: p, router: active.InboxRouter(), cancel: cancel}, nil
}

// Submit admits one envelope. ErrInboxFull is the router's backpressure and is
// passed through unchanged: this layer does not wait or retry, because the
// caller owns the durable queue that makes a retry safe.
func (h *InboxHost) Submit(ctx context.Context, message mailbox.Message) (*inboxext.Receipt, error) {
	if h == nil || h.router == nil {
		return nil, inboxext.ErrUnavailable
	}
	return h.router.Submit(ctx, message)
}

// SessionID is the router's own session id, for logs and diagnostics.
func (h *InboxHost) SessionID() string {
	if h == nil || h.router == nil {
		return ""
	}
	return h.router.SessionID()
}

// ModelError is the provider health the profile recorded at load time. Upstream
// keeps a failed probe non-fatal (the node still starts and can be fixed
// remotely), so the host reports the engine's own text instead of inventing a
// second health verdict. Empty means the startup probe passed.
func (h *InboxHost) ModelError() string {
	if h == nil || h.profile == nil {
		return "inbox host is not loaded"
	}
	if status := h.profile.AgentStatus(); status != nil {
		return status.ConfigError
	}
	return ""
}

// AgentStatus is the profile's live provider and IOA status: the provider
// error plus the collaboration extension's bound/space verdict. The control
// plane shows the IOA half when it configured an endpoint (4zrcin 38-06).
func (h *InboxHost) AgentStatus() *aop.AgentStatus {
	if h == nil || h.profile == nil {
		return &aop.AgentStatus{}
	}
	return h.profile.AgentStatus()
}

// Done closes when the routing loop stops, whichever side stopped it.
func (h *InboxHost) Done() <-chan struct{} {
	if h == nil || h.router == nil {
		closed := make(chan struct{})
		close(closed)
		return closed
	}
	return h.router.Done()
}

// Close stops admission and tears the profile down. It is idempotent: the
// first result is the host's result.
func (h *InboxHost) Close(ctx context.Context) error {
	if h == nil {
		return nil
	}
	h.closeMu.Lock()
	defer h.closeMu.Unlock()
	if h.closed {
		return h.closeErr
	}
	h.closed = true
	if ctx == nil {
		ctx = context.Background()
	}
	if h.cancel != nil {
		h.cancel()
	}
	finish := profilepkg.CloseOnce(ctx, h.profile.Close)
	h.closeErr = finish(nil)
	return h.closeErr
}
