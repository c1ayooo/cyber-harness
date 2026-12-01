// Package rulesync is the node side of the 4zrcin.RulesSync sidecar (ticket
// 15): the control plane's instance rule library is mirrored into this node's
// rules directory, and a query answers with the node's digest and the brick's
// state report. It borrows the brick's Sync surface, so nothing here applies
// rules itself or owns the directory.
//
// Wire shape: the Hub forwards one ProtocolMessage to the named node; one
// push may travel as several chunks, each at most MaxMessage, and the node
// writes nothing until the assembled snapshot matches the push digest.
package rulesync

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/chainreactors/cyber/aop"
	"github.com/chainreactors/cyber/aop/payloads"
	"github.com/chainreactors/cyber/core/extension"
	rules "github.com/chainreactors/cyber/exts/4zrules"
)

const (
	// MaxMessage is one wire message's raw budget. The caller splits the
	// snapshot across messages; a single file may also be split at these
	// boundaries, so the 16 MiB single-file limit still travels.
	MaxMessage = 4 << 20
	// MaxFile is one instance rule file's limit, the same as the library's.
	MaxFile = 16 << 20
	// MaxSnapshot bounds the assembled snapshot held in memory for one push.
	MaxSnapshot = 64 << 20
	// MaxPendingBatch bounds one reply's pending payload. A larger pending
	// file is split across queries (Reply.more), so the 8 MiB AOP read limit
	// stays untouched.
	MaxPendingBatch = 4 << 20
	maxChunks       = 1024
)

// Extension serves the rules sync namespace for one node.
type Extension struct {
	mu      sync.Mutex
	runtime rules.Sync
	pushes  map[string]*pushBuffer
	// outbox is the rest of the pending files after the batch just sent; the
	// control plane queries until it is empty.
	outbox [][]*PendingFile
}

type pushBuffer struct {
	digest  string
	chunks  int32
	replace bool
	removed map[string]bool
	slices  map[string][]*FileSlice
	seen    map[int32]bool
	bytes   int64
}

// New builds the extension; the brick is borrowed during Load.
func New() *Extension { return &Extension{pushes: map[string]*pushBuffer{}} }

