package rules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	sdkgo "github.com/chainreactors/sdk/gogo"
	sdktypes "github.com/chainreactors/sdk/pkg/types"
	sdkzombie "github.com/chainreactors/sdk/zombie"
	spraypkg "github.com/chainreactors/spray/pkg"
	"gopkg.in/yaml.v3"
)

// NodeDir is where the brick writes back, inside the rules directory. The
// console reads it and never writes it.
const NodeDir = ".node"

// brickVersion is the state file's shape.
const brickVersion = 4

// What the node did with one instance file.
const (
	stateApplied        = "applied"
	stateFailed         = "failed"
	stateHandoffPending = "handoff_pending"
)

// The kinds of rule file, named by their top-level directory.
const (
	kindFingers = "fingers"
	kindPOCs    = "pocs"
	kindDicts   = "dicts"
)

// kindOrder is every directory the brick applies, in the order the signature
// walks them. Proton is one status kind whose files live in three routed
// subdirectories; proton-filters has no command-addressable identity.
var kindOrder = []string{
	kindFingers, kindPOCs, kindDicts,
	kindSprayRules, kindSprayCommon, kindExtract,
	kindProton, kindProtonFilters,
}

const (
	reasonNoEngines = "the node has no scanner engines"
	// keepsPrevious ends the reason of a rewrite the engines refused: what
	// was running goes on running.
	keepsPrevious = "; the node keeps running the previous version"
)

// FileState is one file's record as the console reads it.
type FileState struct {
	Path        string       `json:"path"`
	Kind        string       `json:"kind"`
	Source      string       `json:"source,omitempty"`
	State       string       `json:"state"`
	Reason      string       `json:"reason,omitempty"`
	GeneratedBy *GeneratedBy `json:"generated_by,omitempty"`
	// Lines is the entry count for a dictionary (its non-empty lines).
	Lines    int `json:"lines,omitempty"`
	Parsed   int `json:"parsed,omitempty"`
	Compiled int `json:"compiled,omitempty"`
}

// GeneratedBy is the source block a generated file carries in the sidecar
// next to it (<path>.json). The rules command writes it; the brick passes it
// through when it is there and omits it otherwise.
type GeneratedBy struct {
	Project string `json:"project,omitempty"`
	Intent  string `json:"intent,omitempty"`
	Run     string `json:"run,omitempty"`
	Node    string `json:"node,omitempty"`
	At      string `json:"at,omitempty"`
}

// fileRecord is a file state plus what the brick needs to change it.
type fileRecord struct {
	FileState
	// Digest is the file the record describes; a rewrite is a new digest.
	Digest string
	// Loaded is true while a version of the file is in the engines.
	Loaded bool
	// source is the text of the loaded version, so a refused rewrite can put
	// it back from a fresh parse.
	source string
	// ids and names are what the loaded version holds in the engines, and
	// what taking it out removes.
	ids   []string
	names []string
}

// changes records which engine sets a pass moved. A fingerprint change needs
// the sdk fingers engine reloaded; a POC change does not. Both have to reach
// gogo, which keeps its own copies of what the engines held at Init, so the
// pass hands over only what changed, once.
type changes struct {
	fingers bool
	pocs    bool
}

// The three hand-offs are function variables so a test can inject a failure;
// production values call the typed SDK methods.
var (
	handoffGogoFingers = func(e *sdkgo.Engine) error { return e.ReapplyFingers() }
	handoffGogoPOCs    = func(e *sdkgo.Engine) error { return e.ReapplyNeutron() }
	handoffZombie      = func(e *sdkzombie.Engine, ctx context.Context) error { return e.ReloadRules(ctx) }
)

const (
	handoffGogoFingersKey = "gogo_fingers"
	handoffGogoPOCsKey    = "gogo_pocs"
	handoffZombieKey      = "zombie"
)

// handoffRetryInterval is the first retry delay after a failed hand-off; the
// delay doubles on every failed retry up to handoffRetryMax. It is a variable
// so a test can observe the backoff without waiting half a minute.
var handoffRetryInterval = 30 * time.Second

const handoffRetryMax = 5 * time.Minute

// Counts is how many rules of each kind a node runs. The keys are the
// library's kind directories, the same names the state file's files[].kind and
// the built-in manifests use.
type Counts struct {
	Fingers       int `json:"fingers"`
	Pocs          int `json:"pocs"`
	Dicts         int `json:"dicts"`
	SprayRules    int `json:"spray-rules"`
	SprayCommon   int `json:"spray-common"`
	Extract       int `json:"extract"`
	Proton        int `json:"proton"`
	ProtonFilters int `json:"proton-filters"`
}

