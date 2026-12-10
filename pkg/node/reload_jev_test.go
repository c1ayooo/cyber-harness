package node

// The reload classification at the transport level: an update that only flips
// the JEV switches reaches the profile's SetJEVSwitch and keeps the profile —
// a running run and its sessions stay; any other jev key (or a mixed edit)
// still rebuilds.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"

	aop "github.com/chainreactors/cyber/aop"
	"github.com/chainreactors/cyber/agent/provider"
	"github.com/chainreactors/cyber/core/extension"
	"github.com/chainreactors/cyber/core/namespaces"
	"github.com/chainreactors/cyber/core/resource"
	"github.com/chainreactors/cyber/core/telemetry"
	types "github.com/chainreactors/cyber/core/types"
	jevext "github.com/chainreactors/cyber/exts/jev"
	sessionext "github.com/chainreactors/cyber/exts/session"
	cfg "github.com/chainreactors/cyber/pkg/config"
	consoleapi "github.com/chainreactors/cyber/pkg/console/api"
	"github.com/chainreactors/cyber/pkg/harness"
	"github.com/chainreactors/cyber/pkg/profile"
	"github.com/gorilla/websocket"
)

type jevSwitchTestProfile struct {
	*harness.Harness
	protocols  *extension.Set
	namespaces *namespaces.Registry
	mu         sync.Mutex
	switches   [][2]string
	closed     atomic.Bool
}

func (p *jevSwitchTestProfile) Load(ctx context.Context) error {
	if err := p.Harness.Load(ctx); err != nil {
		return err
	}
	rt, err := p.Runtime()
	if err != nil {
		return err
	}
	p.namespaces = namespaces.New()
	p.protocols, err = extension.New(p.namespaces, extension.Provided(rt), sessionext.NewProtocol())
	if err != nil {
		return err
	}
	return p.protocols.Load(ctx)
}
func (p *jevSwitchTestProfile) Close(ctx context.Context) error {
	var err error
	if p.protocols != nil {
		err = p.protocols.Close(ctx)
	}
	err = errors.Join(err, p.Harness.Close(ctx))
	p.closed.Store(true)
	return err
}
func (p *jevSwitchTestProfile) RegisterNamespaces(mux *aop.NamespaceMux) error {
	return p.namespaces.Bind(mux)
}
func (*jevSwitchTestProfile) AgentStatus() *aop.AgentStatus         { return &aop.AgentStatus{} }
func (*jevSwitchTestProfile) ConsoleBindings() *consoleapi.Bindings { return nil }

func (p *jevSwitchTestProfile) SetJEVSwitch(mode, learning string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.switches = append(p.switches, [2]string{mode, learning})
	return nil
}

func (p *jevSwitchTestProfile) recorded() [][2]string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([][2]string{}, p.switches...)
}

