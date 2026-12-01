package rules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	cfg "github.com/chainreactors/cyber/pkg/config"
	"gopkg.in/yaml.v3"
)

// The runtime surface the `rules` pseudo-command borrows. The brick is the
// owner of the rule directory and the engines, so the command asks it for the
// kinds it actually applies and for the write/apply/verdict cycle; the command
// keeps no list of its own (37 号 D1/D2).
const (
	// MaxGeneratedFileSize is one generated rule file's limit (37 号 D7).
	MaxGeneratedFileSize = 16 << 20
	// sidecarSuffix names the source sidecar written next to a generated file.
	sidecarSuffix = ".json"
)

var (
	ErrNotConfigured   = errors.New("the rules directory is not configured")
	ErrUnsupportedKind = errors.New("this kind is not applied by the node")
	ErrNoGeneratedFile = errors.New("only files under <kind>/gen/ can be changed this way")
)

// perCallKinds are the library kinds that are deliberately not hot-loaded:
// the executioner uses them for one call, with a flag that names a file in the
// session work directory. The command refuses them and names that usage.
var perCallKinds = map[string]string{
	"zombie-rules":  "zombie --pwdrule/--userrule <file in the session work directory>",
	"zombie-common": "zombie --pwdrule/--userrule <file in the session work directory>",
	"port":          "gogo --port-config <file>",
	"workflows":     "gogo -w <workflow file> or -W",
}

var generatedName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// BuiltinName is one built-in entry of a kind whose manifest the node knows.
type BuiltinName struct {
	Name  string `json:"name"`
	Lines int    `json:"lines,omitempty"`
}

// Kind is one rule kind the brick currently applies.
type Kind struct {
	ID         string        `json:"id"`
	Extensions []string      `json:"extensions"`
	Builtin    int           `json:"builtin"`
	Names      []BuiltinName `json:"names,omitempty"`
}

// Verdict is the node's synchronous answer after a write or removal.
type Verdict struct {
	Path            string `json:"path"`
	Kind            string `json:"kind"`
	State           string `json:"state"` // applied | pending | failed
	Reason          string `json:"reason,omitempty"`
	Lines           int    `json:"lines,omitempty"`
	Removed         bool   `json:"removed,omitempty"`
	RestoredBuiltin bool   `json:"restored_builtin,omitempty"`
}

// Runtime is the typed interface the `rules` command borrows with Use[Runtime].
type Runtime interface {
	Kinds() []Kind
	Put(ctx context.Context, kind, name string, content []byte, source *GeneratedBy) (Verdict, error)
	Remove(ctx context.Context, kind, name string) (Verdict, error)
	Get(kind, name string, builtin bool) (string, error)
	Status() State
}

var _ Runtime = (*Extension)(nil)

// Sync is the surface the node-side rules sync borrows: the command surface
// plus the directory it owns and a refresh before it replies. It is separate
// from Runtime so the model command keeps asking only for what it uses.
type Sync interface {
	Runtime
	// Directory is the instance rule directory the brick watches.
	Directory() string
	// Refresh applies a changed directory when the engines are idle and
	// returns the report the node writes to state.json.
	Refresh(ctx context.Context) State
}

var _ Sync = (*Extension)(nil)

// KindSpecs returns the kinds this brick applies, in a stable order. It is the
// one list the command reads; a later kind lands here when the brick learns it.
func kindCandidates() []Kind {
	return []Kind{
		{ID: kindFingers, Extensions: []string{".yaml", ".yml"}},
		{ID: kindPOCs, Extensions: []string{".yaml", ".yml"}},
		{ID: kindDicts, Extensions: []string{".txt"}},
		{ID: kindSprayRules, Extensions: []string{".rule"}},
		{ID: kindSprayCommon, Extensions: []string{".yaml", ".yml"}},
		{ID: kindExtract, Extensions: []string{".yaml", ".yml"}},
		{ID: kindProtonKeys, Extensions: []string{".yaml", ".yml"}},
		{ID: kindProtonSpray, Extensions: []string{".yaml", ".yml"}},
		{ID: kindProtonSprayProton, Extensions: []string{".yaml", ".yml"}},
		{ID: kindProtonFilters, Extensions: []string{".yaml", ".yml"}},
	}
}