// State is what the brick writes back for the console (4zrcin docs/rules.md).
// It reports what the node did: a file counts as applied only once the
// engines accepted it.
type State struct {
	Brick     int       `json:"brick"`
	UpdatedAt time.Time `json:"updated_at"`
	Available bool      `json:"available"`
	Reason    string    `json:"reason,omitempty"`
	Pending   bool      `json:"pending"`
	Error     string    `json:"error,omitempty"`
	Builtin   Counts    `json:"builtin"`
	// FallbackKinds lists kinds whose built-in content came from a library's
	// embedded fallback rather than generated resources. None do today.
	FallbackKinds []string                `json:"fallback_kinds"`
	Handoffs      map[string]HandoffState `json:"handoffs"`
	Files         []FileState             `json:"files"`
}

// HandoffState is one consumer that did not take a change the engines
// accepted. The brick retries it on the next idle pass and clears it when the
// consumer takes the change.
type HandoffState struct {
	Error string    `json:"error"`
	At    time.Time `json:"at"`
}

// parsed is one instance file read into the types its kind needs.
type parsed struct {
	pocs        []*sdktypes.Template
	fingers     sdktypes.Fingers
	dicts       []string
	sprayRules  []parsedSprayRules
	sprayCommon []parsedSprayCommon
	extracts    []parsedExtract
	protons     []parsedProton
	filterExts  []string
	filterDirs  []string
}

// ready reports whether the set carries the engines the brick mutates.
func (e *Extension) ready() bool {
	return e.set != nil && e.set.Resources != nil && e.set.Fingers != nil && e.set.Neutron != nil
}

// refreshLocked applies the directory if it changed and the engines are idle.
func (e *Extension) refreshLocked(ctx context.Context) {
	signature, files, err := signature(e.config.Dir)
	if err != nil {
		if e.errText != err.Error() {
			e.errText = err.Error()
			e.logger.Warnf("rules: read %s: %v", e.config.Dir, err)
			e.writeStateLocked()
		}
		return
	}
	if e.known && signature == e.signature && e.errText == "" && len(e.handoffs) == 0 {
		// A stale pending flag can outlive the scan it was set for; with no
		// change and no hand-off left there is nothing to wait for.
		if e.pending {
			e.pending = false
			e.writeStateLocked()
		}
		return
	}
	e.errText = ""
	if len(e.inflight) > 0 {
		if !e.pending {
			e.pending = true
			e.writeStateLocked()
		}
		return
	}
	if e.known && signature == e.signature && e.errText == "" {
		wasPending := e.pending
		e.pending = false
		changed := e.retryHandoffsLocked(ctx, nil)
		if changed || wasPending {
			e.writeStateLocked()
		}
		return
	}
	e.applyLocked(ctx, signature, files)
}

// applyLocked makes the engines hold what the directory says. Each changed
// file is read before anything is taken out, so a file that does not parse
// costs nothing; what was running goes back in. One file failing does not
// stop the others, and a failed file is not tried again until it changes.
func (e *Extension) applyLocked(ctx context.Context, signature string, files map[string]string) {
	e.signature, e.known, e.pending = signature, true, false
	if !e.ready() {
		e.writeStateLocked()
		return
	}
	var changed changes
	var applied []string
	for _, path := range sortedKeys(files) {
		kind := kindOf(path)
		if kind == "" {
			continue
		}
		record, seen := e.applied[path]
		if seen && record.Digest == files[path] {
			continue
		}
		previous := record
		if !seen {
			record = fileRecord{FileState: FileState{Path: path, Kind: kind}}
		}
		record.Digest = files[path]
		record.State, record.Reason, record.Parsed, record.Compiled = "", "", 0, 0
		record.Lines = 0
		record.Source = sourceOf(path)
		record.GeneratedBy = readGeneratedBy(e.config.Dir, path)

		full := filepath.Join(e.config.Dir, filepath.FromSlash(path))
		if info, statErr := os.Stat(full); statErr == nil && info.Size() > MaxGeneratedFileSize {
			// Oversized instance files are never read; a version that was
			// already running goes back in, the same as any refused rewrite.
			err := fmt.Errorf("the file is larger than %d MiB", MaxGeneratedFileSize>>20)
			e.refuse(previous, &record, err, &changed)
			e.applied[path] = record
			continue
		}
		content, err := os.ReadFile(full)
		var read parsed
		if err == nil {
			read, err = parse(path, content)
		}
		e.takeOut(previous, &changed)
		if err == nil {
			err = e.putIn(path, content, &read, &record, &changed)
		}
		if err != nil {
			e.refuse(previous, &record, err, &changed)
		} else {
			applied = append(applied, path)
		}
		e.applied[path] = record
	}
	for path, record := range e.applied {
		if _, exists := files[path]; exists {
			continue
		}
		e.takeOut(record, &changed)
		delete(e.applied, path)
	}
	fingersReloaded := false
	if changed.fingers {
		if err := e.set.Fingers.Reload(ctx); err != nil {
			e.logger.Warnf("rules: reload fingers: %v", err)
			e.failFingers(applied, err)
		} else {
			fingersReloaded = true
		}
	}
	if e.set.Index != nil {
		e.set.Index.BuildWithFingers(e.set.Fingers.Fingers(), e.set.Fingers.Aliases(), e.set.Neutron.Get())
	}
	attempted := e.handoffLocked(ctx, changed, fingersReloaded)
	e.retryHandoffsLocked(ctx, attempted)
	e.writeStateLocked()
}

