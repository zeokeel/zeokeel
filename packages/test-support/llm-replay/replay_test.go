// Port of DSH packages/test-support/llm-replay/tests/llm-replay.spec.ts plus
// the fixture-parsing cases the DSH spec covers through the snapshot suite.
//
// testdata/ holds the parent and child sessions of DSH's committed
// `subagent-parallel` scenario (copied from the v3→v4 migration corpus), which
// is exactly the projected-fixture shape replay consumes.

package llmreplay_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	llmreplay "github.com/zeokeel/zeokeel/packages/test-support/llm-replay"
)

// fixturePath resolves one committed testdata file.
func fixturePath(name string) string { return filepath.Join("testdata", name) }

// readFixture reads one committed testdata file.
func readFixture(t *testing.T, name string) string {
	t.Helper()
	text, err := os.ReadFile(fixturePath(name))
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

// newRoot mounts the llm runtime and returns it.
func newRoot(t *testing.T) (cordis.Context, *llm.LlmRuntime) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(llm.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	runtime, ok := cordis.Get(root, llm.Key)
	if !ok || runtime == nil {
		t.Fatal("llm service missing")
	}
	return root, runtime
}

// collect drains one stream.
func collect(t *testing.T, stream llm.ChunkStream) ([]llm.StreamChunk, error) {
	t.Helper()
	chunks := make([]llm.StreamChunk, 0)
	var firstErr error
	for chunk, err := range stream {
		if err != nil {
			firstErr = err
			break
		}
		chunks = append(chunks, chunk)
	}
	return chunks, firstErr
}

func TestParsesProjectedSessionFixtures(t *testing.T) {
	events, err := llmreplay.ParseSessionLog(readFixture(t, "session.v3.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if len(events) == 0 {
		t.Fatal("no events")
	}
	if events[0].Type != "permission/preset" {
		t.Fatalf("first event = %q", events[0].Type)
	}
	for index, event := range events {
		if int(event.Seq) != index {
			t.Fatalf("event %d seq = %d", index, event.Seq)
		}
		if event.Time != 0 {
			t.Fatalf("event %d time = %d, want the projected zero timestamp", index, event.Time)
		}
	}
	id, createdAt, inherited, err := llmreplay.ParseSessionHeader(readFixture(t, "session.v3.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if createdAt != 1783352126000 {
		t.Fatalf("createdAt = %v", createdAt)
	}
	if id == "" {
		t.Fatal("empty id")
	}
	if inherited != 0 {
		t.Fatalf("inheritedEventCount = %d", inherited)
	}
}

func TestRejectsMalformedProjectedFixtures(t *testing.T) {
	cases := []struct {
		name string
		text string
		want string
	}{
		{"no header", "", "must start with a session header"},
		{"header only", `{"type":"session","version":4,"id":"x","createdAt":1,"cwd":"/w","isSeeded":false,"delegationDepth":0}`, "ok"},
		{"invalid json", "{\"type\":\"session\"\n", "contains invalid JSON"},
		{"non object", `[{"type":"session"}]`, "must be a JSON object"},
		{"mixed envelopes", strings.Join([]string{
			`{"type":"session","version":0,"id":"x","createdAt":1,"cwd":"/w"}`,
			`{"type":"turn/start","data":{"turn":1}}`,
			`{"type":"turn/end","seq":1,"time":1,"data":{"turn":1,"reason":{"kind":"stop"}}}`,
		}, "\n"), "cannot mix projected and complete body rows"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := llmreplay.ParseSessionLog(testCase.text)
			if testCase.want == "ok" {
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("err = %v, want %q", err, testCase.want)
			}
		})
	}
}

func TestDerivesOneEntryPerRecordedModelCall(t *testing.T) {
	events, err := llmreplay.ParseSessionLog(readFixture(t, "session.v3.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	script, err := llmreplay.DeriveReplayScript(events)
	if err != nil {
		t.Fatal(err)
	}
	if len(script) != 2 {
		t.Fatalf("script = %d entries, want 2", len(script))
	}
	for index, entry := range script {
		if entry.Kind != llmreplay.EntryChunks {
			t.Fatalf("entry %d kind = %q", index, entry.Kind)
		}
		if len(entry.Chunks) == 0 || entry.Chunks[len(entry.Chunks)-1].Type != llm.ChunkFinish {
			t.Fatalf("entry %d does not end with a finish chunk", index)
		}
	}
	last := script[1].Chunks
	found := ""
	for _, chunk := range last {
		if chunk.Block != nil && chunk.Block.Type == llm.BlockText {
			found = chunk.Block.Text
		}
	}
	if found != "PARENT_DONE" {
		t.Fatalf("last recorded text = %q", found)
	}
}

func TestRejectsAStreamThatEndedWithoutAFinishChunk(t *testing.T) {
	events, err := llmreplay.ParseSessionLog(readFixture(t, "session.v3.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	// Drop the trailing finish chunk of the last settlement.
	for index := len(events) - 1; index >= 0; index-- {
		if events[index].Type != session.EventAssistantMessage {
			continue
		}
		var data map[string]any
		encoded, _ := json.Marshal(events[index].Data)
		if err := json.Unmarshal(encoded, &data); err != nil {
			t.Fatal(err)
		}
		stream, _ := data["stream"].([]any)
		data["stream"] = stream[:len(stream)-1]
		events[index].Data = data
		break
	}
	if _, err := llmreplay.DeriveReplayScript(events); err == nil ||
		!strings.Contains(err.Error(), "needs a replay.override.json sidecar") {
		t.Fatalf("err = %v", err)
	}
}

func TestReplaysRecordedStreamsThroughTheLlmRuntime(t *testing.T) {
	root, runtime := newRoot(t)
	handle, err := llmreplay.InstallLlmReplay(root, llmreplay.ReplayConfig{File: fixturePath("session.v3.jsonl")})
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Dispose()

	request := func(sessionID string) *llm.GenerateOptions {
		return &llm.GenerateOptions{
			Provider:  "deepseek-official",
			Model:     "deepseek-v4-flash",
			SessionID: sessionID,
			Messages: []llm.Message{llm.CreateUserMessage(
				[]llm.ContentBlock{llm.TextBlock("run it")}, llm.MessageSource{Kind: llm.SourceUser})},
			Signal: context.Background(),
		}
	}
	first, err := collect(t, runtime.Stream(request("live-parent")))
	if err != nil {
		t.Fatalf("first stream: %v", err)
	}
	if len(first) == 0 || first[len(first)-1].Type != llm.ChunkFinish {
		t.Fatalf("first stream = %+v", first)
	}
	toolCall := ""
	for _, chunk := range first {
		if chunk.Block != nil && chunk.Block.Type == llm.BlockToolCall {
			toolCall = chunk.Block.Name
		}
	}
	if toolCall != "subagent" {
		t.Fatalf("replayed tool name = %q", toolCall)
	}
	second, err := collect(t, runtime.Stream(request("live-parent")))
	if err != nil {
		t.Fatalf("second stream: %v", err)
	}
	text := ""
	for _, chunk := range second {
		if chunk.Block != nil && chunk.Block.Type == llm.BlockText {
			text = chunk.Block.Text
		}
	}
	if text != "PARENT_DONE" {
		t.Fatalf("replayed text = %q", text)
	}
	if err := handle.AssertConsumed(); err != nil {
		t.Fatalf("AssertConsumed: %v", err)
	}
}

func TestFailsLoudOnScriptExhaustionAndUnrecordedSessions(t *testing.T) {
	root, runtime := newRoot(t)
	handle, err := llmreplay.InstallLlmReplay(root, llmreplay.ReplayConfig{
		File: fixturePath("session.v3.jsonl"), OverrideFile: "",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Dispose()
	request := &llm.GenerateOptions{
		Provider: "deepseek-official", Model: "deepseek-v4-flash", SessionID: "live-parent",
		Messages: []llm.Message{llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("go")}, llm.MessageSource{Kind: llm.SourceUser})},
	}
	if _, err := collect(t, runtime.Stream(request)); err != nil {
		t.Fatal(err)
	}
	if _, err := collect(t, runtime.Stream(request)); err != nil {
		t.Fatal(err)
	}
	if _, err := collect(t, runtime.Stream(request)); err == nil ||
		!strings.Contains(err.Error(), "script exhausted") {
		t.Fatalf("err = %v", err)
	}
	if err := handle.AssertConsumed(); err != nil {
		t.Fatalf("AssertConsumed after full consumption: %v", err)
	}

	otherRoot, otherRuntime := newRoot(t)
	otherHandle, err := llmreplay.InstallLlmReplay(otherRoot, llmreplay.ReplayConfig{File: fixturePath("session.v3.jsonl")})
	if err != nil {
		t.Fatal(err)
	}
	defer otherHandle.Dispose()
	second := *request
	second.SessionID = "live-second"
	if _, err := collect(t, otherRuntime.Stream(&second)); err != nil {
		t.Fatalf("second session: %v", err)
	}
	if err := otherHandle.AssertConsumed(); err == nil ||
		!strings.Contains(err.Error(), "fixture not fully consumed") ||
		!strings.Contains(err.Error(), "consumed 1/2 recorded call(s)") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadsChildScriptsInCreatedAtOrder(t *testing.T) {
	scripts, err := llmreplay.LoadSessionScripts(llmreplay.ReplayConfig{
		File: fixturePath("session.v3.jsonl"), ChildFiles: []string{fixturePath("session.1.v3.jsonl")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(scripts) != 2 || !scripts[0].Primary || scripts[1].Primary {
		t.Fatalf("scripts = %+v", scripts)
	}
	if scripts[1].CreatedAt < scripts[0].CreatedAt {
		t.Fatalf("child precedes parent: %v < %v", scripts[1].CreatedAt, scripts[0].CreatedAt)
	}
	if len(scripts[1].Entries) == 0 {
		t.Fatal("child script has no entries")
	}
}

func TestAppliesOverrideSidecars(t *testing.T) {
	dir := t.TempDir()
	// Whole-script replacement.
	replacement := filepath.Join(dir, "replacement.json")
	if err := os.WriteFile(replacement, []byte(`[{"kind":"chunks","chunks":[{"type":"block-start","index":0,"blockType":"text"},{"type":"block-end","index":0,"block":{"type":"text","text":"replaced"}},{"type":"finish","reason":{"kind":"stop"}}]}]`), 0o644); err != nil {
		t.Fatal(err)
	}
	script, err := llmreplay.LoadReplayScript(llmreplay.ReplayConfig{File: fixturePath("session.v3.jsonl"), OverrideFile: replacement})
	if err != nil {
		t.Fatal(err)
	}
	if len(script) != 1 || script[0].Kind != llmreplay.EntryChunks {
		t.Fatalf("script = %+v", script)
	}

	// Augmentation: patch call 0 and append a retry attempt at the length.
	patch := filepath.Join(dir, "patch.json")
	if err := os.WriteFile(patch, []byte(`{"patches":[
		{"at":0,"entry":{"kind":"throw","chunks":[],"message":"mock 429","code":"RATE_LIMIT","accepted":false}},
		{"at":2,"entry":{"kind":"hang","readyFile":"`+filepath.Join(dir, "ready")+`"}}
	]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	script, err = llmreplay.LoadReplayScript(llmreplay.ReplayConfig{File: fixturePath("session.v3.jsonl"), OverrideFile: patch})
	if err != nil {
		t.Fatal(err)
	}
	if len(script) != 3 {
		t.Fatalf("script = %d entries", len(script))
	}
	if script[0].Kind != llmreplay.EntryThrow || script[0].Message != "mock 429" || script[0].Accepted == nil || *script[0].Accepted {
		t.Fatalf("patched entry = %+v", script[0])
	}
	if script[2].Kind != llmreplay.EntryHang || script[2].ReadyFile == "" {
		t.Fatalf("appended entry = %+v", script[2])
	}
}

func TestRejectsInvalidOverrideSidecars(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		text string
		want string
	}{
		{"not an entry", `[{"kind":"wat"}]`, "has unknown kind"},
		{"chunk type", `[{"kind":"chunks","chunks":[{"type":"nope"}]}]`, "must have a known StreamChunk type"},
		{"throw fields", `[{"kind":"throw","chunks":[],"message":"m"}]`, "has invalid throw-entry fields"},
		{"throw accepted", `[{"kind":"throw","chunks":[],"message":"m","code":"C","accepted":"yes"}]`, "accepted must be a boolean"},
		{"hang ready", `[{"kind":"hang","readyFile":""}]`, "readyFile must be a non-empty string"},
		{"extra field", `{"patches":[],"extra":true}`, "must be a ReplayEntry[] or { patches: [...] }"},
		{"patch at", `{"patches":[{"at":-1,"entry":{"kind":"hang"}}]}`, "at must be a non-negative safe integer"},
		{"patch range", `{"patches":[{"at":9,"entry":{"kind":"hang"}}]}`, "out of range"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			path := filepath.Join(dir, testCase.name+".json")
			if err := os.WriteFile(path, []byte(testCase.text), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := llmreplay.LoadReplayScript(llmreplay.ReplayConfig{File: fixturePath("session.v3.jsonl"), OverrideFile: path})
			if err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("err = %v, want %q", err, testCase.want)
			}
		})
	}
}

func TestResolvesFromRequestPlaceholders(t *testing.T) {
	entry := llmreplay.ReplayEntry{Kind: llmreplay.EntryChunks, Chunks: []llm.StreamChunk{
		llm.BlockStartChunk(0, llm.BlockToolCall),
		llm.BlockEndChunk(0, llm.ToolCallBlock("call-1", "goal", `{"id":"{{fromRequest:goal_[0-9a-f]{8}}}"}`)),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil),
	}}
	messages := []llm.Message{llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock("first goal_1111aaaa then goal_2222bbbb")},
		llm.MessageSource{Kind: llm.SourceUser})}
	resolved, err := llmreplay.ResolveScriptedEntry(entry, messages)
	if err != nil {
		t.Fatal(err)
	}
	arguments := resolved.Chunks[1].Block.Arguments
	if !strings.Contains(arguments, "goal_2222bbbb") {
		t.Fatalf("arguments = %s, want the LAST corpus match", arguments)
	}
	// No match and an invalid pattern both fail loud.
	if _, err := llmreplay.ResolveScriptedEntry(llmreplay.ReplayEntry{Kind: llmreplay.EntryHang,
		ReadyFile: "{{fromRequest:nothing_here}}"}, messages); err == nil ||
		!strings.Contains(err.Error(), "matched nothing") {
		t.Fatalf("err = %v", err)
	}
	if _, err := llmreplay.ResolveScriptedEntry(llmreplay.ReplayEntry{Kind: llmreplay.EntryHang,
		ReadyFile: "{{fromRequest:([}}"}, messages); err == nil {
		t.Fatal("invalid pattern accepted")
	}
}

func TestMaterializesSessionTokens(t *testing.T) {
	entry := llmreplay.ReplayEntry{Kind: llmreplay.EntryChunks, Chunks: []llm.StreamChunk{
		llm.BlockEndChunk(0, llm.TextBlock("{{session:1}}")),
	}}
	resolved, err := llmreplay.MaterializeSessionTokens(entry, []string{"live-parent"})
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Chunks[0].Block.Text != "live-parent" {
		t.Fatalf("text = %q", resolved.Chunks[0].Block.Text)
	}
	if _, err := llmreplay.MaterializeSessionTokens(entry, []string{}); err == nil ||
		!strings.Contains(err.Error(), "was used before that recorded session bound") {
		t.Fatalf("err = %v", err)
	}
}

func TestValidatesTheProviderCatalog(t *testing.T) {
	root, _ := newRoot(t)
	bad := []struct {
		name   string
		config llmreplay.Config
		want   string
	}{
		{"missing fixture", llmreplay.Config{}, "a fixture path is required"},
		{"system prompt update", llmreplay.Config{File: fixturePath("session.v3.jsonl"), Providers: []llmreplay.ReplayProviderConfig{{
			ID: "p", Models: []llmreplay.ReplayModelConfig{{ID: "m", SystemPromptUpdate: "always"}},
		}}}, `systemPromptUpdate must be "in-history" when present`},
		{"tool update", llmreplay.Config{File: fixturePath("session.v3.jsonl"), Providers: []llmreplay.ReplayProviderConfig{{
			ID: "p", Models: []llmreplay.ReplayModelConfig{{ID: "m", ToolUpdate: "sometimes"}},
		}}}, `toolUpdate must be "in-history" or "addition-only" when present`},
	}
	for _, testCase := range bad {
		t.Run(testCase.name, func(t *testing.T) {
			fiber, err := root.Plugin(&llmreplay.Plugin{}, map[string]any{
				"file": testCase.config.File,
				"providers": func() []any {
					out := make([]any, 0, len(testCase.config.Providers))
					for _, provider := range testCase.config.Providers {
						models := make([]any, 0, len(provider.Models))
						for _, model := range provider.Models {
							models = append(models, map[string]any{
								"id": model.ID, "systemPromptUpdate": model.SystemPromptUpdate, "toolUpdate": model.ToolUpdate,
							})
						}
						out = append(out, map[string]any{"id": provider.ID, "models": models})
					}
					return out
				}(),
			})
			if err == nil && fiber.State() != cordis.Active {
				err = fiber.Error()
			}
			if err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("err = %v, want %q", err, testCase.want)
			}
		})
	}
}

func TestPluginMountsAReplayOnlyProviderCatalog(t *testing.T) {
	root, runtime := newRoot(t)
	fiber, err := root.Plugin(&llmreplay.Plugin{}, map[string]any{
		"file": fixturePath("session.v3.jsonl"),
		"providers": []any{map[string]any{
			"id": "deepseek-official", "name": "DeepSeek",
			"models": []any{map[string]any{"id": "deepseek-v4-flash", "contextWindow": 128000}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if fiber.State() != cordis.Active {
		t.Fatalf("plugin state = %v (%v)", fiber.State(), fiber.Error())
	}
	models, err := runtime.ListModels("deepseek-official")
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].ID != "deepseek-v4-flash" {
		t.Fatalf("models = %+v", models)
	}
	info, err := runtime.ResolveModelInfo(context.Background(), "deepseek-official", "deepseek-v4-flash")
	if err != nil {
		t.Fatal(err)
	}
	if info.Context == nil || info.Context.ContextWindow != 128000 {
		t.Fatalf("resolved = %+v", info)
	}
	if _, err := collect(t, runtime.Stream(&llm.GenerateOptions{
		Provider: "deepseek-official", Model: "deepseek-v4-flash", SessionID: "live-parent",
		Messages: []llm.Message{llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("go")}, llm.MessageSource{Kind: llm.SourceUser})},
	})); err != nil {
		t.Fatalf("stream: %v", err)
	}
}

// TestReplaysARecordedJourneyThroughTheRealAgentLoop is the Go-side proof of
// the acceptance "真实模型旅程的录制回放": the recorded fixture drives the real
// agent loop with no provider key. The recorded `subagent` calls fail as
// UNKNOWN_TOOL (this composition mounts no subagent tool), which is exactly
// what the durable log then shows; the second replayed call still settles the
// turn.
func TestReplaysARecordedJourneyThroughTheRealAgentLoop(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, nil); err != nil {
		t.Fatal(err)
	}
	handle, err := llmreplay.InstallLlmReplay(root, llmreplay.ReplayConfig{File: fixturePath("session.v3.jsonl")})
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Dispose()
	harness, err := agentlooptestkit.MountHarness(root)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := harness.Create("live-journey", &coreagent.AgentOptions{
		Provider: "deepseek-official", Model: "deepseek-v4-flash",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.Followup(llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock("delegate twice")}, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	waitCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := agent.WhenIdle(waitCtx); err != nil {
		t.Fatalf("agent did not become idle: %v", err)
	}
	assistantText := ""
	assistantMessages := 0
	for _, event := range agent.Session().Events() {
		if event.Type != session.EventAssistantMessage {
			continue
		}
		assistantMessages++
		data, err := session.DecodeData[session.AssistantMessageData](event)
		if err != nil {
			t.Fatal(err)
		}
		for _, block := range data.Message.Content {
			if block.Type == llm.BlockText {
				assistantText = block.Text
			}
		}
	}
	if assistantMessages != 2 {
		t.Fatalf("assistant messages = %d, want the 2 recorded settlements", assistantMessages)
	}
	if assistantText != "PARENT_DONE" {
		t.Fatalf("final assistant text = %q", assistantText)
	}
	if err := handle.AssertConsumed(); err != nil {
		t.Fatalf("AssertConsumed: %v", err)
	}
}

// TestAcceptsBothBadgeTextSpellings proves the row's badge field keeps DSH's
// union (`string | { en: string; … }`): DSH declares no runtime schema for this
// row, so both spellings must reach `displayableBadge` unchanged.
func TestAcceptsBothBadgeTextSpellings(t *testing.T) {
	root, runtime := newRoot(t)
	fiber, err := root.Plugin(&llmreplay.Plugin{}, map[string]any{
		"file": fixturePath("session.v3.jsonl"),
		"providers": []any{map[string]any{
			"id": "deepseek-official",
			"models": []any{
				map[string]any{"id": "literal", "badge": map[string]any{"text": "beta", "tone": "info"}},
				map[string]any{"id": "translated", "badge": map[string]any{"text": map[string]any{"en": "Beta", "zh-cn": "测试"}, "tone": "warning"}},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if fiber.State() != cordis.Active {
		t.Fatalf("plugin state = %v (%v)", fiber.State(), fiber.Error())
	}
	models, err := runtime.ListModels("deepseek-official")
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 {
		t.Fatalf("models = %+v", models)
	}
	for index, want := range []struct{ id, text, tone string }{
		{"literal", "beta", "info"},
		{"translated", "Beta", "warning"},
	} {
		badge := models[index].Badge
		if models[index].ID != want.id || badge == nil || badge.Tone != want.tone {
			t.Fatalf("model %d = %+v", index, models[index])
		}
		text := badge.Text.Text
		if !badge.Text.IsPlain() {
			text, _ = badge.Text.Get("en")
		}
		if text != want.text {
			t.Fatalf("model %d badge text = %q want %q", index, text, want.text)
		}
	}

	// The rejection cases still run: a blank text and an unknown tone fail.
	for _, badge := range []map[string]any{
		{"text": "", "tone": "info"},
		{"text": map[string]any{"en": "  "}, "tone": "info"},
		{"text": map[string]any{"zh-cn": "测试"}, "tone": "info"},
		{"text": "beta", "tone": "critical"},
	} {
		fiber, err := root.Plugin(&llmreplay.Plugin{}, map[string]any{
			"file": fixturePath("session.v3.jsonl"),
			"providers": []any{map[string]any{
				"id": "bad", "models": []any{map[string]any{"id": "m", "badge": badge}},
			}},
		})
		if err == nil && fiber.State() != cordis.Active {
			err = fiber.Error()
		}
		if err == nil || !strings.Contains(err.Error(), "badge needs non-blank text or translations") {
			t.Fatalf("badge %v: err = %v", badge, err)
		}
	}
}

// TestPreservesProjectedRequestToolsAndCwdTokens covers DSH's
// `encodeCurrentSessionSnapshotFixture`: a migrated fixture keeps the projected
// `{{tools}}` request header token and the `{{cwd}}` header token, which is what
// makes a recorded session comparable with a fresh run.
func TestPreservesProjectedRequestToolsAndCwdTokens(t *testing.T) {
	text := readFixture(t, "session.v3.jsonl")
	migrated, err := llmreplay.PrepareSessionSnapshotFixtureForComparison(text)
	if err != nil {
		t.Fatal(err)
	}
	rows := strings.Split(strings.TrimSpace(migrated), "\n")
	if !strings.Contains(rows[0], `"cwd":"{{cwd}}`) {
		t.Fatalf("header lost the cwd token: %s", rows[0])
	}
	found := false
	for _, row := range rows[1:] {
		if !strings.Contains(row, `"type":"request/header"`) {
			continue
		}
		found = true
		if !strings.Contains(row, `"tools":"{{tools}}"`) {
			t.Fatalf("request/header row lost the tools token: %s", row)
		}
	}
	if !found {
		t.Fatal("fixture has no request/header row to check")
	}
}
