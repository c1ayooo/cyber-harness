package sakerread

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	coretool "github.com/chainreactors/cyber/core/tool"
)

// readToolNames is defined in tools.go: the six CLI read verbs are production
// knowledge (registration order and saker_help topics), not test-only data.
// saker_help is not a read verb and is not part of that list.

func toolsByName(t *testing.T, tools []coretool.Tool) map[string]coretool.Tool {
	t.Helper()
	out := make(map[string]coretool.Tool, len(tools))
	for _, tool := range tools {
		if _, exists := out[tool.Name()]; exists {
			t.Fatalf("duplicate tool %q", tool.Name())
		}
		out[tool.Name()] = tool
	}
	return out
}

func TestToolsExposeTheReadOnlyContract(t *testing.T) {
	tools := newTools(func(context.Context, commandRequest) processResult {
		return processResult{stdout: "ok\n"}
	}, time.Second)
	total := 0
	defer func() { t.Logf("six tool descriptions: %d bytes total", total) }()

	byName := toolsByName(t, tools)
	if len(byName) != len(readToolNames) {
		t.Fatalf("registered %d tools, want %d", len(byName), len(readToolNames))
	}
	for _, name := range readToolNames {
		tool, ok := byName[name]
		if !ok {
			t.Fatalf("missing tool %q", name)
		}
		definition := tool.Definition()
		if definition == nil || definition.Name != name || definition.Type != "function" {
			t.Fatalf("%s definition = %#v", name, definition)
		}
		if definition.Description != tool.Description() || strings.TrimSpace(tool.Description()) == "" {
			t.Fatalf("%s description does not match its definition", name)
		}
		if definition.InputSchema == nil {
			t.Fatalf("%s has no input schema", name)
		}
		total += len(tool.Description())
		t.Logf("%s description: %d bytes", name, len(tool.Description()))
		for _, want := range []string{"只读", "type=…", "truncated", "dropped", "has_more", "next_cursor", "错误文本", "仅 Saker 会话可用"} {
			if !strings.Contains(tool.Description(), want) {
				t.Errorf("%s description is missing %q", name, want)
			}
		}
		for _, forbidden := range []string{"curl", "bash", "Authorization", "Bearer", "令牌"} {
			if strings.Contains(tool.Description(), forbidden) {
				t.Errorf("%s description carries %q; the tool description should stay self-contained", name, forbidden)
			}
		}
	}
}

// fullDescriptionBaseline pins the six full-mode descriptions to the exact
// bytes the model saw before layered help existed (harness 3c6b2060). The
// default arm of the A/B must not move: SAKER_READ_HELP unset or any value
// other than "layered" keeps these strings, and saker_help returns them
// verbatim. Update this table only for an intentional contract change, and
// together with the parity fixture that records the same contract.
var fullDescriptionBaseline = []struct {
	name   string
	bytes  int
	sha256 string
}{
	{boardToolName, 831, "eac922b5f1be5b24445efce55331bd08cfced3684351a89df4e45789aabb51a1"},
	{wakeToolName, 1258, "7d30a77207b04fd322cbf734e6d94710bcf94012d9e1d6e0fc84f20f8a1d3deb"},
	{focusToolName, 1127, "9e00c68458981b2468ed9bb067891431d1b37c6d58ea2ac6daa2cf72509a0bd5"},
	{factsToolName, 2556, "597024f15e70cbe60ffb2ffec1ba09a00200f861c96f2038747e164e15665bb7"},
	{changesToolName, 1080, "c00b8acec505042ff74db583a082c29d2ccafd8e202e914cd376a6e60a24bf98"},
	{readinessToolName, 847, "c40d5ca2ab0917b299727a8d14df3a21e9b28865b9b13e6eb0e2ca9e5530f067"},
}