// handoffLocked hands a changed set to the consumers that keep their own copy
// of what the sdk engines hold: gogo (fingerprints and POCs) and zombie (rules
// and templates). It is the single place these calls live; a failure is kept
// in e.handoffs, shown in the state file, and retried on the next idle pass.
func (e *Extension) handoffLocked(ctx context.Context, changed changes, fingersReloaded bool) map[string]bool {
	attempted := map[string]bool{}
	if fingersReloaded && e.set.Gogo != nil {
		// Reload builds a new implementation inside the sdk engine; gogo
		// recorded the old one at Init and keeps matching with it until it is
		// handed the new one.
		attempted[handoffGogoFingersKey] = true
		e.recordHandoff(handoffGogoFingersKey, handoffGogoFingers(e.set.Gogo))
	}
	if changed.pocs && e.set.Gogo != nil {
		// gogo's exploit path selects from its own template map and walks its
		// own chain executor, both built at Init; the index above is the sdk
		// side of the same change.
		attempted[handoffGogoPOCsKey] = true
		e.recordHandoff(handoffGogoPOCsKey, handoffGogoPOCs(e.set.Gogo))
	}
	if e.set.Zombie != nil && (changed.fingers || changed.pocs) {
		// zombie reads its rule globals when it loads them: the pseudo-command
		// reloads on every call, the SDK path (scan's zombie stage) does not.
		attempted[handoffZombieKey] = true
		e.recordHandoff(handoffZombieKey, handoffZombie(e.set.Zombie, ctx))
	}
	return attempted
}

// recordHandoff keeps a failure visible in the state file and retries it on
// the next idle pass; a success clears the entry. It reports whether the
// visible state changed: a repeated identical error keeps the first time and
// is not written again.
func (e *Extension) recordHandoff(key string, err error) bool {
	if err == nil {
		if _, ok := e.handoffs[key]; !ok {
			return false
		}
		delete(e.handoffs, key)
		return true
	}
	e.logger.Warnf("rules: hand-off %s: %v", key, err)
	if existing, ok := e.handoffs[key]; ok && existing.Error == err.Error() {
		return false
	}
	e.handoffs[key] = HandoffState{Error: err.Error(), At: time.Now().UTC()}
	return true
}

// retryHandoffsLocked retries the failed hand-offs the pass did not already
// attempt. The first retry waits handoffRetryInterval and the delay doubles on
// every failed retry; a consumer with no engine drops the entry rather than
// retrying forever.
func (e *Extension) retryHandoffsLocked(ctx context.Context, attempted map[string]bool) bool {
	if len(e.handoffs) == 0 {
		e.resetHandoffRetry()
		return false
	}
	if time.Now().Before(e.handoffRetryAt) {
		return false
	}
	changed := false
	for key := range e.handoffs {
		if attempted[key] {
			continue
		}
		switch key {
		case handoffGogoFingersKey:
			if e.set.Gogo == nil {
				delete(e.handoffs, key)
				changed = true
				continue
			}
			changed = e.recordHandoff(key, handoffGogoFingers(e.set.Gogo)) || changed
		case handoffGogoPOCsKey:
			if e.set.Gogo == nil {
				delete(e.handoffs, key)
				changed = true
				continue
			}
			changed = e.recordHandoff(key, handoffGogoPOCs(e.set.Gogo)) || changed
		case handoffZombieKey:
			if e.set.Zombie == nil {
				delete(e.handoffs, key)
				changed = true
				continue
			}
			changed = e.recordHandoff(key, handoffZombie(e.set.Zombie, ctx)) || changed
		}
	}
	if len(e.handoffs) > 0 {
		e.scheduleHandoffRetry()
	} else {
		e.resetHandoffRetry()
	}
	return changed
}

