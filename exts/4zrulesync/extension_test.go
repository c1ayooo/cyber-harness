package rulesync

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chainreactors/cyber/aop"
	"github.com/chainreactors/cyber/aop/payloads"
	"github.com/chainreactors/cyber/core/extension"
	"github.com/chainreactors/cyber/core/hooks"
	"github.com/chainreactors/cyber/core/namespaces"
	"github.com/chainreactors/cyber/core/telemetry"
	rules "github.com/chainreactors/cyber/exts/4zrules"
	rulesconfig "github.com/chainreactors/cyber/exts/4zrules/config"
	engineresources "github.com/chainreactors/cyber/tools/resources"
	"github.com/chainreactors/cyber/tools/scan/engine"
	"github.com/chainreactors/sdk/pkg/association"
	"google.golang.org/protobuf/types/known/anypb"
)

// syncEnv composes the brick and this extension the way the node profile does:
// the brick owns the directory, the namespace registry owns the binding.
func syncEnv(t *testing.T, dir string) (*aop.NamespaceMux, *rules.Extension) {
	t.Helper()
	resources, err := engineresources.Init(context.Background(), engineresources.Options{})
	if err != nil {
		t.Fatal(err)
	}
	engines := &engine.Set{
		Fingers: resources.Fingers, Neutron: resources.Neutron, Resources: resources,
		Index: association.NewIndex(),
	}
	engines.Index.BuildWithFingers(engines.Fingers.Fingers(), engines.Fingers.Aliases(), engines.Neutron.Get())
	brick := rules.New(rulesconfig.Config{Dir: dir})
	registry := namespaces.New()
	set, err := extension.New(
		extension.Provided[telemetry.Logger](telemetry.NopLogger()),
		extension.Provided[*engine.Set](engines),
		extension.Provided[*hooks.Registry](hooks.New()),
		registry,
		brick,
		New(),
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := set.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = set.Close(context.Background()) })
	mux := aop.NewNamespaceMux(t.Context())
	t.Cleanup(func() { _ = mux.Close(context.Background()) })
	if err := registry.Bind(mux); err != nil {
		t.Fatal(err)
	}
	return mux, brick
}

