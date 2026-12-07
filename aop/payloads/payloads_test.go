package payloads

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/anypb"
)

// Round trips through both namespace URLs: the node accepts what either
// generation of the control plane sends, and the decode returns the encode's
// values exactly.
func TestRoundTrips(t *testing.T) {
	t.Run("workdir", func(t *testing.T) {
		ext := WorkDirExtension("/tmp/case")
		payload, ok := ParseWorkDir(&anypb.Any{TypeUrl: WorkDirURLs[1], Value: ext.Value})
		if !ok || payload.WorkDir != "/tmp/case" || !payload.SingleTask {
			t.Fatalf("parse = %+v ok=%v", payload, ok)
		}
		if WorkDirExtension("  ") != nil {
			t.Fatal("blank workspace must omit the extension")
		}
	})
	t.Run("rungoal", func(t *testing.T) {
		ext := RunGoalExtension("g", "3x")
		payload, ok := ParseRunGoal(&anypb.Any{TypeUrl: RunGoalURLs[1], Value: ext.Value})
		if !ok || payload.Goal != "g" || EvalRoundsText(payload.EvalRounds) != "3x" {
			t.Fatalf("parse = %+v ok=%v", payload, ok)
		}
		// A number-shaped pacing spec decodes to its decimal form.
		if got := EvalRoundsText(json.RawMessage(`20`)); got != "20" {
			t.Fatalf("numeric rounds = %q", got)
		}
		if RunGoalExtension("", "") != nil {
			t.Fatal("an empty goal must omit the extension")
		}
	})
	t.Run("toolenv", func(t *testing.T) {
		ext := ToolEnvExtension(map[string]string{"K": "V"})
		pairs, ok := ParseToolEnv(&anypb.Any{TypeUrl: ToolEnvURLs[0], Value: ext.Value})
		if !ok || len(pairs) != 1 || pairs[0] != "K=V" {
			t.Fatalf("parse = %v ok=%v", pairs, ok)
		}
	})
	t.Run("caseseed", func(t *testing.T) {
		ext, err := CaseSeedExtension([]CaseSeedFile{{Path: ".zrcin/c", Mode: 0o640, Data: []byte("{}")}})
		if err != nil || ext == nil {
			t.Fatalf("encode = %v %v", ext, err)
		}
		files, err := ParseCaseSeed(&anypb.Any{TypeUrl: CaseSeedURLs[1], Value: ext.Value})
		if err != nil || len(files) != 1 || string(files[0].Data) != "{}" {
			t.Fatalf("parse = %v / %+v", err, files)
		}
		// Over-limit files are refused at encode: the control plane learns its
		// inputs cannot land instead of the node rejecting the turn.
		if _, err := CaseSeedExtension([]CaseSeedFile{{Path: "big", Data: make([]byte, MaxSeedFileBytes+1)}}); err == nil {
			t.Fatal("an oversized file must be refused at encode")
		}
	})
	t.Run("egressproxy", func(t *testing.T) {
		raw := json.RawMessage(`{"enabled":true,"scheme":"socks5","host":"p","port":1080,"url":"socks5://p:1080"}`)
		ext := EgressProxyExtension(raw)
		payload, ok := ParseEgressProxy(&anypb.Any{TypeUrl: EgressProxyURLs[1], Value: ext.Value})
		if !ok || !payload.Enabled || payload.URL != "socks5://p:1080" {
			t.Fatalf("parse = %+v ok=%v", payload, ok)
		}
	})
	t.Run("raw tables", func(t *testing.T) {
		if ScopeRulesExtension(json.RawMessage("  ")) != nil {
			t.Fatal("an empty rule table must omit the extension")
		}
		if GlobalFenceExtension(nil) != nil {
			t.Fatal("an absent fence must omit the extension")
		}
	})
}

