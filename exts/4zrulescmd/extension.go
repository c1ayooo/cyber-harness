// Package rulescmd is the `rules` pseudo-command (4zrcin docs/rules.md): it
// inspects and extends the instance rule library through the brick's typed
// runtime, so an executor can generate a rule in a turn and the next tool call
// uses it. The command holds no kind list and no directory logic of its own;
// the brick owns both and is borrowed with Use[rules.Runtime].
package rulescmd

import (
	"context"
	"embed"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/chainreactors/cyber/core/extension"
	coretool "github.com/chainreactors/cyber/core/tool"
	rulesext "github.com/chainreactors/cyber/exts/4zrules"
	"github.com/chainreactors/cyber/tools/files"
)

//go:embed skills/rules.md
var content embed.FS

// URI is the virtual prefix the command reference is served under.
const URI = "cyber://skills/rules/"

const usage = `rules — inspect and extend the instance rule library

Usage:
  rules kinds
  rules put <kind> <name> [--file <path>]
  rules get <kind> <name> [--builtin]
  rules rm <kind> <name>
  rules preview <kind> [--file <path>]
  rules status

"rules kinds" is the authoritative list of the kinds this node applies; do not
assume a kind is supported. A write lands in <kind>/gen/<name><ext> only and
never touches operator rules outside gen/. The command returns the node's
verdict immediately: applied, pending (a scan is running; the change applies
before the next scan call), handoff pending (the rule is in the library but a
consumer has not taken it yet; the node retries when idle), or failed with the
reason. The source block of a
generated file is written beside it as <path>.json when the session identity is
available. "rules preview" expands a mask, a rule file or a word list without
writing anything, and caps the count at one million. Read the full reference at
` + URI + `rules.md.`

const quickReference = `### rules — inspect and extend the instance rule library
  rules kinds
  rules put <kind> <name> --file <path>   (writes <kind>/gen/<name><ext>)
  rules get <kind> <name> [--builtin]
  rules rm <kind> <name>
  rules preview <kind> [--file <path>]    (mask / rule / word count, capped)
  rules status`

// Extension contributes the command and mounts its reference document.
type Extension struct {
	files   *files.Files
	runtime rulesext.Runtime
}

func New() *Extension { return &Extension{} }

func (e *Extension) Load(scope *extension.Scope) error {
	runtime, err := extension.Use[rulesext.Runtime](scope)
	if err != nil {
		return err
	}
	e.runtime = runtime
	fileSystem, err := extension.Use[*files.Files](scope)
	if err != nil {
		return err
	}
	tree, err := fs.Sub(content, "skills")
	if err != nil {
		return err
	}
	if err := fileSystem.Mount(URI, tree); err != nil {
		return err
	}
	e.files = fileSystem
	return extension.Add(scope, coretool.Command{
		Name:            "rules",
		Usage:           usage,
		QuickReference:  quickReference,
		DescriptionPath: URI + "rules.md",
		Run:             e.run,
	})
}

func (e *Extension) Close(ctx context.Context) error {
	if e.files == nil {
		return nil
	}
	err := e.files.Unmount(ctx, URI)
	if err == nil {
		e.files = nil
	}
	return err
}

var _ extension.Extension = (*Extension)(nil)

// verbs of the command. The kind list and the directory rules come from the
// borrowed runtime, not from this file.
const (
	verbKinds   = "kinds"
	verbPut     = "put"
	verbGet     = "get"
	verbRm      = "rm"
	verbPreview = "preview"
	verbStatus  = "status"
)

func (e *Extension) run(ctx context.Context, execution *coretool.Execution) (any, error) {
	out := execution.Stdout
	if out == nil {
		out = io.Discard
	}
	if len(execution.Args) == 0 || isHelp(execution.Args[0]) {
		fmt.Fprintln(out, usage)
		return nil, nil
	}
	switch execution.Args[0] {
	case verbKinds:
		return nil, e.kinds(out)
	case verbPut:
		return e.put(ctx, execution, execution.Args[1:], out)
	case verbGet:
		return e.get(execution.Args[1:], out)
	case verbRm:
		return e.remove(ctx, execution.Args[1:], out)
	case verbPreview:
		return e.preview(execution, execution.Args[1:], out)
	case verbStatus:
		return e.status(out)
	default:
		return nil, fmt.Errorf("unknown rules verb %q (use kinds, put, get, rm, preview, status)", execution.Args[0])
	}
}

func isHelp(arg string) bool {
	return arg == "help" || arg == "-h" || arg == "--help"
}

// options are the flags the verbs accept; each verb rejects the ones it does
// not use so a typo cannot be read as a positional.
type options struct {
	file    string
	builtin bool
}