// The default surface is the A arm of the A/B: six read tools, no saker_help,
// and the full descriptions recorded above byte for byte.
func TestFullModeDescriptionsMatchTheBaseline(t *testing.T) {
	byName := toolsByName(t, newTools(nil, time.Second))
	if len(byName) != len(readToolNames) {
		t.Fatalf("registered %d tools, want %d", len(byName), len(readToolNames))
	}
	if len(fullDescriptionBaseline) != len(readToolNames) {
		t.Fatalf("baseline lists %d tools, want %d", len(fullDescriptionBaseline), len(readToolNames))
	}
	for _, want := range fullDescriptionBaseline {
		tool, ok := byName[want.name]
		if !ok {
			t.Fatalf("full mode is missing %s", want.name)
		}
		got := tool.Description()
		if len(got) != want.bytes {
			t.Errorf("%s description is %d bytes, baseline is %d", want.name, len(got), want.bytes)
		}
		sum := sha256.Sum256([]byte(got))
		if gotSHA := hex.EncodeToString(sum[:]); gotSHA != want.sha256 {
			t.Errorf("%s description sha256 = %s, baseline is %s", want.name, gotSHA, want.sha256)
		}
	}
	if _, ok := byName[helpToolName]; ok {
		t.Fatal("full mode must not register saker_help")
	}
}

// newTools is the full-mode constructor used by existing tests and callers
// that do not opt into layered help. It must ignore the ambient env: only
// Extension.Load reads SAKER_READ_HELP.
func TestNewToolsStaysFullWhenEnvIsLayered(t *testing.T) {
	t.Setenv(readHelpEnvKey, "layered")
	byName := toolsByName(t, newTools(nil, time.Second))
	if len(byName) != len(readToolNames) {
		t.Fatalf("registered %d tools, want %d", len(byName), len(readToolNames))
	}
	if _, ok := byName[helpToolName]; ok {
		t.Fatal("newTools must not register saker_help")
	}
	if got := byName[factsToolName].Description(); got != factsToolDescription {
		t.Fatalf("newTools facts description = %d bytes, want the full %d bytes", len(got), len(factsToolDescription))
	}
}

// Layered mode is the B arm: seven tools, only saker_facts gets the short
// resident contract, the other five descriptions stay identical, the facts
// schema is untouched, and the new saker_help carries a short description.
func TestLayeredModeShortensOnlyFactsAndAddsHelp(t *testing.T) {
	full := toolsByName(t, newTools(nil, time.Second))
	layered := toolsByName(t, newToolsForMode(nil, time.Second, readHelpModeLayered))
	if len(layered) != len(readToolNames)+1 {
		t.Fatalf("layered registered %d tools, want %d", len(layered), len(readToolNames)+1)
	}
	for _, name := range readToolNames {
		if _, ok := layered[name]; !ok {
			t.Fatalf("layered mode is missing %s", name)
		}
	}
	help, ok := layered[helpToolName]
	if !ok {
		t.Fatal("layered mode is missing saker_help")
	}
	if help.Description() != helpToolDescription {
		t.Fatalf("saker_help description = %q, want the short help description", help.Description())
	}
	for _, name := range readToolNames {
		if name == factsToolName {
			continue
		}
		if got, want := layered[name].Description(), full[name].Description(); got != want {
			t.Errorf("%s description changed in layered mode; only saker_facts may be shortened", name)
		}
	}
	factsLayered := layered[factsToolName]
	if factsLayered.Description() != factsLayeredDescription {
		t.Fatal("layered saker_facts does not use the short resident contract")
	}
	if len(factsLayered.Description()) >= len(full[factsToolName].Description()) {
		t.Fatalf("layered facts description is %d bytes, not shorter than the full %d bytes",
			len(factsLayered.Description()), len(full[factsToolName].Description()))
	}
	if got, want := string(factsLayered.Definition().InputSchema.Data), string(full[factsToolName].Definition().InputSchema.Data); got != want {
		t.Fatalf("layered saker_facts schema changed:\n got: %s\nwant: %s", got, want)
	}
	if string(help.Definition().InputSchema.Data) == "" {
		t.Fatal("saker_help has no input schema")
	}
}