// The verdict and artifact sidecars: known actions only, valid sizes only,
// and both namespace URLs decode.
func TestSidecars(t *testing.T) {
	v := TrafficVerdict{Action: "block", RuleID: "r", Reason: "why", DefaultMissed: true, Passive: false}
	ext := TrafficVerdictExtension(v)
	parsed, ok := ParseTrafficVerdict(&anypb.Any{TypeUrl: ExtensionURLs("TrafficVerdict")[0], Value: ext.Value})
	if !ok || parsed.Action != "block" || parsed.Reason != "why" || !parsed.DefaultMissed {
		t.Fatalf("verdict parse = %+v ok=%v", parsed, ok)
	}
	if _, ok := ParseTrafficVerdict(&anypb.Any{TypeUrl: TrafficVerdictExtensionURL, Value: []byte(`{"action":"wat"}`)}); ok {
		t.Fatal("an unknown action must not parse")
	}

	a := Artifact{Path: ".evidence/x", Size: 2, Data: []byte("hi")}
	extA := ArtifactExtension(a)
	parsedA, ok := ParseArtifact(&anypb.Any{TypeUrl: ExtensionURLs("Artifact")[0], Value: extA.Value})
	if !ok || parsedA.Path != ".evidence/x" || string(parsedA.Data) != "hi" {
		t.Fatalf("artifact parse = %+v ok=%v", parsedA, ok)
	}
	big := Artifact{Path: "big", Size: MaxArtifactBytes + 1, Data: make([]byte, MaxArtifactBytes+1)}
	if _, ok := ParseArtifact(&anypb.Any{TypeUrl: ArtifactExtensionURL, Value: mustJSON(big)}); ok {
		t.Fatal("an oversized artifact must not parse")
	}
}

// TestNodeRouting covers the node-directed traffic sidecar: a well-formed
// payload round-trips with its inner native message untouched, foreign
// payloads are reported as not-mine, and a payload that claimed the namespace
// without decoding returns an error instead.
func TestNodeRouting(t *testing.T) {
	// The inner message is whatever native traffic message the control plane
	// wrapped; this package only carries the Any, so a plain stand-in works.
	inner := &anypb.Any{TypeUrl: "type.googleapis.com/cyber.aop.traffic.ProtocolMessage", Value: []byte("native-bytes")}
	payload, err := NodeRoutingPayload(NodeRouting{Node: "scan_1", Message: inner})
	if err != nil {
		t.Fatal(err)
	}
	if !IsNodeRouting(payload) {
		t.Fatal("the built payload is not recognized")
	}
	routing, err := ParseNodeRouting(payload)
	if err != nil || routing.Node != "scan_1" || string(routing.Message.Value) != "native-bytes" {
		t.Fatalf("parse = %+v err=%v", routing, err)
	}

	if IsNodeRouting(&anypb.Any{TypeUrl: RunGoalExtensionURL}) {
		t.Fatal("a foreign namespace must not be claimed")
	}
	if _, err := ParseNodeRouting(&anypb.Any{TypeUrl: NodeRoutingExtensionURL, Value: []byte(`{"node":"scan_1"}`)}); err == nil {
		t.Fatal("a missing traffic message must fail to parse")
	}
	if _, err := NodeRoutingPayload(NodeRouting{Message: inner}); err == nil {
		t.Fatal("a payload without a node must be rejected")
	}
}

func mustJSON(v any) []byte {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return raw
}

// 一个默认项目的案例目录自带 36 条内置知识库（每条一个文件），加上身份、
// 输入清单、任务书归档与技能共 44 个文件——旧的 16 文件上限让每一次派发
// 到不共享目录的节点都失败。文件数的边界要装得下一个默认项目；真正的
// 预算是字节（单文件 8 MiB、合计 64 MiB）。MaxSeedFiles+1 仍拒绝。
func TestCaseSeedExtensionCarriesADefaultProject(t *testing.T) {
	files := make([]CaseSeedFile, 44)
	for i := range files {
		files[i] = CaseSeedFile{Path: fmt.Sprintf(".zrcin/kb/entry-%02d.json", i), Mode: 0o600, Data: []byte("{}")}
	}
	ext, err := CaseSeedExtension(files)
	if err != nil {
		t.Fatalf("a default project's 44 seed files exceed the file limit: %v", err)
	}
	decoded, err := ParseCaseSeed(ext)
	if err != nil || len(decoded) != 44 {
		t.Fatalf("round trip = %d files, err=%v, want 44", len(decoded), err)
	}
	over := make([]CaseSeedFile, MaxSeedFiles+1)
	for i := range over {
		over[i] = CaseSeedFile{Path: fmt.Sprintf("f-%04d", i), Data: []byte("x")}
	}
	if _, err := CaseSeedExtension(over); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("%d-file limit", MaxSeedFiles)) {
		t.Fatalf("MaxSeedFiles+1 files: err=%v, want the file-limit refusal", err)
	}
}