func parseArgs(args []string) ([]string, options, error) {
	var positional []string
	var opts options
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--file":
			if i+1 >= len(args) {
				return nil, opts, fmt.Errorf("--file needs a path")
			}
			i++
			opts.file = args[i]
		case strings.HasPrefix(arg, "--file="):
			opts.file = strings.TrimPrefix(arg, "--file=")
		case arg == "--builtin":
			opts.builtin = true
		case strings.HasPrefix(arg, "-"):
			return nil, opts, fmt.Errorf("unknown flag %q", arg)
		default:
			positional = append(positional, arg)
		}
	}
	return positional, opts, nil
}

func requireCount(positional []string, want int, name string) error {
	if len(positional) != want {
		return fmt.Errorf("%s needs %d argument(s), got %d", name, want, len(positional))
	}
	return nil
}

func (e *Extension) kinds(out io.Writer) error {
	state := e.runtime.Status()
	for _, group := range groupKinds(e.runtime.Kinds()) {
		fmt.Fprintf(out, "- %s (%s)", group.id, strings.Join(group.extensions, ", "))
		if state.Available {
			fmt.Fprintf(out, " builtin %d", group.builtin)
			if len(group.names) > 0 {
				fmt.Fprint(out, ":")
				for _, name := range group.names {
					fmt.Fprintf(out, " %s(%d)", name.Name, name.Lines)
				}
			} else if group.builtin > 0 {
				fmt.Fprint(out, " (use get --builtin <name> for one entry)")
			}
		}
		fmt.Fprintln(out)
	}
	if !state.Available {
		fmt.Fprintf(out, "unavailable: %s\n", state.Reason)
	}
	return nil
}

// kindGroup is one bullet of `rules kinds`. A routed kind (proton/keys,
// proton/spray, proton/spray-proton) is one library kind with three
// addressable directories, so it prints as one line that names the routes.
type kindGroup struct {
	id         string
	routes     []string
	extensions []string
	builtin    int
	names      []rulesext.BuiltinName
}

