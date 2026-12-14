package sakerread

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	coretool "github.com/chainreactors/cyber/core/tool"
)

var readToolNames = []string{
	boardToolName, wakeToolName, focusToolName, factsToolName, changesToolName, readinessToolName,
}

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