// dispatch sends one request through the node's real binding and returns the
// single reply.
func dispatch(t *testing.T, mux *aop.NamespaceMux, request *Request) *Reply {
	t.Helper()
	message := &ProtocolMessage{Message: &ProtocolMessage_Request{Request: request}}
	payload, err := anypb.New(message)
	if err != nil {
		t.Fatal(err)
	}
	envelope := &aop.Envelope{Id: "req-1", Payload: payload}
	var replies []*aop.Envelope
	if _, err := mux.Dispatch(envelope, func(reply *aop.Envelope) error {
		replies = append(replies, reply)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(replies) != 1 {
		t.Fatalf("dispatch produced %d replies, want 1", len(replies))
	}
	var reply ProtocolMessage
	if err := replies[0].Payload.UnmarshalTo(&reply); err != nil {
		t.Fatal(err)
	}
	if reply.GetReply() == nil {
		t.Fatalf("reply = %v, want a rules sync reply", &reply)
	}
	return reply.GetReply()
}

// pushOf builds a one-message push for the given files.
func pushOf(digest string, files map[string]string) *Push {
	push := &Push{PushId: "push-1", Chunk: 0, Chunks: 1, Digest: digest, Replace: true}
	for name, body := range files {
		push.Files = append(push.Files, &FileSlice{Path: name, Data: []byte(body), TotalSize: int64(len(body))})
	}
	return push
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A query answers with this node's identity, the library digest, and the
// brick's report; an empty library has a digest, not an error.
func TestAQueryAnswersWithTheNodeDigestAndBrickState(t *testing.T) {
	dir := t.TempDir()
	mux, _ := syncEnv(t, dir)
	reply := dispatch(t, mux, &Request{Message: &Request_Query{Query: &Query{}}})
	if reply.GetError() != "" {
		t.Fatalf("query error = %q", reply.GetError())
	}
	files, err := readDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := payloads.RulesDigest(files); reply.GetDigest() != want {
		t.Fatalf("digest = %q, want %q", reply.GetDigest(), want)
	}
	if reply.GetState() == nil || !strings.Contains(string(reply.GetState()), `"brick"`) {
		t.Fatalf("state = %s, want the brick's report", reply.GetState())
	}
}

// A push lands every file byte-for-byte, the reply digest matches, and the
// brick applied the dictionary without a scan running.
func TestAPushWritesTheSnapshotAndTheBrickAppliesIt(t *testing.T) {
	dir := t.TempDir()
	mux, brick := syncEnv(t, dir)
	files := map[string]string{
		"dicts/gen/paths.txt":      "alpha\nbeta\n",
		"dicts/gen/paths.txt.json": `{"project":"p1"}` + "\n",
		".provenance.json":         `{"promotions":[]}` + "\n",
	}
	digest := payloads.RulesDigest(toBytes(files))
	reply := dispatch(t, mux, &Request{Message: &Request_Push{Push: pushOf(digest, files)}})
	if reply.GetError() != "" {
		t.Fatalf("push error = %q", reply.GetError())
	}
	if !reply.GetComplete() || reply.GetDigest() != digest {
		t.Fatalf("reply = %+v, want the pushed digest and complete", reply)
	}
	for name, want := range files {
		if got := readFile(t, filepath.Join(dir, filepath.FromSlash(name))); got != want {
			t.Fatalf("%s = %q, want %q", name, got, want)
		}
	}
	state := brick.Status()
	for _, file := range state.Files {
		if file.Path == "dicts/gen/paths.txt" && file.State != "applied" {
			t.Fatalf("dictionary state = %q, want applied", file.State)
		}
	}
}

// A second full snapshot is a mirror: a file the control plane removed is
// removed here too, and ".node/" is untouched.
func TestASecondPushMirrorsRemovalsAndKeepsTheNodeReport(t *testing.T) {
	dir := t.TempDir()
	mux, _ := syncEnv(t, dir)
	first := map[string]string{"dicts/old.txt": "old\n", "dicts/keep.txt": "keep\n"}
	firstDigest := payloads.RulesDigest(toBytes(first))
	if reply := dispatch(t, mux, &Request{Message: &Request_Push{Push: pushOf(firstDigest, first)}}); reply.GetError() != "" {
		t.Fatalf("first push: %s", reply.GetError())
	}
	reportBefore := readFile(t, filepath.Join(dir, ".node", "state.json"))
	second := map[string]string{"dicts/keep.txt": "keep two\n"}
	secondDigest := payloads.RulesDigest(toBytes(second))
	body := "keep two\n"
	reply := dispatch(t, mux, &Request{Message: &Request_Push{Push: &Push{PushId: "push-2", Chunk: 0, Chunks: 1, Digest: secondDigest, Replace: true, Files: []*FileSlice{{Path: "dicts/keep.txt", Data: []byte(body), TotalSize: int64(len(body))}}}}})
	if reply.GetError() != "" {
		t.Fatalf("second push: %s", reply.GetError())
	}
	if _, err := os.Stat(filepath.Join(dir, "dicts", "old.txt")); !os.IsNotExist(err) {
		t.Fatalf("old operator file survived the mirror: %v", err)
	}
	if got := readFile(t, filepath.Join(dir, "dicts", "keep.txt")); got != "keep two\n" {
		t.Fatalf("keep = %q", got)
	}
	if got := readFile(t, filepath.Join(dir, ".node", "state.json")); !strings.Contains(got, `"brick"`) {
		t.Fatalf(".node report = %q, want the brick's report", got)
	}
	if reportBefore == "" {
		t.Fatal("the first state report was empty")
	}
}

// One file may travel in several slices; the node assembles before it checks
// the digest, and an interim chunk acknowledges without claiming completion.
func TestPushChunksAssembleInOffsetOrder(t *testing.T) {
	dir := t.TempDir()
	mux, _ := syncEnv(t, dir)
	body := "chunk-one\nchunk-two\n"
	digest := payloads.RulesDigest(map[string][]byte{"dicts/gen/chunked.txt": []byte(body)})
	first := &Push{PushId: "chunked", Chunk: 0, Chunks: 2, Digest: digest, Replace: true, Files: []*FileSlice{
		{Path: "dicts/gen/chunked.txt", Offset: 0, Data: []byte("chunk-one\n"), TotalSize: int64(len(body))},
	}}
	reply := dispatch(t, mux, &Request{Message: &Request_Push{Push: first}})
	if reply.GetError() != "" || reply.GetComplete() {
		t.Fatalf("first chunk = %+v, want an acknowledgement", reply)
	}
	if _, err := os.Stat(filepath.Join(dir, "dicts", "gen", "chunked.txt")); !os.IsNotExist(err) {
		t.Fatalf("a chunk wrote before the snapshot was complete: %v", err)
	}
	second := &Push{PushId: "chunked", Chunk: 1, Chunks: 2, Digest: digest, Replace: true, Files: []*FileSlice{
		{Path: "dicts/gen/chunked.txt", Offset: int64(len("chunk-one\n")), Data: []byte("chunk-two\n"), TotalSize: int64(len(body))},
	}}
	reply = dispatch(t, mux, &Request{Message: &Request_Push{Push: second}})
	if reply.GetError() != "" || !reply.GetComplete() {
		t.Fatalf("second chunk = %+v, want completion", reply)
	}
	if got := readFile(t, filepath.Join(dir, "dicts", "gen", "chunked.txt")); got != body {
		t.Fatalf("assembled = %q, want %q", got, body)
	}
}

// Unknown generated files belong to the node until 16 returns them: a full
// mirror must keep them and carry them back in the reply's pending list.
func TestAPushKeepsUnknownGeneratedFilesAndReturnsThem(t *testing.T) {
	dir := t.TempDir()
	mux, _ := syncEnv(t, dir)
	local := map[string]string{
		"dicts/gen/local.txt":      "alpha\n",
		"dicts/gen/local.txt.json": `{"node":"remote"}` + "\n",
	}
	for name, body := range local {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := map[string]string{"dicts/gen/control.txt": "control\n"}
	digest := payloads.RulesDigest(toBytes(snapshot))
	reply := dispatch(t, mux, &Request{Message: &Request_Push{Push: pushOf(digest, snapshot)}})
	if reply.GetError() != "" {
		t.Fatalf("push error = %q", reply.GetError())
	}
	for name, body := range local {
		if got := readFile(t, filepath.Join(dir, filepath.FromSlash(name))); got != body {
			t.Fatalf("%s was lost or changed: %q", name, got)
		}
	}
	pending := map[string]string{}
	for _, file := range reply.GetPending() {
		pending[file.GetPath()] = string(file.GetData())
	}
	if len(pending) != len(local) {
		t.Fatalf("pending = %v, want the two local gen files", pending)
	}
	for name, body := range local {
		if pending[name] != body {
			t.Fatalf("pending[%s] = %q, want %q", name, pending[name], body)
		}
	}
	union := map[string]string{}
	for name, body := range snapshot {
		union[name] = body
	}
	for name, body := range local {
		union[name] = body
	}
	if want := payloads.RulesDigest(toBytes(union)); reply.GetDigest() != want {
		t.Fatalf("reply digest = %q, want the on-disk union %q", reply.GetDigest(), want)
	}
}

// A proton template generated on the node lives under proton/<route>/gen/.
// The replace push must keep it (it is generated, not an operator file),
// return it in pending, and a tombstone naming it must be accepted.
func TestAProtonRouteGeneratedFileSurvivesReplaceAndReturns(t *testing.T) {
	dir := t.TempDir()
	mux, _ := syncEnv(t, dir)
	local := map[string]string{
		"proton/keys/gen/remote.yaml": "id: remote-key\ninfo:\n  name: Remote Key\n  severity: info\n" +
			"file:\n  - extensions:\n      - all\n    matchers:\n      - type: word\n        words:\n          - remote-marker\n",
		"proton/keys/gen/remote.yaml.json": `{"node":"remote"}` + "\n",
	}
	for name, body := range local {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := map[string]string{"dicts/gen/control.txt": "control\n"}
	digest := payloads.RulesDigest(toBytes(snapshot))
	reply := dispatch(t, mux, &Request{Message: &Request_Push{Push: pushOf(digest, snapshot)}})
	if reply.GetError() != "" {
		t.Fatalf("push error = %q", reply.GetError())
	}
	for name, body := range local {
		if got := readFile(t, filepath.Join(dir, filepath.FromSlash(name))); got != body {
			t.Fatalf("%s was lost or changed by the replace push: %q", name, got)
		}
	}
	pending := map[string]string{}
	for _, file := range reply.GetPending() {
		pending[file.GetPath()] = string(file.GetData())
	}
	for name, body := range local {
		if pending[name] != body {
			t.Fatalf("pending[%s] = %q, want %q (pending = %v)", name, pending[name], body, pending)
		}
	}

	// A tombstone naming the routed generated path is a gen path and deletes
	// exactly that file; the sidecar goes with its own tombstone.
	tombstone := pushOf(digest, snapshot)
	tombstone.PushId = "push-tombstone"
	tombstone.Removed = []string{"proton/keys/gen/remote.yaml", "proton/keys/gen/remote.yaml.json"}
	reply = dispatch(t, mux, &Request{Message: &Request_Push{Push: tombstone}})
	if reply.GetError() != "" {
		t.Fatalf("tombstone push error = %q", reply.GetError())
	}
	for name := range local {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(name))); !os.IsNotExist(err) {
			t.Fatalf("the tombstoned %s survived: %v", name, err)
		}
	}
}

// A remote executioner rewriting a generated rule the control plane also has
// is not overwritten: the node keeps its version and returns it as pending.
func TestALocalRewriteOfAKnownGeneratedFileSurvivesAndReturns(t *testing.T) {
	dir := t.TempDir()
	mux, _ := syncEnv(t, dir)
	local := filepath.Join(dir, "dicts", "gen", "shared.txt")
	if err := os.MkdirAll(filepath.Dir(local), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(local, []byte("node version\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	snapshot := map[string]string{"dicts/gen/shared.txt": "control version\n"}
	digest := payloads.RulesDigest(toBytes(snapshot))
	reply := dispatch(t, mux, &Request{Message: &Request_Push{Push: pushOf(digest, snapshot)}})
	if reply.GetError() != "" {
		t.Fatalf("push error = %q", reply.GetError())
	}
	if got := readFile(t, local); got != "node version\n" {
		t.Fatalf("the local rewrite was overwritten: %q", got)
	}
	if len(reply.GetPending()) != 1 || reply.GetPending()[0].GetPath() != "dicts/gen/shared.txt" ||
		string(reply.GetPending()[0].GetData()) != "node version\n" {
		t.Fatalf("pending = %+v, want the local rewrite", reply.GetPending())
	}
	union := map[string]string{"dicts/gen/shared.txt": "node version\n"}
	if want := payloads.RulesDigest(toBytes(union)); reply.GetDigest() != want {
		t.Fatalf("reply digest = %q, want the on-disk version %q", reply.GetDigest(), want)
	}
}

// A 16 MiB pending file travels in several reply batches; the control plane
// queries until Reply.more clears, and the assembled bytes are complete.
func TestLargePendingIsReturnedInBatches(t *testing.T) {
	dir := t.TempDir()
	mux, _ := syncEnv(t, dir)
	body := strings.Repeat("z", 16<<20)
	local := filepath.Join(dir, "dicts", "gen", "big.txt")
	if err := os.MkdirAll(filepath.Dir(local), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(local, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	snapshot := map[string]string{"dicts/gen/control.txt": "control\n"}
	digest := payloads.RulesDigest(toBytes(snapshot))
	reply := dispatch(t, mux, &Request{Message: &Request_Push{Push: pushOf(digest, snapshot)}})
	if reply.GetError() != "" {
		t.Fatalf("push error = %q", reply.GetError())
	}
	assembled := map[string][]byte{}
	add := func(parts []*PendingFile) {
		size := 0
		for _, part := range parts {
			size += len(part.GetData())
		}
		if size > MaxPendingBatch {
			t.Fatalf("pending batch is %d bytes, over the %d-byte limit", size, MaxPendingBatch)
		}
		for _, part := range parts {
			if int64(len(assembled[part.GetPath()])) != part.GetOffset() {
				t.Fatalf("%s part arrives at offset %d, have %d", part.GetPath(), part.GetOffset(), len(assembled[part.GetPath()]))
			}
			assembled[part.GetPath()] = append(assembled[part.GetPath()], part.GetData()...)
		}
	}
	add(reply.GetPending())
	for batches := 1; reply.GetMore(); batches++ {
		if batches > 32 {
			t.Fatal("pending never cleared")
		}
		reply = dispatch(t, mux, &Request{Message: &Request_Query{Query: &Query{}}})
		if reply.GetError() != "" {
			t.Fatalf("query error = %q", reply.GetError())
		}
		add(reply.GetPending())
	}
	if got := string(assembled["dicts/gen/big.txt"]); got != body {
		t.Fatalf("assembled %d bytes, want %d", len(got), len(body))
	}
}

// A tombstone deletes exactly the named gen file; no unknown gen file may be
// removed by the mirror alone.
func TestATombstoneDeletesAComparisonGeneratedFile(t *testing.T) {
	dir := t.TempDir()
	mux, _ := syncEnv(t, dir)
	dead := filepath.Join(dir, "dicts", "gen", "dead.txt")
	if err := os.MkdirAll(filepath.Dir(dead), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dead, []byte("dead\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	snapshot := map[string]string{"dicts/gen/keep.txt": "keep\n"}
	digest := payloads.RulesDigest(toBytes(snapshot))
	push := pushOf(digest, snapshot)
	push.Removed = []string{"dicts/gen/dead.txt"}
	reply := dispatch(t, mux, &Request{Message: &Request_Push{Push: push}})
	if reply.GetError() != "" {
		t.Fatalf("push error = %q", reply.GetError())
	}
	if _, err := os.Stat(dead); !os.IsNotExist(err) {
		t.Fatalf("the tombstoned file survived: %v", err)
	}
	if len(reply.GetPending()) != 0 {
		t.Fatalf("pending = %v, want none", reply.GetPending())
	}
	// A tombstone naming an operator path is refused.
	bad := pushOf(digest, snapshot)
	bad.PushId = "bad-tombstone"
	bad.Removed = []string{"dicts/keep.txt"}
	if reply := dispatch(t, mux, &Request{Message: &Request_Push{Push: bad}}); !strings.Contains(reply.GetError(), "not a gen path") {
		t.Fatalf("reply = %+v, want a tombstone refusal", reply)
	}
}

// A digest mismatch refuses the snapshot before anything is written.
func TestAPushWithTheWrongDigestWritesNothing(t *testing.T) {
	dir := t.TempDir()
	mux, _ := syncEnv(t, dir)
	files := map[string]string{"dicts/gen/nope.txt": "nope\n"}
	reply := dispatch(t, mux, &Request{Message: &Request_Push{Push: pushOf("wrong", files)}})
	if reply.GetError() == "" {
		t.Fatal("a wrong digest was accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, "dicts", "gen", "nope.txt")); !os.IsNotExist(err) {
		t.Fatalf("a refused snapshot wrote a file: %v", err)
	}
}

// The node's own report directory is not part of a snapshot.
func TestAPushCannotWriteTheNodeReport(t *testing.T) {
	dir := t.TempDir()
	mux, _ := syncEnv(t, dir)
	files := map[string]string{".node/state.json": "{}"}
	digest := payloads.RulesDigest(toBytes(files))
	reply := dispatch(t, mux, &Request{Message: &Request_Push{Push: pushOf(digest, files)}})
	if !strings.Contains(reply.GetError(), "reserved") {
		t.Fatalf("reply = %+v, want a reserved-path refusal", reply)
	}
}

func toBytes(files map[string]string) map[string][]byte {
	out := make(map[string][]byte, len(files))
	for name, body := range files {
		out[name] = []byte(body)
	}
	return out
}