// scheduleHandoffRetry doubles the retry delay up to the maximum.
func (e *Extension) scheduleHandoffRetry() {
	switch {
	case e.handoffRetryDelay <= 0:
		e.handoffRetryDelay = handoffRetryInterval
	case e.handoffRetryDelay < handoffRetryMax:
		e.handoffRetryDelay *= 2
		if e.handoffRetryDelay > handoffRetryMax {
			e.handoffRetryDelay = handoffRetryMax
		}
	}
	e.handoffRetryAt = time.Now().Add(e.handoffRetryDelay)
}

func (e *Extension) resetHandoffRetry() {
	e.handoffRetryAt = time.Time{}
	e.handoffRetryDelay = 0
}

// parse reads a rule file the way the sdk's file provider does: a POC file is
// a template or a list of them, a fingerprint file is a list.
func parse(path string, data []byte) (parsed, error) {
	switch kindOf(path) {
	case kindDicts:
		words := dictWords(data)
		if len(words) == 0 {
			return parsed{}, fmt.Errorf("parse %s: the dictionary is empty", path)
		}
		return parsed{dicts: words}, nil
	case kindPOCs:
		var list []*sdktypes.Template
		if err := yaml.Unmarshal(data, &list); err == nil && len(list) > 0 {
			return parsed{pocs: list}, nil
		}
		tpl := &sdktypes.Template{}
		if err := yaml.Unmarshal(data, tpl); err != nil {
			return parsed{}, fmt.Errorf("parse %s: %w", path, err)
		}
		return parsed{pocs: []*sdktypes.Template{tpl}}, nil
	case kindFingers:
		var fingers sdktypes.Fingers
		if err := yaml.Unmarshal(data, &fingers); err != nil {
			return parsed{}, fmt.Errorf("parse %s: %w", path, err)
		}
		// A nameless or rule-less entry is not addressable: the console lists,
		// overwrites and deletes fingerprints by name, and the engine matches
		// by rule.
		for i, finger := range fingers {
			if finger == nil || strings.TrimSpace(finger.Name) == "" || len(finger.Rules) == 0 {
				return parsed{}, fmt.Errorf("parse %s: fingerprint %d needs a name and a rule", path, i+1)
			}
		}
		return parsed{fingers: fingers}, nil
	case kindSprayRules, kindSprayCommon, kindExtract, kindProton, kindProtonFilters:
		return parseSprayKind(kindOf(path), path, data)
	}
	return parsed{}, fmt.Errorf("%s is not a rule file", path)
}

// putIn adds one file's rules to the engines. A built-in of the same id or
// name makes way for the instance one and comes back when the file goes.
func (e *Extension) putIn(path string, content []byte, read *parsed, record *fileRecord, changed *changes) error {
	record.source = string(content)
	record.Parsed = parsedCount(*read)
	switch kind := kindOf(path); kind {
	case kindDicts:
		if len(read.dicts) == 0 {
			return errors.New("the dictionary is empty")
		}
		name := dictName(path)
		if name == "" {
			return errors.New("the dictionary has no file name")
		}
		spraypkg.AddInstanceDict(name, read.dicts)
		record.names = []string{name}
		record.Lines = len(read.dicts)
		record.Compiled = len(read.dicts)
	case kindPOCs:
		if len(read.pocs) == 0 {
			return errors.New("the file holds no template")
		}
		record.ids = idsOf(read.pocs)
		if len(record.ids) == 0 {
			return errors.New("no template has an id")
		}
		changed.pocs = true
		if err := e.set.Neutron.RemovePocs(record.ids...); err != nil {
			return err
		}
		before := len(e.set.Neutron.Get())
		// compileTemplates drops what it cannot compile without a word; the
		// difference is the only place the operator can see a template vanish.
		if err := e.set.Neutron.AddPocs(read.pocs); err != nil {
			// Nothing was added: put back any built-in that made way.
			if restoreErr := e.restorePOCs(record.ids); restoreErr != nil {
				e.logger.Warnf("rules: restore built-in POCs: %v", restoreErr)
			}
			record.ids = nil
			return err
		}
		record.Compiled = len(e.set.Neutron.Get()) - before
	case kindFingers:
		if len(read.fingers) == 0 {
			return errors.New("the file holds no fingerprint")
		}
		addCategoryTag(read.fingers, path)
		record.names = namesOf(read.fingers)
		changed.fingers = true
		if err := e.set.Fingers.RemoveFingers(record.names...); err != nil {
			return err
		}
		if err := e.set.Fingers.AddFingers(read.fingers); err != nil {
			// Append may have added some before failing; the reload that
			// follows restores the running set to what the configuration
			// holds. The built-ins that made way go back first.
			if restoreErr := e.restoreFingers(record.names); restoreErr != nil {
				e.logger.Warnf("rules: restore built-in fingerprints: %v", restoreErr)
			}
			record.names = nil
			return err
		}
	case kindSprayRules, kindSprayCommon, kindExtract, kindProton, kindProtonFilters:
		if err := e.putSprayKind(kind, path, content, *read, record); err != nil {
			return err
		}
	default:
		return errors.New("the file holds no rule")
	}
	record.Loaded = true
	record.State = stateApplied
	return nil
}

