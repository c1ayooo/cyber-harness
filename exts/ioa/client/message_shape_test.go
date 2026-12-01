package client

// 38-06: the product envelope's IOA shape (content_type, content_schema,
// refs.messages, refs.nodes) must travel through the inbox path. These tests
// pin the two halves: an incoming official message keeps its shape on the
// mailbox metadata, and the router's auto-recorded handoff forwards the
// shape refs/schema onto the official wire body. The official server is the
// same one used in production (`github.com/chainreactors/ioa/server`); refs
// validation is the server's, not a second copy in the fork.

import (
	"context"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/chainreactors/cyber/agent/inbox"
	harness "github.com/chainreactors/cyber/core/collaboration"
	"github.com/chainreactors/cyber/core/extension"
	"github.com/chainreactors/cyber/core/hooks"
	"github.com/chainreactors/cyber/core/telemetry"
	promptext "github.com/chainreactors/cyber/exts/prompt"
	"github.com/chainreactors/cyber/pkg/testutil/hosttest"
	service "github.com/chainreactors/cyber/tools/ioa"
	ioaclient "github.com/chainreactors/ioa/client"
	"github.com/chainreactors/ioa/protocols"
	ioaserver "github.com/chainreactors/ioa/server"
)

type shapeFixture struct {
	extension *CollaborationExtension
	endpoint  string
	space     string
	node      string
}

func newShapeFixture(t *testing.T, receive func(context.Context, inbox.Message) error) *shapeFixture {
	t.Helper()
	store := ioaserver.NewMemoryStore()
	t.Cleanup(func() { _ = store.Close() })
	server := httptest.NewServer(ioaserver.NewHTTPHandler(ioaserver.NewService(store, "shape-key")))
	t.Cleanup(server.Close)
	endpoint := strings.Replace(server.URL, "http://", "http://shape-key@", 1)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	registry := hooks.New()
	connection := New(service.Config{URL: endpoint, Space: "shape-space", AutoRegister: true})
	collaboration := NewCollaboration(CollaborationOptions{Receive: receive})
	hosttest.Load(t, ctx, extension.Provided[*hooks.Registry](registry), promptext.New(),
		extension.Provided(telemetry.NopLogger()), connection, collaboration)
	svc := collaboration.Service()
	if err := svc.WaitReady(ctx); err != nil {
		t.Fatalf("wait ready: %v", err)
	}
	space, err := svc.ReadySpace(ctx)
	if err != nil {
		t.Fatalf("ready space: %v", err)
	}
	return &shapeFixture{extension: collaboration, endpoint: endpoint, space: space, node: svc.Client().NodeID()}
}

