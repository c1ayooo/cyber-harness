package client

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	agentprompt "github.com/chainreactors/cyber/agent/prompt"
	"github.com/chainreactors/cyber/core/extension"
	"github.com/chainreactors/cyber/core/hooks"
	"github.com/chainreactors/cyber/core/telemetry"
	promptext "github.com/chainreactors/cyber/exts/prompt"
	service "github.com/chainreactors/cyber/tools/ioa"
	ioaserver "github.com/chainreactors/ioa/server"
)

// TestCollaborationPromptStatesSendGate pins 4zdesign/26 D6: when the host
// refuses direct sending, the collaboration prompt states that fact instead of
// teaching ioa send (which the tool entry then rejects); the upstream default
// keeps teaching it. The read/inbox guidance stays in both variants.
func TestCollaborationPromptStatesSendGate(t *testing.T) {
	for _, tc := range []struct {
		name         string
		sendDisabled bool
		must         []string
		forbid       []string
	}{
		{
			name:         "send_disabled",
			sendDisabled: true,
			must:         []string{"Direct sending is disabled for this session", "Recover history when needed: ioa read --all"},
			forbid:       []string{"Send: ioa send", "--ref-messages", "--interrupt"},
		},
		{
			name:         "upstream_default",
			sendDisabled: false,
			must:         []string{`Send: ioa send <session-id-or-name> "message"`},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			store := ioaserver.NewMemoryStore()
			defer store.Close()
			server := httptest.NewServer(ioaserver.NewHTTPHandler(ioaserver.NewService(store, "test-key")))
			defer server.Close()
			connection := New(service.Config{URL: strings.Replace(server.URL, "http://", "http://test-key@", 1), NodeName: "receiver", Space: "test", AutoRegister: true})
			adapter := NewCollaboration(CollaborationOptions{SendDisabled: tc.sendDisabled})
			var resolver agentprompt.Resolver
			registry := hooks.New()
			set, err := extension.New(
				extension.Provided[*hooks.Registry](registry), promptext.New(),
				extension.Provided(telemetry.NopLogger()), connection, adapter,
				extension.Func{LoadFunc: func(scope *extension.Scope) error {
					var err error
					resolver, err = extension.Use[agentprompt.Resolver](scope)
					return err
				}},
			)
			if err != nil {
				t.Fatal(err)
			}
			defer set.Close(context.Background())
			init, cancelInit := context.WithCancel(ctx)
			if err := set.Load(init); err != nil {
				t.Fatal(err)
			}
			cancelInit()
			result := resolver.Build(ctx, collaborationTestContext())
			for _, phrase := range tc.must {
				if !strings.Contains(result.Prompt, phrase) {
					t.Errorf("prompt missing %q:\n%s", phrase, result.Prompt)
				}
			}
			for _, phrase := range tc.forbid {
				if strings.Contains(result.Prompt, phrase) {
					t.Errorf("prompt still teaches %q:\n%s", phrase, result.Prompt)
				}
			}
		})
	}
}

func collaborationTestContext() agentprompt.Context {
	return agentprompt.Context{
		Target: agentprompt.MainSystem,
		Agent: agentprompt.AgentContext{
			Name: "cyber", Model: "test-model", NodeName: "node-1",
			OS: "linux", Arch: "amd64", Hostname: "test-host",
			Now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Windows: false,
			Tools:       []agentprompt.Tool{{Name: "bash", Description: "Run commands"}},
			CommandDocs: "ioa - collaboration commands",
		},
	}
}