// takeOut removes what a loaded version holds and puts back the built-ins it
// was covering.
func (e *Extension) takeOut(record fileRecord, changed *changes) {
	if !record.Loaded {
		return
	}
	switch kind := kindOf(record.Path); kind {
	case kindDicts:
		for _, name := range record.names {
			spraypkg.RemoveInstanceDict(name)
		}
	case kindPOCs:
		changed.pocs = true
		if err := e.set.Neutron.RemovePocs(record.ids...); err != nil {
			e.logger.Warnf("rules: remove POCs: %v", err)
		}
		if err := e.restorePOCs(record.ids); err != nil {
			e.logger.Warnf("rules: restore built-in POCs: %v", err)
		}
	case kindFingers:
		changed.fingers = true
		if err := e.set.Fingers.RemoveFingers(record.names...); err != nil {
			e.logger.Warnf("rules: remove fingerprints: %v", err)
		}
		if err := e.restoreFingers(record.names); err != nil {
			e.logger.Warnf("rules: restore built-in fingerprints: %v", err)
		}
	case kindSprayRules, kindSprayCommon, kindExtract, kindProton, kindProtonFilters:
		e.takeOutSprayKind(kind, record)
	}
}

// refuse records a file the engines would not take. When a version of it was
// running, that version goes back in, from a fresh parse of its own text, so
// a broken edit does not take a working rule out of the node.
func (e *Extension) refuse(previous fileRecord, record *fileRecord, cause error, changed *changes) {
	record.State, record.Reason = stateFailed, cause.Error()
	record.Loaded, record.ids, record.names, record.source = false, nil, nil, ""
	if !previous.Loaded {
		return
	}
	back := fileRecord{FileState: FileState{Path: previous.Path, Kind: previous.Kind}, Digest: previous.Digest}
	read, err := parse(previous.Path, []byte(previous.source))
	if err != nil {
		e.logger.Warnf("rules: the previous version of %s no longer parses: %v", previous.Path, err)
		return
	}
	if err := e.putIn(previous.Path, []byte(previous.source), &read, &back, changed); err != nil {
		e.logger.Warnf("rules: the previous version of %s could not be put back: %v", previous.Path, err)
		return
	}
	record.Loaded, record.ids, record.names, record.source = true, back.ids, back.names, previous.source
	record.Parsed, record.Compiled, record.Lines = back.Parsed, back.Compiled, back.Lines
	record.Reason = cause.Error() + keepsPrevious
}

// failFingers marks the fingerprints of one pass failed when the rebuild
// after them failed: the engines then still run what Append added, so the
// operator is told rather than shown a clean applied.
func (e *Extension) failFingers(applied []string, err error) {
	for _, path := range applied {
		record := e.applied[path]
		if record.Kind != kindFingers {
			continue
		}
		record.State, record.Reason = stateFailed, "reload: "+err.Error()
		e.applied[path] = record
	}
}