// Kinds reports the applied kinds with the built-in counts the node started
// with. Dictionary names and line counts come with them (the model needs the
// names for `-d`); fingerprint and POC built-ins are only counted, because
// listing thousands of names belongs to a dedicated listing command.
func (e *Extension) Kinds() []Kind {
	e.mu.Lock()
	defer e.mu.Unlock()
	kinds := kindCandidates()
	if !e.ready() {
		return kinds
	}
	for i := range kinds {
		switch kinds[i].ID {
		case kindFingers:
			kinds[i].Builtin = e.builtin.Fingers
		case kindPOCs:
			kinds[i].Builtin = e.builtin.Pocs
		case kindDicts:
			kinds[i].Builtin = e.builtin.Dicts
			items, err := builtinDictItems(e.set.Resources.SprayConfig("spray_dict"))
			if err != nil {
				continue
			}
			for _, item := range items {
				kinds[i].Names = append(kinds[i].Names, BuiltinName{Name: item.Name, Lines: item.Lines})
			}
		default:
			items, err := e.builtinItemsFor(kinds[i].ID)
			if err != nil {
				continue
			}
			kinds[i].Builtin = len(items)
			// The large sets (proton templates, proton filters) are counted
			// only; one entry comes from `get --builtin`, the same rule the
			// fingerprint and POC built-ins follow.
			switch kinds[i].ID {
			case kindSprayRules, kindSprayCommon, kindExtract:
				for _, item := range items {
					name := item.Name
					if name == "" {
						name = item.ID
					}
					kinds[i].Names = append(kinds[i].Names, BuiltinName{Name: name, Lines: item.Lines})
				}
			}
		}
	}
	return kinds
}