func (e *Extension) Load(scope *extension.Scope) error {
	runtime, err := extension.Use[rules.Sync](scope)
	if err != nil {
		return err
	}
	e.runtime = runtime
	binding := aop.Shared(&ProtocolMessage{}, func(ctx context.Context, envelope *aop.Envelope, message proto.Message, send aop.SendFunc) error {
		value, ok := message.(*ProtocolMessage)
		if !ok {
			return fmt.Errorf("rules sync: unexpected message %T", message)
		}
		request := value.GetRequest()
		if request == nil {
			return nil // Reply is outbound-only; ignore if echoed back.
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		var reply *Reply
		switch {
		case request.GetQuery() != nil:
			reply = e.query(ctx)
		case request.GetPush() != nil:
			reply = e.push(ctx, request.GetPush())
		default:
			reply = e.failure("rules sync request is empty")
		}
		return e.send(envelope.GetId(), send, reply)
	})
	return extension.Add(scope, binding)
}

// Close drops any incomplete push; the brick and engines belong to the graph.
func (e *Extension) Close(context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.pushes = map[string]*pushBuffer{}
	e.outbox = nil
	return nil
}

func (e *Extension) query(ctx context.Context) *Reply {
	files, err := readDirectory(e.runtime.Directory())
	if err != nil {
		return e.failure(err.Error())
	}
	state := e.runtime.Refresh(ctx)
	pending, more := e.takePending()
	return e.reply(payloads.RulesDigest(files), state, pending, nil, more)
}

func (e *Extension) push(ctx context.Context, push *Push) *Reply {
	if push.GetChunks() < 1 || push.GetChunks() > maxChunks {
		return e.failure(fmt.Sprintf("rules sync: chunk count %d is out of range", push.GetChunks()))
	}
	if push.GetChunk() < 0 || push.GetChunk() >= push.GetChunks() {
		return e.failure(fmt.Sprintf("rules sync: chunk %d is out of range", push.GetChunk()))
	}
	if push.GetPushId() == "" {
		return e.failure("rules sync: push id is required")
	}
	if size := proto.Size(push); size > MaxMessage {
		return e.failure(fmt.Sprintf("rules sync: message is %d bytes, over the %d-byte limit", size, MaxMessage))
	}
	buffer := e.pushes[push.GetPushId()]
	if buffer == nil {
		// One control plane pushes at a time; a new push id abandons any
		// incomplete snapshot instead of holding it until the cap.
		e.pushes = map[string]*pushBuffer{}
		buffer = &pushBuffer{
			digest: push.GetDigest(), chunks: push.GetChunks(), replace: push.GetReplace(),
			removed: map[string]bool{}, slices: map[string][]*FileSlice{}, seen: map[int32]bool{},
		}
		e.pushes[push.GetPushId()] = buffer
	} else if buffer.digest != push.GetDigest() || buffer.chunks != push.GetChunks() {
		e.drop(push.GetPushId())
		return e.failure("rules sync: chunks disagree on the push digest or count")
	}
	if buffer.seen[push.GetChunk()] {
		e.drop(push.GetPushId())
		return e.failure(fmt.Sprintf("rules sync: chunk %d arrived twice", push.GetChunk()))
	}
	for _, name := range push.GetRemoved() {
		clean, err := cleanPath(name)
		if err != nil {
			e.drop(push.GetPushId())
			return e.failure(err.Error())
		}
		if !generatedPath(clean) {
			e.drop(push.GetPushId())
			return e.failure(fmt.Sprintf("rules sync: %q is not a gen path", name))
		}
		buffer.removed[clean] = true
	}
	for _, slice := range push.GetFiles() {
		clean, err := cleanPath(slice.GetPath())
		if err != nil {
			e.drop(push.GetPushId())
			return e.failure(err.Error())
		}
		if slice.GetOffset() < 0 || int64(len(slice.GetData())) > MaxFile ||
			slice.GetTotalSize() < 0 || slice.GetTotalSize() > MaxFile {
			e.drop(push.GetPushId())
			return e.failure(fmt.Sprintf("rules sync: %s exceeds the single-file limits", clean))
		}
		buffer.bytes += int64(len(slice.GetData()))
		if buffer.bytes > MaxSnapshot {
			e.drop(push.GetPushId())
			return e.failure(fmt.Sprintf("rules sync: snapshot exceeds %d bytes", MaxSnapshot))
		}
		if slice.GetPath() != clean {
			e.drop(push.GetPushId())
			return e.failure(fmt.Sprintf("rules sync: path %q is not clean", slice.GetPath()))
		}
		buffer.slices[clean] = append(buffer.slices[clean], slice)
	}
	buffer.seen[push.GetChunk()] = true
	if len(buffer.seen) < int(buffer.chunks) {
		return &Reply{Node: rules.DefaultNodeID(), Chunk: push.GetChunk()}
	}

	files, err := assemble(buffer)
	if err != nil {
		e.drop(push.GetPushId())
		return e.failure(err.Error())
	}
	digest := payloads.RulesDigest(files)
	if digest != buffer.digest {
		e.drop(push.GetPushId())
		return e.failure("rules sync: assembled snapshot digest does not match the push digest")
	}
	removed := sortedNames(buffer.removed)
	overridden, err := e.writeSnapshot(files, buffer.replace, removed)
	if err != nil {
		e.drop(push.GetPushId())
		return e.failure(err.Error())
	}
	delete(e.pushes, push.GetPushId())
	state := e.runtime.Refresh(ctx)
	written, err := readDirectory(e.runtime.Directory())
	if err != nil {
		return e.failure(err.Error())
	}
	pending, err := pendingGenFiles(written, files, buffer.removed, overridden)
	if err != nil {
		return e.failure(err.Error())
	}
	expected := written
	if len(pending) > 0 {
		expected = make(map[string][]byte, len(files)+len(pending))
		for name, data := range files {
			expected[name] = data
		}
		for _, file := range pending {
			expected[file.GetPath()] = file.GetData()
		}
	}
	actual := payloads.RulesDigest(written)
	if actual != payloads.RulesDigest(expected) {
		return e.failure("rules sync: the node's library digest did not settle on the pushed digest")
	}
	e.outbox = batchPending(pending)
	batch, more := e.takePending()
	return e.reply(actual, state, batch, &push.Chunk, more)
}

// takePending pops one bounded batch from the outbox.
func (e *Extension) takePending() ([]*PendingFile, bool) {
	if len(e.outbox) == 0 {
		return nil, false
	}
	batch := e.outbox[0]
	e.outbox = e.outbox[1:]
	return batch, len(e.outbox) > 0
}

// batchPending splits whole pending files into reply-sized batches. A file
// larger than one batch travels as several offset-carrying parts across
// replies.
func batchPending(files []*PendingFile) [][]*PendingFile {
	const partSize = 1 << 20
	var parts []*PendingFile
	for _, file := range files {
		data := file.GetData()
		if len(data) == 0 {
			parts = append(parts, &PendingFile{Path: file.GetPath()})
			continue
		}
		for offset := 0; offset < len(data); offset += partSize {
			end := offset + partSize
			if end > len(data) {
				end = len(data)
			}
			parts = append(parts, &PendingFile{
				Path: file.GetPath(), Data: data[offset:end], Offset: int64(offset), TotalSize: int64(len(data)),
			})
		}
	}
	var batches [][]*PendingFile
	var current []*PendingFile
	bytes := 0
	for _, part := range parts {
		size := len(part.GetData())
		if len(current) > 0 && bytes+size > MaxPendingBatch {
			batches = append(batches, current)
			current, bytes = nil, 0
		}
		current = append(current, part)
		bytes += size
	}
	if len(current) > 0 {
		batches = append(batches, current)
	}
	return batches
}

// assemble joins slices into whole files and checks every file's declared
// size and contiguous offsets.
func assemble(buffer *pushBuffer) (map[string][]byte, error) {
	files := make(map[string][]byte, len(buffer.slices))
	for name, slices := range buffer.slices {
		sort.Slice(slices, func(i, j int) bool { return slices[i].Offset < slices[j].Offset })
		var data []byte
		var total int64
		for _, slice := range slices {
			if slice.GetOffset() != total {
				return nil, fmt.Errorf("rules sync: %s has a gap at offset %d", name, total)
			}
			total += int64(len(slice.GetData()))
			if total > MaxFile {
				return nil, fmt.Errorf("rules sync: %s exceeds %d bytes", name, MaxFile)
			}
			data = append(data, slice.GetData()...)
		}
		if total != slices[0].GetTotalSize() {
			return nil, fmt.Errorf("rules sync: %s is %d bytes, the sender declared %d", name, total, slices[0].GetTotalSize())
		}
		files[name] = data
	}
	return files, nil
}

// writeSnapshot writes every file atomically with its modification time moved
// strictly forward. With replace it mirrors the operator area (files outside
// "gen/" that the snapshot does not name are removed), while "gen/" is
// governed by tombstones: exactly the removed paths go, and unknown generated
// files stay for Reply.pending.
func (e *Extension) writeSnapshot(files map[string][]byte, replace bool, removed []string) (map[string]bool, error) {
	dir := e.runtime.Directory()
	if dir == "" {
		return nil, fmt.Errorf("rules sync: the bricks rules directory is not configured")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	existing, err := readDirectory(dir)
	if err != nil {
		return nil, err
	}
	removedSet := make(map[string]bool, len(removed))
	for _, name := range removed {
		removedSet[name] = true
	}
	overridden := map[string]bool{}
	for _, name := range sortedNames(files) {
		if current, ok := existing[name]; ok && bytes.Equal(current, files[name]) {
			continue
		}
		if generatedPath(name) && !removedSet[name] {
			if _, local := existing[name]; local {
				// A remote executioner rewrote a generated rule the control
				// plane also has: keep the node's version and return it as
				// pending instead of silently overwriting it.
				overridden[name] = true
				continue
			}
		}
		full := filepath.Join(dir, filepath.FromSlash(name))
		prev, err := modificationTime(full)
		if err != nil {
			return nil, err
		}
		if err := writeFileAtomic(full, files[name]); err != nil {
			return nil, err
		}
		moveForward(full, prev)
	}
	if !replace {
		return overridden, nil
	}
	existing, err = readDirectory(dir)
	if err != nil {
		return nil, err
	}
	for _, name := range removed {
		if _, exists := existing[name]; !exists {
			continue
		}
		if err := os.Remove(filepath.Join(dir, filepath.FromSlash(name))); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
	}
	for _, name := range sortedNames(existing) {
		if _, kept := files[name]; kept {
			continue
		}
		if generatedPath(name) {
			// Unknown generated content belongs to the node until 16 returns
			// it; only a tombstone may delete a "gen/" file.
			continue
		}
		if err := os.Remove(filepath.Join(dir, filepath.FromSlash(name))); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
	}
	return overridden, nil
}

// pendingGenFiles lists the "gen/" files on the node that the snapshot did not
// name and no tombstone removed: the remote-generated rules to return in
// Reply.pending. Source sidecars are ordinary files under the same rule.
func pendingGenFiles(existing, snapshot map[string][]byte, removed, overridden map[string]bool) ([]*PendingFile, error) {
	var pending []*PendingFile
	for _, name := range sortedNames(existing) {
		if !generatedPath(name) || removed[name] {
			continue
		}
		if _, known := snapshot[name]; known && !overridden[name] {
			continue
		}
		pending = append(pending, &PendingFile{Path: name, Data: existing[name], TotalSize: int64(len(existing[name]))})
	}
	return pending, nil
}

// generatedPath reports a <kind>/gen/ path, the only area a remote node may
// create without the control plane knowing.
func generatedPath(name string) bool {
	parts := strings.Split(name, "/")
	return len(parts) >= 3 && parts[1] == "gen"
}

func (e *Extension) reply(digest string, state rules.State, pending []*PendingFile, chunk *int32, more bool) *Reply {
	report, err := json.Marshal(state)
	if err != nil {
		return e.failure(fmt.Sprintf("rules sync: encode state: %v", err))
	}
	reply := &Reply{Node: rules.DefaultNodeID(), Digest: digest, State: report, Pending: pending, Complete: chunk != nil, More: more}
	if chunk != nil {
		reply.Chunk = *chunk
	}
	return reply
}

func (e *Extension) failure(text string) *Reply {
	return &Reply{Node: rules.DefaultNodeID(), Error: text}
}

func (e *Extension) send(replyTo string, send aop.SendFunc, reply *Reply) error {
	envelope, err := aop.Wrap(aop.EnvelopeID(), replyTo, &ProtocolMessage{
		Message: &ProtocolMessage_Reply{Reply: reply},
	})
	if err != nil {
		return err
	}
	return send(envelope)
}

func (e *Extension) drop(id string) { delete(e.pushes, id) }

// cleanPath accepts one slash path relative to the rules directory. ".node/"
// is the node's own report location and is never part of a snapshot.
func cleanPath(name string) (string, error) {
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "\\") {
		return "", fmt.Errorf("rules sync: %q is not a relative slash path", name)
	}
	clean := path.Clean(name)
	if clean != name || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("rules sync: %q is not a clean path", name)
	}
	if clean == ".node" || strings.HasPrefix(clean, ".node/") {
		return "", fmt.Errorf("rules sync: %q is reserved for the node's own report", name)
	}
	return clean, nil
}

// readDirectory reads the instance library the way the digest defines it:
// every regular file under dir, slash paths, ".node/" excluded.
func readDirectory(dir string) (map[string][]byte, error) {
	files := map[string][]byte{}
	if dir == "" {
		return files, nil
	}
	err := filepath.WalkDir(dir, func(current string, entry fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) && current == dir {
				return nil
			}
			return err
		}
		rel, err := filepath.Rel(dir, current)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if entry.IsDir() {
			if rel == ".node" {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(current)
		if err != nil {
			return err
		}
		files[rel] = data
		return nil
	})
	if os.IsNotExist(err) {
		return files, nil
	}
	return files, err
}

func modificationTime(path string) (time.Time, error) {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return info.ModTime(), nil
}

// moveForward makes the rewritten file's mtime strictly newer than prev, so
// the brick's directory signature sees a same-size rewrite.
func moveForward(path string, prev time.Time) {
	if prev.IsZero() {
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		return
	}
	next := prev.Add(time.Second)
	if info.ModTime().Before(next) {
		_ = os.Chtimes(path, next, next)
	}
}

// writeFileAtomic replaces a file whole: a reader sees the old content or the
// new one, never a partial write.
func writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func sortedNames[V any](m map[string]V) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