// restorePOCs puts back the POCs the node started with, for the ids an
// instance file had covered. They are parsed again from the node's own copy
// of them: AddPocs compiles what it is given, and a compiled template must
// not be compiled twice.
func (e *Extension) restorePOCs(ids []string) error {
	wanted := lowerSet(ids)
	if len(wanted) == 0 {
		return nil
	}
	data := e.set.Resources.GogoConfig("neutron")
	if len(data) == 0 {
		return nil
	}
	var builtins []*sdktypes.Template
	if err := yaml.Unmarshal(data, &builtins); err != nil {
		return fmt.Errorf("parse built-in POCs: %w", err)
	}
	var restored []*sdktypes.Template
	for _, tpl := range builtins {
		if tpl == nil {
			continue
		}
		id := strings.ToLower(strings.TrimSpace(tpl.Id))
		if wanted[id] {
			restored = append(restored, tpl)
			delete(wanted, id)
		}
	}
	if len(restored) == 0 {
		return nil
	}
	return e.set.Neutron.AddPocs(restored)
}

// restoreFingers puts back the fingerprints the node started with, for the
// names an instance file had covered, read again from the node's own copy.
func (e *Extension) restoreFingers(names []string) error {
	wanted := nameSet(names)
	if len(wanted) == 0 {
		return nil
	}
	var restored sdktypes.Fingers
	for _, key := range []string{"http", "socket"} {
		data := e.set.Resources.GogoConfig(key)
		if len(data) == 0 {
			continue
		}
		var fingers sdktypes.Fingers
		if err := json.Unmarshal(data, &fingers); err != nil {
			return fmt.Errorf("parse built-in %s fingerprints: %w", key, err)
		}
		for _, finger := range fingers {
			if finger != nil && wanted[finger.Name] {
				restored = append(restored, finger)
				delete(wanted, finger.Name)
			}
		}
	}
	if len(restored) == 0 {
		return nil
	}
	return e.set.Fingers.AddFingers(restored)
}

// addCategoryTag gives a fingerprint without tags the category of its
// directory, the same rule the generator applies to the rules repository.
func addCategoryTag(fingers sdktypes.Fingers, path string) {
	category := ""
	if rest, ok := strings.CutPrefix(path, "fingers/"); ok {
		category, _, _ = strings.Cut(rest, "/")
	}
	for _, finger := range fingers {
		if finger != nil && len(finger.Tags) == 0 && category != "" {
			finger.Tags = []string{category}
		}
	}
}

// idsOf lists the ids of a file's templates the way the engine keys them.
func idsOf(pocs []*sdktypes.Template) []string {
	ids := make([]string, 0, len(pocs))
	for _, tpl := range pocs {
		if tpl == nil {
			continue
		}
		if id := strings.ToLower(strings.TrimSpace(tpl.Id)); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// namesOf lists the names of a file's fingerprints.
func namesOf(fingers sdktypes.Fingers) []string {
	names := make([]string, 0, len(fingers))
	for _, finger := range fingers {
		if finger != nil && finger.Name != "" {
			names = append(names, finger.Name)
		}
	}
	return names
}

func lowerSet(values []string) map[string]bool {
	set := make(map[string]bool, len(values))
	for _, value := range values {
		if value = strings.ToLower(strings.TrimSpace(value)); value != "" {
			set[value] = true
		}
	}
	return set
}

func nameSet(values []string) map[string]bool {
	set := make(map[string]bool, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			set[value] = true
		}
	}
	return set
}

// writeBuiltins copies the rules the node started with into the node
// directory, so the console lists what this node runs rather than what some
// checkout contains.
func (e *Extension) writeBuiltins() {
	for _, dump := range []struct {
		name string
		data []byte
	}{
		{"builtin-fingers-http.json", e.set.Resources.GogoConfig("http")},
		{"builtin-fingers-socket.json", e.set.Resources.GogoConfig("socket")},
		{"builtin-pocs.yaml", e.set.Resources.GogoConfig("neutron")},
	} {
		if len(dump.data) == 0 {
			continue
		}
		path := filepath.Join(e.config.Dir, NodeDir, dump.name)
		if err := writeFileAtomic(path, dump.data); err != nil {
			e.logger.Warnf("rules: write %s: %v", path, err)
		}
	}
	// One names-and-counts manifest per kind; no resource, no file, so the
	// console shows "not reported" rather than a made-up zero.
	for _, kind := range []string{kindDicts, kindSprayRules, kindSprayCommon, kindExtract, kindProton, kindProtonFilters} {
		var items []builtinItem
		var err error
		if kind == kindDicts {
			items, err = builtinDictItems(e.set.Resources.SprayConfig("spray_dict"))
		} else {
			items, err = e.builtinItemsFor(kind)
		}
		if err != nil {
			e.logger.Warnf("rules: collect built-in %s: %v", kind, err)
			continue
		}
		if len(items) == 0 {
			continue
		}
		e.setBuiltinCount(kind, len(items))
		payload, err := json.MarshalIndent(struct {
			Items []builtinItem `json:"items"`
		}{Items: items}, "", "  ")
		if err != nil {
			e.logger.Warnf("rules: encode builtin-%s.json: %v", builtinKindID(kind), err)
			continue
		}
		name := "builtin-" + builtinKindID(kind) + ".json"
		path := filepath.Join(e.config.Dir, NodeDir, name)
		if err := writeFileAtomic(path, append(payload, '\n')); err != nil {
			e.logger.Warnf("rules: write %s: %v", path, err)
		}
	}
}

func (e *Extension) setBuiltinCount(kind string, count int) {
	switch kind {
	case kindDicts:
		e.builtin.Dicts = count
	case kindSprayRules:
		e.builtin.SprayRules = count
	case kindSprayCommon:
		e.builtin.SprayCommon = count
	case kindExtract:
		e.builtin.Extract = count
	case kindProton:
		e.builtin.Proton = count
	case kindProtonFilters:
		e.builtin.ProtonFilters = count
	}
}

// builtinDictItem is one entry of the node's dictionary manifest.
type builtinDictItem struct {
	Name  string `json:"name"`
	Lines int    `json:"lines"`
}

// builtinDictItems lists the engine's spray_dict resource (a YAML map of
// file name to its lines) as the console's names-and-counts manifest.
func builtinDictItems(data []byte) ([]builtinItem, error) {
	var dicts map[string]string
	if err := yaml.Unmarshal(data, &dicts); err != nil {
		return nil, err
	}
	names := sortedKeys(dicts)
	items := make([]builtinItem, 0, len(names))
	for _, name := range names {
		plain := dictStem(name)
		items = append(items, builtinItem{Name: plain, ID: plain, Lines: countLines(dicts[name])})
	}
	return items, nil
}

func countLines(text string) int {
	lines := 0
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) != "" {
			lines++
		}
	}
	return lines
}