// Layered mode changes only the description: the arguments still map to the
// same read verb flags and still run the CLI.
func TestLayeredFactsStillMapsArgumentsToTheCLI(t *testing.T) {
	var requests []commandRequest
	run := func(_ context.Context, req commandRequest) processResult {
		requests = append(requests, req)
		return processResult{stdout: "ok\n"}
	}
	tools := toolsByName(t, newToolsForMode(run, time.Second, readHelpModeLayered))
	result, err := tools[factsToolName].Execute(
		contextWithToolEnv("", "SAKER_BIN=/turn/saker"),
		`{"ids":["f_1"],"doc_offset":12,"doc_limit":40}`,
	)
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if result.IsError {
		t.Fatalf("Execute failed: %s", coretool.ResultText(result))
	}
	if len(requests) != 1 {
		t.Fatalf("runner calls = %d, want 1", len(requests))
	}
	want := []string{"facts", "--ids", "f_1", "--doc-offset", "12", "--doc-limit", "40"}
	if got := requests[0].args; !slices.Equal(got, want) {
		t.Fatalf("argv = %v, want %v", got, want)
	}
}

func TestFocusSchemaCarriesTheLayerEnum(t *testing.T) {
	definition := toolsByName(t, newTools(nil, time.Second))[focusToolName].Definition()
	var encoded map[string]any
	if err := json.Unmarshal(definition.InputSchema.Data, &encoded); err != nil {
		t.Fatalf("decode definition schema: %v", err)
	}
	properties, ok := encoded["properties"].(map[string]any)
	if !ok {
		t.Fatalf("definition properties = %#v", encoded["properties"])
	}
	layerProperty, ok := properties["layer"].(map[string]any)
	if !ok {
		t.Fatalf("definition layer property = %#v", properties["layer"])
	}
	got, ok := layerProperty["enum"].([]any)
	if !ok || !slices.Equal(got, []any{"hot", "warm", "cold"}) {
		t.Fatalf("definition layer enum = %v, want hot/warm/cold", got)
	}

	schema := coretool.SchemaOf(focusArgs{})
	if len(schema.Required) != 0 {
		t.Fatalf("focus args must all be optional, required = %v", schema.Required)
	}
	for _, field := range []string{"intent", "layer", "limit", "cursor"} {
		if _, ok := schema.Properties.Get(field); !ok {
			t.Errorf("focus schema is missing %q", field)
		}
	}
	layer, ok := schema.Properties.Get("layer")
	if !ok || !slices.Equal(layer.Enum, []any{"hot", "warm", "cold"}) {
		t.Fatalf("layer enum = %v, want hot/warm/cold", layer.Enum)
	}
}

func TestFactsAndChangesSchemasDescribeTheirShapes(t *testing.T) {
	facts := coretool.SchemaOf(factsArgs{})
	if len(facts.Required) != 0 {
		t.Fatalf("facts args must all be optional, required = %v", facts.Required)
	}
	for _, field := range []string{"ids", "q", "kind", "intent", "limit", "cursor", "doc_offset", "doc_limit", "evidence_offset", "evidence_limit"} {
		if _, ok := facts.Properties.Get(field); !ok {
			t.Errorf("facts schema is missing %q", field)
		}
	}
	ids, ok := facts.Properties.Get("ids")
	if !ok || ids.Type != "array" || ids.Items == nil || ids.Items.Type != "string" {
		t.Fatalf("facts ids schema = %#v, want array of strings", ids)
	}
	for _, field := range []string{"doc_offset", "doc_limit", "evidence_offset", "evidence_limit"} {
		prop, ok := facts.Properties.Get(field)
		if !ok || prop.Type != "integer" {
			t.Errorf("facts %s schema = %#v, want integer", field, prop)
		}
	}

	changes := coretool.SchemaOf(changesArgs{})
	if len(changes.Required) != 0 {
		t.Fatalf("changes args must all be optional, required = %v", changes.Required)
	}
	since, ok := changes.Properties.Get("since")
	if !ok || since.Type != "integer" {
		t.Fatalf("changes since schema = %#v, want integer", since)
	}
}