// groupKinds folds the routed kinds into their family line; the command keeps
// no list of which kinds those are, the "/" in the runtime kind is the signal.
func groupKinds(kinds []rulesext.Kind) []kindGroup {
	var groups []kindGroup
	for _, kind := range kinds {
		family, route, routed := strings.Cut(kind.ID, "/")
		if !routed {
			groups = append(groups, kindGroup{
				id: kind.ID, extensions: kind.Extensions, builtin: kind.Builtin, names: kind.Names,
			})
			continue
		}
		if len(groups) == 0 || groups[len(groups)-1].id != family || len(groups[len(groups)-1].routes) == 0 {
			groups = append(groups, kindGroup{id: family, extensions: kind.Extensions})
		}
		last := &groups[len(groups)-1]
		last.routes = append(last.routes, route)
		last.builtin += kind.Builtin
		last.names = append(last.names, kind.Names...)
		for _, ext := range kind.Extensions {
			if !containsString(last.extensions, ext) {
				last.extensions = append(last.extensions, ext)
			}
		}
	}
	for i := range groups {
		if len(groups[i].routes) > 0 {
			groups[i].id = groups[i].id + " (" + strings.Join(groups[i].routes, ", ") + ")"
		}
	}
	return groups
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func (e *Extension) put(ctx context.Context, execution *coretool.Execution, args []string, out io.Writer) (any, error) {
	positional, opts, err := parseArgs(args)
	if err != nil {
		return nil, err
	}
	if opts.builtin {
		return nil, fmt.Errorf("put does not take --builtin")
	}
	if err := requireCount(positional, 2, "put <kind> <name>"); err != nil {
		return nil, err
	}
	content, err := readContent(execution, opts.file, "put")
	if err != nil {
		return nil, err
	}
	source := rulesext.GeneratedByFrom(execution.Env, execution.Dir, rulesext.DefaultNodeID())
	verdict, err := e.runtime.Put(ctx, positional[0], positional[1], content, source)
	if err != nil {
		return nil, err
	}
	fmt.Fprintln(out, verdictText(verdict))
	if verdict.State == "failed" {
		return nil, fmt.Errorf("rules put: %s", verdict.Reason)
	}
	return nil, nil
}

func (e *Extension) get(args []string, out io.Writer) (any, error) {
	positional, opts, err := parseArgs(args)
	if err != nil {
		return nil, err
	}
	if opts.file != "" {
		return nil, fmt.Errorf("get does not take --file")
	}
	if err := requireCount(positional, 2, "get <kind> <name>"); err != nil {
		return nil, err
	}
	content, err := e.runtime.Get(positional[0], positional[1], opts.builtin)
	if err != nil {
		return nil, err
	}
	fmt.Fprint(out, content)
	if !strings.HasSuffix(content, "\n") {
		fmt.Fprintln(out)
	}
	return nil, nil
}

func (e *Extension) remove(ctx context.Context, args []string, out io.Writer) (any, error) {
	positional, opts, err := parseArgs(args)
	if err != nil {
		return nil, err
	}
	if opts.file != "" || opts.builtin {
		return nil, fmt.Errorf("rm takes only <kind> <name>")
	}
	if err := requireCount(positional, 2, "rm <kind> <name>"); err != nil {
		return nil, err
	}
	verdict, err := e.runtime.Remove(ctx, positional[0], positional[1])
	if err != nil {
		return nil, err
	}
	fmt.Fprintln(out, verdictText(verdict))
	if verdict.State == "failed" {
		return nil, fmt.Errorf("rules rm: %s", verdict.Reason)
	}
	return nil, nil
}

func (e *Extension) status(out io.Writer) (any, error) {
	state := e.runtime.Status()
	fmt.Fprintf(out, "available: %v\n", state.Available)
	if !state.Available && state.Reason != "" {
		fmt.Fprintf(out, "reason: %s\n", state.Reason)
	}
	fmt.Fprintf(out, "pending: %v\n", state.Pending)
	if state.Error != "" {
		fmt.Fprintf(out, "error: %s\n", state.Error)
	}
	fmt.Fprintf(out, "builtin: fingers=%d pocs=%d dicts=%d spray-rules=%d spray-common=%d extract=%d proton=%d proton-filters=%d\n",
		state.Builtin.Fingers, state.Builtin.Pocs, state.Builtin.Dicts,
		state.Builtin.SprayRules, state.Builtin.SprayCommon, state.Builtin.Extract,
		state.Builtin.Proton, state.Builtin.ProtonFilters)
	if len(state.Handoffs) > 0 {
		keys := make([]string, 0, len(state.Handoffs))
		for key := range state.Handoffs {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			fmt.Fprintf(out, "handoff %s: %s (%s)\n", key, state.Handoffs[key].Error, state.Handoffs[key].At.Format(time.RFC3339))
		}
	}
	fmt.Fprintf(out, "files: %d\n", len(state.Files))
	for _, file := range state.Files {
		fmt.Fprintf(out, "- %s  %s  %s  %d lines", file.Path, file.Kind, file.State, file.Lines)
		if file.Source != "" {
			fmt.Fprintf(out, "  source=%s", file.Source)
		}
		if file.Reason != "" {
			fmt.Fprintf(out, "  reason=%s", file.Reason)
		}
		fmt.Fprintln(out)
	}
	return nil, nil
}

// verdictText renders the node's answer. The three states are the contract
// the model acts on: applied, pending, failed.
func verdictText(verdict rulesext.Verdict) string {
	switch verdict.State {
	case "applied":
		if verdict.Removed {
			text := "applied: removed " + verdict.Path
			if verdict.RestoredBuiltin {
				text += " (the built-in of the same name is back)"
			}
			return text
		}
		unit := "entries"
		if verdict.Kind == "dicts" {
			unit = "lines"
		}
		if verdict.Lines == 1 {
			unit = strings.TrimSuffix(unit, "s")
		}
		return fmt.Sprintf("applied: %s (%s, %d %s)", verdict.Path, verdict.Kind, verdict.Lines, unit)
	case "pending":
		return fmt.Sprintf("pending: %s is on disk; a scan is running, it applies before the next scan call", verdict.Path)
	case "handoff_pending":
		return fmt.Sprintf("handoff pending: %s (%s)", verdict.Reason, verdict.Path)
	default:
		return "failed: " + verdict.Reason
	}
}

// readContent reads the rule text from --file (relative to the session work
// directory) or standard input, bounded to the generated-file limit.
func readContent(execution *coretool.Execution, path, verb string) ([]byte, error) {
	if path != "" {
		full := path
		if !filepath.IsAbs(full) {
			full = filepath.Join(execution.Dir, filepath.FromSlash(path))
		}
		info, err := os.Stat(full)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
		if info.Size() > rulesext.MaxGeneratedFileSize {
			return nil, fmt.Errorf("the file is larger than %d MiB", rulesext.MaxGeneratedFileSize>>20)
		}
		data, err := os.ReadFile(full)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
		return data, nil
	}
	if execution.Stdin == nil {
		return nil, fmt.Errorf("%s needs --file <path> or content on standard input", verb)
	}
	data, err := io.ReadAll(io.LimitReader(execution.Stdin, rulesext.MaxGeneratedFileSize+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > rulesext.MaxGeneratedFileSize {
		return nil, fmt.Errorf("standard input is larger than %d MiB", rulesext.MaxGeneratedFileSize>>20)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("%s needs --file <path> or content on standard input", verb)
	}
	return data, nil
}