func TestReloadAppliesJEVSwitchWithoutRebuild(t *testing.T) {
	sections := cfg.NewSections()
	declarations := resource.New()
	if _, err := resource.Define[cfg.Section](declarations, sections); err != nil {
		t.Fatal(err)
	}
	if _, err := resource.Define[cfg.Connection](declarations, sections.ConnectionPoint()); err != nil {
		t.Fatal(err)
	}
	if err := jevext.Declare(declarations); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	directory := t.TempDir()
	var mu sync.Mutex
	var built []*jevSwitchTestProfile
	build := func(request profile.Request) (profile.Profile, error) {
		if request.ProviderMode != provider.StartupDisabled {
			return nil, fmt.Errorf("empty server LLM must disable the node provider")
		}
		h, err := harness.New(harness.Config{Base: harness.BaseConfig{Directory: directory, Provider: provider.StartupConfig{Mode: provider.StartupDisabled}}, Session: request.Session})
		if err != nil {
			return nil, err
		}
		p := &jevSwitchTestProfile{Harness: h}
		mu.Lock()
		built = append(built, p)
		mu.Unlock()
		return p, nil
	}
	serverDone := make(chan error, 1)
	var connections atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := testUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(12 * time.Second))
		send := func(id, reply string, message proto.Message) error {
			data, err := proto.Marshal(aop.MustWrap(id, reply, message))
			if err != nil {
				return err
			}
			return conn.WriteMessage(websocket.BinaryMessage, data)
		}
		receive := func() (*aop.Envelope, error) {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return nil, err
			}
			value := new(aop.Envelope)
			err = proto.Unmarshal(data, value)
			return value, err
		}
		reload := func(id string, config *types.DistributeConfig) (*types.ReloadResult, error) {
			if err := send(id, "", &types.ReloadProtocolMessage{Message: &types.ReloadProtocolMessage_Request{Request: &types.ReloadRequest{Config: config}}}); err != nil {
				return nil, err
			}
			for {
				envelope, err := receive()
				if err != nil {
					return nil, err
				}
				if envelope.ReplyTo != id {
					continue
				}
				message, err := aop.Unwrap(envelope)
				if err != nil {
					return nil, err
				}
				if value, ok := message.(*types.ReloadProtocolMessage); ok {
					return value.GetResult(), nil
				}
			}
		}
		structs := func(values map[string]any) *structpb.Struct {
			value, _ := structpb.NewStruct(values)
			return value
		}
		jevSection := func(values map[string]any) *types.DistributeConfig {
			return &types.DistributeConfig{Agent: &types.AgentConfig{Heartbeat: 1}, Extensions: map[string]*structpb.Struct{"jev": structs(values)}}
		}
		failure := func(err error) { serverDone <- err }
		accept := func() error {
			hello, err := receive()
			if err != nil {
				return err
			}
			return send("accepted", hello.Id, &aop.ProtocolMessage{Message: &aop.ProtocolMessage_AgentAccepted{AgentAccepted: &aop.AgentAccepted{NodeId: "jev-switch-test"}}})
		}
		if connections.Add(1) == 1 {
			if err := accept(); err != nil {
				failure(err)
				return
			}
			// The startup build plus the enrollment rebuild: the first applied
			// server config constructs a fresh profile, and the node reconnects.
			if result, err := reload("enroll", jevSection(map[string]any{"mode": "off", "learning": "auto"})); err != nil || !result.GetOk() {
				failure(fmt.Errorf("enrollment reload: %v %v", result, err))
				return
			}
			mu.Lock()
			enrolled := len(built)
			mu.Unlock()
			if enrolled != 2 {
				failure(fmt.Errorf("enrollment built %d profiles", enrolled))
				return
			}
			// The node closes this connection after replying to the rebuild.
			for {
				if _, err := receive(); err != nil {
					return
				}
			}
		}
		if connections.Load() > 2 {
			// A later reconnect (after the final rebuild) only re-enrolls;
			// the scenario must not re-run on it.
			if err := accept(); err != nil {
				return
			}
			for {
				if _, err := receive(); err != nil {
					return
				}
			}
		}
		if err := accept(); err != nil {
			failure(err)
			return
		}
		// A switch-only update reaches SetJEVSwitch and keeps the profile —
		// a running run and its sessions stay.
		if result, err := reload("switch", jevSection(map[string]any{"mode": "auto", "learning": "frozen"})); err != nil || !result.GetOk() {
			failure(fmt.Errorf("switch-only reload: %v %v", result, err))
			return
		}
		mu.Lock()
		live := built[1]
		count := len(built)
		switches := live.recorded()
		mu.Unlock()
		if count != 2 || live.closed.Load() {
			failure(fmt.Errorf("the switch-only update rebuilt or closed the live profile: builds=%d closed=%v switches=%v", count, live.closed.Load(), switches))
			return
		}
		if switches := live.recorded(); len(switches) != 1 || switches[0] != [2]string{"auto", "frozen"} {
			failure(fmt.Errorf("SetJEVSwitch calls = %v, want [(auto frozen)]", switches))
			return
		}
		// Any other jev key still rebuilds, and the superseded profile closes
		// once the node has torn the connection down and swapped profiles.
		if result, err := reload("other-key", jevSection(map[string]any{"mode": "auto", "learning": "frozen", "timeout": "5s"})); err != nil || !result.GetOk() {
			failure(fmt.Errorf("other-key reload: %v %v", result, err))
			return
		}
		for {
			if _, err := receive(); err != nil {
				break
			}
		}
		deadline := time.Now().Add(3 * time.Second)
		for {
			mu.Lock()
			rebuilt := len(built)
			old, next := built[1], built[2]
			mu.Unlock()
			if rebuilt == 3 && old.closed.Load() && !next.closed.Load() {
				break
			}
			if time.Now().After(deadline) {
				failure(fmt.Errorf("rebuild: builds=%d oldClosed=%v", rebuilt, old.closed.Load()))
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		serverDone <- nil
		<-ctx.Done()
	}))
	defer server.Close()
	nodeDone := make(chan error, 1)
	go func() {
		nodeDone <- RunWebSocket(ctx, build, &cfg.Option{Sections: sections, Explicit: map[string]bool{}, NodeOptions: cfg.NodeOptions{NodeID: "jev-switch-test"}, AgentOptions: cfg.AgentOptions{ServerURL: server.URL}}, telemetry.NopLogger())
	}()
	select {
	case err := <-serverDone:
		if err != nil {
			cancel()
			t.Fatal(err)
		}
	case err := <-nodeDone:
		cancel()
		t.Fatalf("node exited early: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cancel()
	select {
	case <-nodeDone:
	case <-time.After(3 * time.Second):
		t.Fatal("node did not drain")
	}
}