func TestArgumentsMapToReadVerbFlags(t *testing.T) {
	cases := []struct {
		name      string
		tool      string
		arguments string
		want      []string
	}{
		{"board empty string", boardToolName, "", []string{"board"}},
		{"board object", boardToolName, `{}`, []string{"board"}},
		{"wake defaults", wakeToolName, `{}`, []string{"wake"}},
		{"wake intent", wakeToolName, `{"intent":"in_x"}`, []string{"wake", "--intent", "in_x"}},
		{"wake trimmed intent", wakeToolName, `{"intent":"  in_x  "}`, []string{"wake", "--intent", "in_x"}},
		{"focus defaults", focusToolName, `{}`, []string{"focus"}},
		{"focus example", focusToolName, `{"layer":"cold","limit":5,"cursor":"c"}`, []string{"focus", "--layer", "cold", "--limit", "5", "--cursor", "c"}},
		{"focus all flags", focusToolName, `{"intent":"in_1","layer":"hot","limit":20,"cursor":"opaque=="}`, []string{"focus", "--intent", "in_1", "--layer", "hot", "--limit", "20", "--cursor", "opaque=="}},
		{"focus blank and zero omit", focusToolName, `{"intent":"  ","layer":" ","limit":0,"cursor":""}`, []string{"focus"}},
		{"facts ids array", factsToolName, `{"ids":["a","b"]}`, []string{"facts", "--ids", "a,b"}},
		{"facts ids trimmed", factsToolName, `{"ids":[" f_1 "," f_2 "]}`, []string{"facts", "--ids", "f_1,f_2"}},
		{"facts all filters", factsToolName, `{"q":"登录","kind":"vuln","intent":"in_1","limit":7,"cursor":"cur-1"}`, []string{"facts", "--q", "登录", "--kind", "vuln", "--intent", "in_1", "--limit", "7", "--cursor", "cur-1"}},
		{"facts ids keep other flags", factsToolName, `{"ids":["f_1"],"limit":3,"cursor":"c"}`, []string{"facts", "--ids", "f_1", "--limit", "3", "--cursor", "c"}},
		{"facts doc page", factsToolName, `{"ids":["f_1"],"doc_offset":120,"doc_limit":500}`, []string{"facts", "--ids", "f_1", "--doc-offset", "120", "--doc-limit", "500"}},
		{"facts doc zero offset selects doc only", factsToolName, `{"ids":["f_1"],"doc_offset":0}`, []string{"facts", "--ids", "f_1", "--doc-offset", "0"}},
		{"facts evidence page", factsToolName, `{"ids":["f_1"],"evidence_offset":20,"evidence_limit":5}`, []string{"facts", "--ids", "f_1", "--evidence-offset", "20", "--evidence-limit", "5"}},
		{"facts both windows", factsToolName, `{"ids":["f_1"],"doc_offset":0,"doc_limit":100,"evidence_offset":0,"evidence_limit":2}`, []string{"facts", "--ids", "f_1", "--doc-offset", "0", "--doc-limit", "100", "--evidence-offset", "0", "--evidence-limit", "2"}},
		{"changes defaults", changesToolName, `{}`, []string{"changes"}},
		{"changes since", changesToolName, `{"since":10}`, []string{"changes", "--since", "10"}},
		{"changes explicit zero since", changesToolName, `{"since":0}`, []string{"changes", "--since", "0"}},
		{"changes full", changesToolName, `{"since":18446744073709551615,"limit":3,"cursor":"c"}`, []string{"changes", "--since", "18446744073709551615", "--limit", "3", "--cursor", "c"}},
		{"readiness defaults", readinessToolName, `{}`, []string{"readiness"}},
		{"readiness intent", readinessToolName, `{"intent":"in_self"}`, []string{"readiness", "--intent", "in_self"}},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			var requests []commandRequest
			run := func(_ context.Context, req commandRequest) processResult {
				requests = append(requests, req)
				return processResult{stdout: "ok\n"}
			}
			tools := toolsByName(t, newTools(run, time.Second))
			tool, ok := tools[test.tool]
			if !ok {
				t.Fatalf("unknown tool %q", test.tool)
			}
			ctx := contextWithToolEnv("", "SAKER_BIN=/turn/saker")
			result, err := tool.Execute(ctx, test.arguments)
			if err != nil {
				t.Fatalf("Execute returned error: %v", err)
			}
			if result.IsError {
				t.Fatalf("Execute failed: %s", coretool.ResultText(result))
			}
			if len(requests) != 1 {
				t.Fatalf("runner calls = %d, want 1", len(requests))
			}
			if got := requests[0].args; !slices.Equal(got, test.want) {
				t.Fatalf("argv = %v, want %v", got, test.want)
			}
		})
	}
}