// Put writes a generated file under <kind>/gen/, applies the directory, and
// reports the node's verdict. A scan in flight defers the apply: the file is
// on disk and the next scan call applies it (the brick's idle rule).
func (e *Extension) Put(ctx context.Context, kind, name string, content []byte, source *GeneratedBy) (Verdict, error) {
	path, err := generatedFilePath(kind, name)
	if err != nil {
		return Verdict{}, err
	}
	if len(content) > MaxGeneratedFileSize {
		return Verdict{}, fmt.Errorf("the file is larger than %d MiB", MaxGeneratedFileSize>>20)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.config.Dir == "" {
		return Verdict{}, ErrNotConfigured
	}
	if err := refuseSymlinkedGenerated(e.config.Dir, builtinKindID(kind)); err != nil {
		return Verdict{}, err
	}
	full := filepath.Join(e.config.Dir, filepath.FromSlash(path))
	var prev time.Time
	if info, statErr := os.Stat(full); statErr == nil {
		prev = info.ModTime()
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return Verdict{}, err
	}
	if err := writeFileAtomic(full, content); err != nil {
		return Verdict{}, err
	}
	moveForward(full, prev)
	if err := writeGeneratedSource(full, source); err != nil {
		return Verdict{}, err
	}
	e.refreshLocked(ctx)
	return e.verdictLocked(path, kind, false), nil
}

// Remove deletes a generated file and its source sidecar, applies the
// directory, and reports the verdict. Only <kind>/gen/ is addressable.
func (e *Extension) Remove(ctx context.Context, kind, name string) (Verdict, error) {
	path, err := generatedFilePath(kind, name)
	if err != nil {
		return Verdict{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.config.Dir == "" {
		return Verdict{}, ErrNotConfigured
	}
	if err := refuseSymlinkedGenerated(e.config.Dir, builtinKindID(kind)); err != nil {
		return Verdict{}, err
	}
	full := filepath.Join(e.config.Dir, filepath.FromSlash(path))
	if _, err := os.Stat(full); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Verdict{}, fmt.Errorf("%w: %s does not exist", ErrNoGeneratedFile, path)
		}
		return Verdict{}, err
	}
	restored := e.hasBuiltinLocked(kind, name)
	if err := os.Remove(full); err != nil {
		return Verdict{}, err
	}
	_ = os.Remove(full + sidecarSuffix)
	e.refreshLocked(ctx)
	verdict := e.verdictLocked(path, kind, true)
	verdict.RestoredBuiltin = restored
	return verdict, nil
}

// Get returns a rule's text: an instance file's first matching entry by
// default, or the built-in of that name when --builtin is set. An unknown name
// is an error, not an empty answer.
func (e *Extension) Get(kind, name string, builtin bool) (string, error) {
	// The name is an identity, not a path: built-in fingerprint names may
	// contain spaces or slashes, so the generated-file charset does not apply
	// here. The kind must be one the node applies; a per-call kind is refused
	// with its flag before the lookup.
	if usage, perCall := perCallKinds[kind]; perCall {
		return "", fmt.Errorf("%w: %s is used per call, not kept in the library: %s; supported: %s",
			ErrUnsupportedKind, kind, usage, strings.Join(addressableKindIDs(), ", "))
	}
	if !supportedKind(kind) {
		return "", fmt.Errorf("%w: %s (supported: %s)", ErrUnsupportedKind, kind, strings.Join(addressableKindIDs(), ", "))
	}
	if e.config.Dir == "" {
		return "", ErrNotConfigured
	}
	if !builtin {
		if content, ok := e.instanceContent(kind, name); ok {
			return content, nil
		}
	}
	if content, ok := e.builtinContent(kind, name); ok {
		return content, nil
	}
	return "", fmt.Errorf("no %s rule named %q", kind, name)
}

// Status returns the state the node would write, for `rules status`.
func (e *Extension) Status() State {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.stateLocked()
}

// Directory is the instance rule directory the brick watches.
func (e *Extension) Directory() string { return e.config.Dir }

// Refresh applies a changed directory when the engines are idle and returns
// the node's report.
func (e *Extension) Refresh(ctx context.Context) State {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.refreshLocked(ctx)
	return e.stateLocked()
}

// verdictLocked reads the record a just-finished apply left for path.
func (e *Extension) verdictLocked(path, kind string, removed bool) Verdict {
	verdict := Verdict{Path: path, Kind: kind, Removed: removed}
	if e.pending || len(e.inflight) > 0 {
		verdict.State = "pending"
		verdict.Reason = "a scan is running; the change applies before the next scan call"
		return verdict
	}
	if !e.ready() {
		verdict.State = "failed"
		verdict.Reason = reasonNoEngines
		return verdict
	}
	if removed {
		if failed := e.failedHandoffsLocked(kind); len(failed) > 0 {
			verdict.State = stateHandoffPending
			verdict.Reason = "the rule was removed; the hand-off did not complete: " +
				strings.Join(failed, ", ") + "; the node retries automatically when idle"
			return verdict
		}
		verdict.State = "applied"
		return verdict
	}
	record, ok := e.applied[path]
	if !ok {
		verdict.State = "failed"
		verdict.Reason = "the file was not applied"
		return verdict
	}
	verdict.State, verdict.Reason = record.State, record.Reason
	verdict.Lines = record.Lines
	if verdict.Lines == 0 {
		verdict.Lines = record.Parsed
	}
	// A consumer that did not take the change is not "applied": the rule is in
	// the library, but gogo/zombie still run the previous version until the
	// retry succeeds. The state file carries the same failure in `handoffs`.
	if record.State == stateApplied {
		if failed := e.failedHandoffsLocked(kind); len(failed) > 0 {
			verdict.State = stateHandoffPending
			verdict.Reason = "the rule is in the library; the hand-off did not complete: " +
				strings.Join(failed, ", ") + "; the node retries automatically when idle"
		}
	}
	return verdict
}

// failedHandoffsLocked lists the hand-offs this kind's change had to make and
// that have not succeeded yet.
func (e *Extension) failedHandoffsLocked(kind string) []string {
	var keys []string
	switch builtinKindID(kind) {
	case kindFingers:
		keys = []string{handoffGogoFingersKey, handoffZombieKey}
	case kindPOCs:
		keys = []string{handoffGogoPOCsKey, handoffZombieKey}
	default:
		return nil
	}
	var failed []string
	for _, key := range keys {
		if _, ok := e.handoffs[key]; ok {
			failed = append(failed, key)
		}
	}
	return failed
}

// generatedFilePath validates a generated entry and returns its library path.
func generatedFilePath(kind, name string) (string, error) {
	path, err := generatedFilePathForKind(kind, name)
	if err != nil {
		return "", err
	}
	switch kind {
	case kindFingers, kindPOCs, kindSprayCommon, kindExtract, kindProtonKeys, kindProtonSpray, kindProtonSprayProton, kindProtonFilters:
		return path + ".yaml", nil
	case kindDicts:
		return path + ".txt", nil
	case kindSprayRules:
		return path + ".rule", nil
	}
	return "", ErrUnsupportedKind
}

// supportedKind says whether the node applies a kind at all; Get uses it
// without applying the generated-file name charset.
func supportedKind(kind string) bool {
	for _, candidate := range kindCandidates() {
		if candidate.ID == kind {
			return true
		}
	}
	return false
}

// generatedFilePathForKind validates the kind and name, returning the path
// without its extension. Get does not use it: a built-in name is an identity,
// not a generated-file name.
func generatedFilePathForKind(kind, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || !generatedName.MatchString(name) {
		return "", errors.New("the name must use letters, digits, dot, underscore or hyphen")
	}
	if usage, perCall := perCallKinds[kind]; perCall {
		return "", fmt.Errorf("%w: %s is used per call, not kept in the library: %s; supported: %s",
			ErrUnsupportedKind, kind, usage, strings.Join(addressableKindIDs(), ", "))
	}
	if !supportedKind(kind) {
		return "", fmt.Errorf("%w: %s (supported: %s)", ErrUnsupportedKind, kind, strings.Join(addressableKindIDs(), ", "))
	}
	return kind + "/gen/" + name, nil
}

// addressableKindIDs lists what the command can write and read: the runtime
// kinds plus the proton routes, which are one kind in the library and three
// addressable directories in the command.
func addressableKindIDs() []string {
	ids := make([]string, 0, len(kindCandidates()))
	for _, candidate := range kindCandidates() {
		ids = append(ids, candidate.ID)
	}
	return ids
}

// templateNodes lists a template list's items, or the single mapping itself.
func templateNodes(document *yaml.Node) []*yaml.Node {
	if len(document.Content) == 0 {
		return nil
	}
	root := document.Content[0]
	if root.Kind == yaml.SequenceNode {
		return root.Content
	}
	return []*yaml.Node{root}
}

func writeGeneratedSource(full string, source *GeneratedBy) error {
	if source == nil {
		if err := os.Remove(full + sidecarSuffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := json.MarshalIndent(source, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(full+sidecarSuffix, append(data, '\n'))
}

// hasBuiltinLocked says whether the node started with a rule of this name.
func (e *Extension) hasBuiltinLocked(kind, name string) bool {
	if !e.ready() {
		return false
	}
	switch kind {
	case kindDicts:
		items, err := builtinDictItems(e.set.Resources.SprayConfig("spray_dict"))
		if err != nil {
			return false
		}
		for _, item := range items {
			if item.Name == name {
				return true
			}
		}
		return false
	case kindFingers:
		var wanted = name
		for _, key := range []string{"http", "socket"} {
			var fingers []struct {
				Name string `json:"name"`
			}
			if err := json.Unmarshal(e.set.Resources.GogoConfig(key), &fingers); err != nil {
				continue
			}
			for _, finger := range fingers {
				if finger.Name == wanted {
					return true
				}
			}
		}
	case kindPOCs:
		var document yaml.Node
		if err := yaml.Unmarshal(e.set.Resources.GogoConfig("neutron"), &document); err != nil {
			return false
		}
		for _, item := range templateNodes(&document) {
			var doc struct {
				ID string `yaml:"id"`
			}
			if item.Decode(&doc) == nil && strings.EqualFold(strings.TrimSpace(doc.ID), name) {
				return true
			}
		}
	default:
		items, err := e.builtinItemsFor(kind)
		if err != nil {
			return false
		}
		for _, item := range items {
			if item.Name == name || item.ID == name {
				return true
			}
		}
	}
	return false
}

// instanceContent finds an instance file whose parsed entries name the rule.
func (e *Extension) instanceContent(kind, name string) (string, bool) {
	root := filepath.Join(e.config.Dir, kind)
	// The command addresses proton by route; the files carry the library kind.
	fileKind := builtinKindID(kind)
	var content string
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || content != "" || entry.IsDir() || strings.HasPrefix(entry.Name(), ".") || !acceptedFile(fileKind, entry.Name()) {
			return nil
		}
		rel, relErr := filepath.Rel(e.config.Dir, path)
		if relErr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if kind == kindDicts {
			if dictName(rel) == name {
				if data, readErr := os.ReadFile(path); readErr == nil {
					content = string(data)
				}
			}
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil
		}
		read, parseErr := parse(rel, data)
		if parseErr != nil {
			return nil
		}
		if entryMatches(read, name) || nameInParsed(kind, read, name) {
			content = string(data)
		}
		return nil
	})
	return content, content != ""
}

func entryMatches(read parsed, name string) bool {
	for _, tpl := range read.pocs {
		if tpl != nil && strings.EqualFold(strings.TrimSpace(tpl.Id), name) {
			return true
		}
	}
	for _, finger := range read.fingers {
		if finger != nil && finger.Name == name {
			return true
		}
	}
	return false
}

// builtinContent renders one built-in rule as text.
func (e *Extension) builtinContent(kind, name string) (string, bool) {
	if !e.ready() {
		return "", false
	}
	switch kind {
	case kindDicts:
		var dicts map[string]string
		if err := yaml.Unmarshal(e.set.Resources.SprayConfig("spray_dict"), &dicts); err != nil {
			return "", false
		}
		if content, ok := dicts[name+".txt"]; ok {
			return content, true
		}
		if content, ok := dicts[name]; ok {
			return content, true
		}
	case kindFingers:
		for _, key := range []string{"http", "socket"} {
			var fingers []map[string]any
			if len(e.set.Resources.GogoConfig(key)) == 0 || json.Unmarshal(e.set.Resources.GogoConfig(key), &fingers) != nil {
				continue
			}
			for _, finger := range fingers {
				if finger["name"] != name {
					continue
				}
				if empty, ok := finger["Attributes"].(map[string]any); ok && len(empty) == 0 {
					delete(finger, "Attributes")
				}
				out, err := yaml.Marshal([]any{finger})
				if err != nil {
					return "", false
				}
				return string(out), true
			}
		}
	case kindPOCs:
		var document yaml.Node
		if err := yaml.Unmarshal(e.set.Resources.GogoConfig("neutron"), &document); err != nil {
			return "", false
		}
		for _, item := range templateNodes(&document) {
			var doc struct {
				ID string `yaml:"id"`
			}
			if item.Decode(&doc) != nil || !strings.EqualFold(strings.TrimSpace(doc.ID), name) {
				continue
			}
			out, err := yaml.Marshal(item)
			if err != nil {
				return "", false
			}
			return string(out), true
		}
	}
	if text, ok := e.builtinText(kind, name); ok {
		return text, true
	}
	return "", false
}

// nameInParsed matches the spray-family and proton identities; the
// fingerprint/POC shapes keep entryMatches. The command addresses proton by
// its routed kind, the parsed file reports the library kind.
func nameInParsed(kind string, read parsed, name string) bool {
	for _, candidate := range namesOfParsed(builtinKindID(kind), read) {
		if candidate == name {
			return true
		}
	}
	return false
}

// DefaultNodeID is the node identity the scan process reports: the engine's
// configured default when a host set it, otherwise the --node-id the node was
// started with (the scan node CLI passes it there; cfg.DefaultNodeID is not
// populated on that path). An absent id stays empty, never guessed.
func DefaultNodeID() string {
	if id := strings.TrimSpace(cfg.DefaultNodeID); id != "" {
		return id
	}
	for i, arg := range os.Args {
		if arg == "--node-id" && i+1 < len(os.Args) {
			return strings.TrimSpace(os.Args[i+1])
		}
		if strings.HasPrefix(arg, "--node-id=") {
			return strings.TrimSpace(strings.TrimPrefix(arg, "--node-id="))
		}
	}
	return ""
}

// GeneratedByFrom returns the source block the command can substantiate from
// the session environment and the run identity; missing fields stay empty.
func GeneratedByFrom(env []string, workDir string, node string) *GeneratedBy {
	values := map[string]string{}
	for _, item := range env {
		if key, value, ok := strings.Cut(item, "="); ok {
			values[key] = value
		}
	}
	source := &GeneratedBy{
		Project: strings.TrimSpace(values["ZRCIN_PROJECT"]),
		Intent:  strings.TrimSpace(values["ZRCIN_SELF"]),
		Node:    strings.TrimSpace(node),
		At:      time.Now().UTC().Format(time.RFC3339),
	}
	if data, err := os.ReadFile(filepath.Join(workDir, ".zrcin", "identity.json")); err == nil {
		var id struct {
			ProjectID string `json:"project_id"`
			IntentID  string `json:"intent_id"`
			RunID     string `json:"run_id"`
		}
		if json.Unmarshal(data, &id) == nil {
			if source.Project == "" {
				source.Project = strings.TrimSpace(id.ProjectID)
			}
			if source.Intent == "" {
				source.Intent = strings.TrimSpace(id.IntentID)
			}
			source.Run = strings.TrimSpace(id.RunID)
		}
	}
	if source.Project == "" && source.Intent == "" && source.Run == "" && source.Node == "" {
		return nil
	}
	return source
}