// An incoming official message carries its declared content type, schema and
// refs into the mailbox metadata; routing and recording read them from there
// instead of a parallel shape registry.
func TestIncomingOfficialMessageKeepsItsShape(t *testing.T) {
	got := make(chan inbox.Message, 1)
	fixture := newShapeFixture(t, func(_ context.Context, m inbox.Message) error {
		got <- m
		return nil
	})
	schema := map[string]any{
		"type":     "object",
		"required": []any{"title"},
	}
	// A peer node sends the message: a self-sent unaddressed record is dropped
	// by design, and Receive is the router's admission path.
	peer, err := ioaclient.NewClient(fixture.endpoint, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := peer.EnsureRegistered(t.Context(), "shape-peer", "", nil); err != nil {
		t.Fatal(err)
	}
	msg, err := peer.Send(t.Context(), fixture.space, protocols.SendMessage{
		ContentType:   "checkpoint",
		Content:       map[string]any{"id": "cp-1", "title": "review this"},
		Refs:          &protocols.Ref{Nodes: []string{fixture.node}},
		ContentSchema: schema,
		Meta: harness.Envelope{Version: harness.Version, Event: harness.Message,
			Source: harness.Address{SessionID: "peer-session"}}.Meta(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.extension.deliver(t.Context(), msg); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	select {
	case m := <-got:
		if m.Meta.ContentType != "checkpoint" {
			t.Fatalf("content_type = %q, want checkpoint", m.Meta.ContentType)
		}
		if len(m.Meta.RefNodes) != 1 || m.Meta.RefNodes[0] != fixture.node {
			t.Fatalf("ref_nodes = %v, want the official node id", m.Meta.RefNodes)
		}
		if !reflect.DeepEqual(m.Meta.ContentSchema, schema) {
			t.Fatalf("content_schema = %#v, want %#v", m.Meta.ContentSchema, schema)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("incoming message was not admitted")
	}
}

// The router's auto-recorded handoff forwards refs.messages, refs.nodes and a
// declared handoff schema onto the official body. The source message id is
// the thread reference the official schema expects; an invalid reference is
// the server's 422, not a silently dropped field.
func TestInboxHandoffForwardsShapeRefsAndSchema(t *testing.T) {
	fixture := newShapeFixture(t, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	// A prior official message plus a registered node are the two reference
	// kinds refs accepts.
	source, err := fixture.extension.Service().Client().Send(ctx, fixture.space, protocols.SendMessage{
		ContentType: "swarm", Content: map[string]any{"content": "objective"},
	})
	if err != nil {
		t.Fatal(err)
	}
	schema := map[string]any{"type": "object", "properties": map[string]any{"title": map[string]any{"type": "string"}}}

	message := inbox.NewMessage(inbox.OriginSystem, "user", "routed input")
	message.Message.Id = "stable-handoff-shape"
	message.Meta = inbox.Metadata{
		Kind: "inbox_handoff", MessageID: source.ID, Space: fixture.space,
		ContentType:   "handoff",
		ContentSchema: schema,
		RefMessages:   []string{source.ID},
		RefNodes:      []string{fixture.node},
		Record: &harness.Envelope{Version: harness.Version, Event: harness.InboxRoute, ID: message.Message.Id, Status: "routed",
			Target: harness.Address{SessionID: "worker-session"}, Agent: &harness.Agent{Name: "worker"}},
	}
	if err := fixture.extension.RecordInboxHandoff(ctx, message); err != nil {
		t.Fatalf("record handoff: %v", err)
	}
	records, err := fixture.extension.Service().Client().Read(ctx, fixture.space, protocols.ReadOptions{All: true})
	if err != nil || len(records) != 2 {
		t.Fatalf("history: %v %v", records, err)
	}
	record := records[1]
	if record.ContentType != "handoff" {
		t.Fatalf("record content_type = %q, want the official handoff type", record.ContentType)
	}
	if len(record.Refs.Messages) != 1 || record.Refs.Messages[0] != source.ID {
		t.Fatalf("refs.messages = %v, want [%s]", record.Refs.Messages, source.ID)
	}
	if len(record.Refs.Nodes) != 1 || record.Refs.Nodes[0] != fixture.node {
		t.Fatalf("refs.nodes = %v, want [%s]", record.Refs.Nodes, fixture.node)
	}
	if !reflect.DeepEqual(record.ContentSchema, schema) {
		t.Fatalf("content_schema = %#v, want %#v", record.ContentSchema, schema)
	}
}

// A schema declared for a different content type is not the handoff record's
// schema: the record body is the official handoff content, and advertising a
// foreign schema would claim a validation the record does not have. Refs are
// still forwarded because the official handoff routes with them.
func TestInboxHandoffDoesNotAdvertiseForeignSchema(t *testing.T) {
	fixture := newShapeFixture(t, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	source, err := fixture.extension.Service().Client().Send(ctx, fixture.space, protocols.SendMessage{Content: map[string]any{"text": "source"}})
	if err != nil {
		t.Fatal(err)
	}
	message := inbox.NewMessage(inbox.OriginSystem, "user", "routed input")
	message.Message.Id = "stable-handoff-foreign-schema"
	message.Meta = inbox.Metadata{
		Kind: "inbox_handoff", MessageID: source.ID, Space: fixture.space,
		ContentType:   "checkpoint",
		ContentSchema: map[string]any{"type": "object", "required": []any{"id"}},
		RefMessages:   []string{source.ID},
		Record: &harness.Envelope{Version: harness.Version, Event: harness.InboxRoute, ID: message.Message.Id, Status: "routed",
			Target: harness.Address{SessionID: "worker-session"}},
	}
	if err := fixture.extension.RecordInboxHandoff(ctx, message); err != nil {
		t.Fatalf("record handoff: %v", err)
	}
	records, err := fixture.extension.Service().Client().Read(ctx, fixture.space, protocols.ReadOptions{All: true})
	if err != nil || len(records) != 2 {
		t.Fatalf("history: %v %v", records, err)
	}
	if len(records[1].ContentSchema) != 0 {
		t.Fatalf("handoff advertised a foreign schema: %#v", records[1].ContentSchema)
	}
	if !reflect.DeepEqual(records[1].Refs.Messages, []string{source.ID}) {
		t.Fatalf("refs.messages = %v, want the source id", records[1].Refs.Messages)
	}
}

// Deduplication keeps one reference per identity: the source id appears once
// even when both the envelope and the handoff input are the same message.
func TestInboxHandoffDeduplicatesShapeRefs(t *testing.T) {
	fixture := newShapeFixture(t, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	source, err := fixture.extension.Service().Client().Send(ctx, fixture.space, protocols.SendMessage{Content: map[string]any{"text": "source"}})
	if err != nil {
		t.Fatal(err)
	}
	message := inbox.NewMessage(inbox.OriginSystem, "user", "routed input")
	message.Message.Id = "stable-handoff-dedup"
	message.Meta = inbox.Metadata{
		Kind: "inbox_handoff", MessageID: source.ID, Space: fixture.space,
		RefMessages: []string{source.ID, source.ID},
		RefNodes:    []string{fixture.node, fixture.node},
		Record: &harness.Envelope{Version: harness.Version, Event: harness.InboxRoute, ID: message.Message.Id, Status: "routed",
			Target: harness.Address{SessionID: "worker-session"}},
	}
	if err := fixture.extension.RecordInboxHandoff(ctx, message); err != nil {
		t.Fatalf("record handoff: %v", err)
	}
	records, err := fixture.extension.Service().Client().Read(ctx, fixture.space, protocols.ReadOptions{All: true})
	if err != nil || len(records) != 2 {
		t.Fatalf("history: %v %v", records, err)
	}
	if !reflect.DeepEqual(records[1].Refs.Messages, []string{source.ID}) {
		t.Fatalf("refs.messages = %v, want one %s", records[1].Refs.Messages, source.ID)
	}
	if !reflect.DeepEqual(records[1].Refs.Nodes, []string{fixture.node}) {
		t.Fatalf("refs.nodes = %v, want one %s", records[1].Refs.Nodes, fixture.node)
	}
}