func TestInvalidArgumentsAreRejectedBeforeRunningTheCLI(t *testing.T) {
	cases := []struct {
		name      string
		tool      string
		arguments string
		want      string
	}{
		{"unknown focus field", focusToolName, `{"layers":"cold"}`, "未知参数"},
		{"unknown board field", boardToolName, `{"verbose":true}`, "未知参数"},
		{"ids wrong type", factsToolName, `{"ids":"f_1,f_2"}`, "参数 JSON 无效"},
		{"negative limit", focusToolName, `{"limit":-1}`, "limit 必须是非负整数"},
		{"invalid layer", focusToolName, `{"layer":"warmx"}`, "layer 只能是 hot/warm/cold"},
		{"empty ids element", factsToolName, `{"ids":["f_1",""]}`, "ids[1] 不能为空"},
		{"negative doc offset", factsToolName, `{"ids":["f_1"],"doc_offset":-1}`, "doc_offset 必须是非负整数"},
		{"negative doc limit", factsToolName, `{"ids":["f_1"],"doc_limit":-2}`, "doc_limit 必须是非负整数"},
		{"negative evidence offset", factsToolName, `{"ids":["f_1"],"evidence_offset":-1}`, "evidence_offset 必须是非负整数"},
		{"negative evidence limit", factsToolName, `{"ids":["f_1"],"evidence_limit":-3}`, "evidence_limit 必须是非负整数"},
		{"doc window needs one id", factsToolName, `{"ids":["f_1","f_2"],"doc_offset":0}`, "只能与恰好一个 ids 元素一起使用"},
		{"evidence window needs ids", factsToolName, `{"evidence_limit":5}`, "只能与恰好一个 ids 元素一起使用"},
		{"malformed json", factsToolName, `{`, "参数 JSON 无效"},
		{"trailing content", factsToolName, `{} {}`, "多余内容"},
		{"negative since", changesToolName, `{"since":-1}`, "参数 JSON 无效"},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			run := func(context.Context, commandRequest) processResult {
				calls++
				return processResult{stdout: "should not run\n"}
			}
			tools := toolsByName(t, newTools(run, time.Second))
			ctx := contextWithToolEnv("", "SAKER_BIN=/turn/saker", "SAKER_AUTH=Authorization: Bearer turn-secret")
			result, err := tools[test.tool].Execute(ctx, test.arguments)
			if err != nil {
				t.Fatalf("Execute returned error: %v", err)
			}
			if calls != 0 {
				t.Fatalf("CLI ran %d times for invalid arguments", calls)
			}
			if !result.IsError {
				t.Fatalf("invalid arguments were accepted: %s", coretool.ResultText(result))
			}
			text := coretool.ResultText(result)
			for _, want := range []string{"参数无效", test.want, "未读取任何数据"} {
				if !strings.Contains(text, want) {
					t.Errorf("error text %q does not contain %q", text, want)
				}
			}
			if strings.Contains(text, "turn-secret") {
				t.Fatalf("argument error leaked SAKER_AUTH: %q", text)
			}
		})
	}
}