// dictWords reads a dictionary file: one non-empty line per word.
func dictWords(data []byte) []string {
	var words []string
	for _, line := range strings.Split(string(data), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			words = append(words, line)
		}
	}
	return words
}

// dictStem is a dictionary's identity: its file name without .txt, in any
// case. The accepted extension and the identity use the same rule.
func dictStem(name string) string {
	if ext := filepath.Ext(name); strings.EqualFold(ext, ".txt") {
		return name[:len(name)-len(ext)]
	}
	return name
}

// dictName is a dictionary's identity: its file name without .txt.
func dictName(path string) string {
	return dictStem(filepath.Base(path))
}

// GeneratedPath is true for an executioner's entry under <kind>/gen/, and
// for a routed kind's <kind>/<route>/gen/ (proton's three subdirectories).
// The node-side sync uses the same rule so a remote-generated proton file is
// not mistaken for an operator file.
func GeneratedPath(path string) bool {
	parts := strings.Split(path, "/")
	for i := 1; i < len(parts)-1; i++ {
		if parts[i] == "gen" {
			return true
		}
	}
	return false
}

func sourceOf(path string) string {
	if GeneratedPath(path) {
		return "generated"
	}
	return "operator"
}

// readGeneratedBy reads the optional source sidecar written next to a
// generated file. A missing or unreadable sidecar is simply absent; the
// file's source is still generated.
func readGeneratedBy(dir, path string) *GeneratedBy {
	if !GeneratedPath(path) {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(path+".json")))
	if err != nil {
		return nil
	}
	var out GeneratedBy
	if json.Unmarshal(data, &out) != nil {
		return nil
	}
	return &out
}

// writeStateLocked reports what the node runs. The file is replaced whole, so
// the console never reads a half-written state.
func (e *Extension) writeStateLocked() {
	state := e.stateLocked()
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		e.logger.Warnf("rules: encode state: %v", err)
		return
	}
	path := filepath.Join(e.config.Dir, NodeDir, "state.json")
	if err := writeFileAtomic(path, append(data, '\n')); err != nil {
		e.logger.Warnf("rules: write %s: %v", path, err)
	}
}

// stateLocked is the report the node writes and `rules status` returns.
// fallbackKindsLocked lists the kinds whose resource bytes are absent, which
// means the library would fall back to its embedded copy.
func (e *Extension) fallbackKindsLocked() []string {
	kinds := []string{}
	if !e.ready() {
		return kinds
	}
	if len(e.set.Resources.SprayConfig("spray_dict")) == 0 {
		kinds = append(kinds, kindDicts)
	}
	for _, kind := range []string{kindSprayRules, kindSprayCommon, kindExtract, kindProton, kindProtonFilters} {
		if e.kindResourceEmpty(kind) {
			kinds = append(kinds, builtinKindID(kind))
		}
	}
	return kinds
}

// refuseSymlinkedGenerated rejects a <kind>/gen (or the kind directory itself)
// that is a symbolic link: a write must never land outside the rule directory.
func refuseSymlinkedGenerated(dir, kind string) error {
	paths := []string{filepath.Join(dir, filepath.FromSlash(kind))}
	if kind == kindProton {
		for _, category := range []string{protonCategoryKeys, protonCategorySpray, protonCategorySprayProton} {
			paths = append(paths, filepath.Join(dir, kindProton, category))
		}
	}
	for _, path := range paths {
		for _, candidate := range []string{path, filepath.Join(path, "gen")} {
			if info, err := os.Lstat(candidate); err == nil && info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("%s is a symbolic link", candidate)
			}
		}
	}
	return nil
}

func (e *Extension) stateLocked() State {
	e.updated = time.Now().UTC()
	handoffs := make(map[string]HandoffState, len(e.handoffs))
	for key, value := range e.handoffs {
		handoffs[key] = value
	}
	state := State{
		Brick:         brickVersion,
		UpdatedAt:     e.updated,
		Available:     e.ready(),
		Pending:       e.pending,
		Error:         e.errText,
		Builtin:       e.builtin,
		FallbackKinds: e.fallbackKindsLocked(),
		Handoffs:      handoffs,
		Files:         make([]FileState, 0, len(e.applied)),
	}
	if !state.Available {
		state.Reason = reasonNoEngines
	}
	for _, path := range sortedKeys(e.applied) {
		state.Files = append(state.Files, e.applied[path].FileState)
	}
	return state
}

// moveForward keeps the modification time strictly increasing after a
// same-size rewrite: the brick's signature is size plus modification time.
func moveForward(path string, prev time.Time) {
	info, err := os.Stat(path)
	if err != nil || info.ModTime().After(prev) {
		return
	}
	_ = os.Chtimes(path, prev.Add(time.Second), prev.Add(time.Second))
}

// signature lists the rule files under fingers/ and pocs/ with their size and
// modification time. The writer moves the modification time forward on every
// rewrite, so a same-size overwrite cannot hide.
func signature(dir string) (string, map[string]string, error) {
	digests := make(map[string]string)
	for _, sub := range kindOrder {
		if err := refuseSymlinkedGenerated(dir, sub); err != nil {
			return "", nil, err
		}
		err := filepath.WalkDir(filepath.Join(dir, filepath.FromSlash(sub)), func(path string, entry fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			if entry.IsDir() || entry.Type()&fs.ModeSymlink != 0 {
				return nil
			}
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			kind := kindOf(rel)
			if kind == "" {
				return nil
			}
			if !acceptedFile(kind, entry.Name()) {
				return nil
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			digests[rel] = fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano())
			return nil
		})
		if err != nil {
			return "", nil, err
		}
	}
	var b strings.Builder
	for _, rel := range sortedKeys(digests) {
		fmt.Fprintf(&b, "%s\x00%s\n", rel, digests[rel])
	}
	return b.String(), digests, nil
}

// kindOf classifies a rule file by its top-level directory. Anything else
// under the directory is not a rule.
func kindOf(path string) string {
	if kind := sprayKindOf(path); kind != "" {
		return kind
	}
	for _, kind := range []string{kindFingers, kindPOCs, kindDicts} {
		if strings.HasPrefix(path, kind+"/") {
			return kind
		}
	}
	return ""
}

// acceptedFile applies each kind's extension: dictionaries are .txt, the
// other kinds are YAML.
func acceptedFile(kind, name string) bool {
	switch kind {
	case kindDicts:
		return strings.EqualFold(filepath.Ext(name), ".txt")
	case kindSprayRules:
		return strings.EqualFold(filepath.Ext(name), ".rule")
	case kindFingers, kindPOCs, kindSprayCommon, kindExtract, kindProton, kindProtonFilters:
		return isYAML(name)
	}
	return false
}

func isYAML(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".yaml", ".yml":
		return true
	}
	return false
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// writeFileAtomic replaces a file whole: the reader sees the old content or
// the new one, never a partial write.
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
