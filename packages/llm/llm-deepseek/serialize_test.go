// Port of DSH packages/llm/llm-deepseek/tests/serialize.spec.ts (request
// conversion, durable replay validation, validated configuration).

package llmdeepseek

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

func mustConnection(t *testing.T, options Options) *DeepSeekConnectionOptions {
	t.Helper()
	connection, err := ResolveAdapterOptions(options, nil)
	if err != nil {
		t.Fatal(err)
	}
	return connection
}

func userMsg(text ...string) llm.Message {
	value := "hello"
	if len(text) > 0 {
		value = text[0]
	}
	return llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(value)}, llm.MessageSource{Kind: llm.SourceUser})
}

func callBlock(id ...string) llm.ContentBlock {
	value := "a"
	if len(id) > 0 {
		value = id[0]
	}
	return llm.ToolCallBlock(llm.ToolCallID(value), "read", `{"path":"a"}`)
}

func assistantMsg(content ...llm.ContentBlock) llm.Message {
	return llm.CreateAssistantMessage(content, llm.AssistantProviderMetadata{Provider: "deepseek-official", Model: testModel})
}

func resultMsg(id string, content ...llm.ContentBlock) llm.Message {
	if content == nil {
		content = []llm.ContentBlock{llm.TextBlock("result")}
	}
	return llm.CreateToolResultMessage(llm.ToolResultMessageInput{CallID: llm.ToolCallID(id), Content: content})
}

// wire serializes history and returns the request JSON as a generic map plus
// its exact encoding.
func wire(t *testing.T, connection *DeepSeekConnectionOptions, history []llm.Message, overrides ...func(*llm.GenerateOptions)) (map[string]any, string, error) {
	t.Helper()
	options := testOptions(append([]func(*llm.GenerateOptions){func(o *llm.GenerateOptions) { o.Messages = history }}, overrides...)...)
	request, err := Serialize(options, connection, history, nil, func(llm.ImageAttachmentRef) *llm.ImageAttachmentAccess { return nil }, nil, nil)
	if err != nil {
		return nil, "", err
	}
	encoded, err := request.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	var value map[string]any
	if err := json.Unmarshal(encoded, &value); err != nil {
		t.Fatal(err)
	}
	return value, string(encoded), nil
}

func messagesJSON(t *testing.T, value map[string]any) string {
	t.Helper()
	encoded, _ := json.Marshal(value["messages"])
	return string(encoded)
}

func TestOmitsEmptyAssistantTextKeepsIdsAndSignatures(t *testing.T) {
	connection := mustConnection(t, Options{})
	id := "toolu_example|toolu_example"
	replay, _ := json.Marshal(ReplayState(testModel, []ReplayBlock{{Type: "text"}, {Type: "reasoning", Signature: ptr("signed")}, {Type: "tool-call"}, {Type: "text"}}))
	message := llm.CreateAssistantMessage([]llm.ContentBlock{llm.TextBlock(""), llm.ReasoningBlock("reason"), callBlock(id), llm.TextBlock("")},
		llm.AssistantProviderMetadata{Provider: "deepseek-official", Model: testModel, ReplayState: replay})
	value, _, err := wire(t, connection, []llm.Message{userMsg(), assistantMsg(llm.TextBlock("")), message, resultMsg(id)})
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"content":[{"text":"hello","type":"text"}],"role":"user"},{"content":[{"signature":"signed","thinking":"reason","type":"thinking"},{"id":"toolu_example|toolu_example","input":{"path":"a"},"name":"read","type":"tool_use"}],"role":"assistant"},{"content":[{"content":[{"text":"result","type":"text"}],"is_error":false,"tool_use_id":"toolu_example|toolu_example","type":"tool_result"}],"role":"user"}]`
	if got := messagesJSON(t, value); got != want {
		t.Fatalf("got %s", got)
	}
	value, _, _ = wire(t, connection, []llm.Message{assistantMsg(llm.TextBlock(" "))})
	if got := messagesJSON(t, value); got != `[{"content":[{"text":" ","type":"text"}],"role":"assistant"}]` {
		t.Fatal(got)
	}
}

func TestRejectsToolChangeBlocksInHistory(t *testing.T) {
	connection := mustConnection(t, Options{})
	for _, block := range []llm.ContentBlock{llm.ToolAdditionBlock("search"), llm.ToolRemovalBlock("search")} {
		for _, message := range []llm.Message{
			llm.CreateUserMessage([]llm.ContentBlock{block}, llm.MessageSource{Kind: llm.SourceUser}),
			assistantMsg(block),
			resultMsg("invalid", block),
		} {
			_, _, err := wire(t, connection, []llm.Message{message})
			wantCode(t, err, "UNSUPPORTED_CONTENT")
		}
	}
}

func TestDeclaresDeferredToolsAndPreservesToolLists(t *testing.T) {
	connection := mustConnection(t, Options{})
	tools := []llm.ToolSchema{{Name: "search", Description: "Search", Parameters: json.RawMessage(`{}`), DeferLoading: true}, {Name: "fetch", Description: "Fetch", Parameters: json.RawMessage(`{}`)}}
	_, encoded, err := wire(t, connection, []llm.Message{userMsg()}, func(o *llm.GenerateOptions) { o.Tools = tools })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(encoded, `"tools":[{"name":"search","description":"Search","input_schema":{},"defer_loading":true},{"name":"fetch","description":"Fetch","input_schema":{}}]}`) {
		t.Fatal(encoded)
	}
	value, _, _ := wire(t, connection, []llm.Message{userMsg()})
	if _, ok := value["tools"]; ok {
		t.Fatal("tools present")
	}
	_, encoded, _ = wire(t, connection, []llm.Message{userMsg()}, func(o *llm.GenerateOptions) { o.Tools = []llm.ToolSchema{} })
	if !strings.HasSuffix(encoded, `"tools":[]}`) {
		t.Fatal(encoded)
	}
}

func TestDeveloperToolChangesBecomeSystemUpdate(t *testing.T) {
	connection := mustConnection(t, Options{})
	developer := func(content ...llm.ContentBlock) llm.Message {
		return llm.CreateDeveloperMessage(content, llm.MessageSource{Kind: "tool-registry"})
	}
	changes := developer(llm.ToolAdditionBlock("search"), llm.ToolRemovalBlock("fetch"), llm.TextBlock(""), llm.TextBlock("search replaces fetch"))
	_, encoded, err := wire(t, connection, []llm.Message{userMsg(), changes, assistantMsg(llm.TextBlock("ok"))})
	if err != nil {
		t.Fatal(err)
	}
	want := `"messages":[{"role":"user","content":[{"type":"text","text":"hello"}]},{"role":"system","content":[{"type":"tool_addition","tool":{"type":"tool_reference","name":"search"}},{"type":"tool_removal","tool":{"type":"tool_reference","name":"fetch"}},{"type":"text","text":"search replaces fetch"}]},{"role":"assistant","content":[{"type":"text","text":"ok"}]}]`
	if !strings.Contains(encoded, want) {
		t.Fatal(encoded)
	}
	_, _, err = wire(t, connection, []llm.Message{changes})
	wantCode(t, err, "UNSUPPORTED_CONTENT")
}

func TestGroupsParallelResultsBeforeText(t *testing.T) {
	connection := mustConnection(t, Options{})
	failed := llm.CreateToolResultMessage(llm.ToolResultMessageInput{CallID: "b", Content: []llm.ContentBlock{llm.TextBlock("permission denied")}, IsError: true})
	_, encoded, err := wire(t, connection, []llm.Message{userMsg(), assistantMsg(callBlock(), callBlock("b")), userMsg("follow-up"), resultMsg("a"), failed})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"role":"user","content":[{"type":"tool_result","tool_use_id":"a","content":[{"type":"text","text":"result"}],"is_error":false},{"type":"tool_result","tool_use_id":"b","content":[{"type":"text","text":"permission denied"}],"is_error":true},{"type":"text","text":"follow-up"}]}]`
	if !strings.Contains(encoded, want) {
		t.Fatal(encoded)
	}
}

func TestSystemTextToolsStopAndOutputCap(t *testing.T) {
	connection := mustConnection(t, Options{})
	system := llm.CreateMessage(llm.Message{Role: llm.RoleSystem, Source: llm.MessageSource{Kind: llm.SourceSystemPrompt}, Content: []llm.ContentBlock{llm.TextBlock("instructions")}})
	_, encoded, err := wire(t, connection, []llm.Message{system, userMsg()}, func(o *llm.GenerateOptions) {
		o.System, o.MaxTokens, o.Stop = ptr("top"), ptr(123), []string{"END"}
		o.Tools = []llm.ToolSchema{{Name: "read", Description: "Read a file", Parameters: json.RawMessage(`{"type":"object"}`)}}
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"model":"deepseek-v4-flash","stream":true,"messages":[{"role":"user","content":[{"type":"text","text":"hello"}]}],"max_tokens":123,"thinking":{"type":"enabled"},"output_config":{"effort":"high"},"system":"top\n\ninstructions","stop_sequences":["END"],"tools":[{"name":"read","description":"Read a file","input_schema":{"type":"object"}}]}`
	if encoded != want {
		t.Fatalf("got  %s\nwant %s", encoded, want)
	}
	value, _, _ := wire(t, connection, []llm.Message{userMsg(), system})
	if value["system"] != "instructions" {
		t.Fatal(value["system"])
	}
	value, _, _ = wire(t, connection, []llm.Message{llm.CreateSystemMessage("old"), userMsg(),
		llm.CreateMessage(llm.Message{Role: llm.RoleSystem, Source: llm.MessageSource{Kind: llm.SourceSystemPrompt}, Content: []llm.ContentBlock{}})},
		func(o *llm.GenerateOptions) { o.System = ptr("one-shot prefix") })
	if value["system"] != "one-shot prefix\n\nold" {
		t.Fatal(value["system"])
	}
}

func TestReasoningEffortMapping(t *testing.T) {
	connection := mustConnection(t, Options{})
	for _, effort := range []string{"off", "low", "high", "max"} {
		value, _, err := wire(t, connection, []llm.Message{userMsg()}, func(o *llm.GenerateOptions) { o.ReasoningEffort = llm.ReasoningEffortID(effort) })
		if err != nil {
			t.Fatal(err)
		}
		thinking := value["thinking"].(map[string]any)["type"]
		config, hasConfig := value["output_config"]
		if effort == "off" {
			if thinking != "disabled" || hasConfig {
				t.Fatal(value)
			}
		} else if thinking != "enabled" || config.(map[string]any)["effort"] != effort {
			t.Fatal(value)
		}
	}
	value, _, _ := wire(t, connection, []llm.Message{userMsg()}, func(o *llm.GenerateOptions) { o.ReasoningEffort, o.Temperature = "off", ptr(0.0) })
	if value["temperature"] != 0.0 {
		t.Fatal(value)
	}
	if _, _, err := wire(t, connection, []llm.Message{userMsg()}, func(o *llm.GenerateOptions) { o.ReasoningEffort = "medium" }); err == nil || !strings.Contains(err.Error(), "effort") {
		t.Fatal(err)
	}
	disabled := mustConnection(t, Options{"thinking": "disabled"})
	if _, _, err := wire(t, disabled, []llm.Message{userMsg()}, func(o *llm.GenerateOptions) { o.ReasoningEffort = "high" }); err == nil {
		t.Fatal("effort accepted with thinking disabled")
	}
	capped := mustConnection(t, Options{"models": []any{map[string]any{"id": testModel, "maxTokens": 321.0}}})
	if value, _, _ := wire(t, capped, []llm.Message{userMsg()}); value["max_tokens"] != 321.0 {
		t.Fatal(value["max_tokens"])
	}
}

func TestRejectsUnmatchedToolHistory(t *testing.T) {
	connection := mustConnection(t, Options{})
	for i, history := range [][]llm.Message{
		{resultMsg("a")}, {assistantMsg(callBlock())}, {assistantMsg(callBlock()), userMsg()},
		{assistantMsg(callBlock(), callBlock()), resultMsg("a")}, {assistantMsg(callBlock()), resultMsg("a"), resultMsg("a")},
	} {
		if _, _, err := wire(t, connection, history); err == nil || !strings.Contains(err.Error(), "tool") {
			t.Fatalf("case %d: %v", i, err)
		}
	}
}

func TestMalformedHistoricalToolArgumentsBecomeEmptyInput(t *testing.T) {
	connection := mustConnection(t, Options{})
	for _, arguments := range []string{"{", "", "[]", "null", "42", "true", `"text"`, `{"description":"最快，但"某个说法"没有证据。"}`} {
		message := assistantMsg(llm.ToolCallBlock("a", "read", arguments))
		failed := llm.CreateToolResultMessage(llm.ToolResultMessageInput{CallID: "a", Content: []llm.ContentBlock{llm.TextBlock("Invalid arguments")}, IsError: true})
		_, encoded, err := wire(t, connection, []llm.Message{userMsg(), message, failed, userMsg("Continue")})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(encoded, `{"role":"assistant","content":[{"type":"tool_use","id":"a","name":"read","input":{}}]}`) {
			t.Fatalf("%s: %s", arguments, encoded)
		}
	}
}

func TestToolInputKeyOrderSurvives(t *testing.T) {
	connection := mustConnection(t, Options{})
	message := assistantMsg(llm.ToolCallBlock("a", "read", `{"z":1,"a":{"y":"<&>","b":[1.50,2]}}`))
	_, encoded, err := wire(t, connection, []llm.Message{userMsg(), message, resultMsg("a")})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(encoded, `"input":{"z":1,"a":{"y":"<&>","b":[1.5,2]}}`) {
		t.Fatal(encoded)
	}
}

func TestSignedThinkingAndForeignReasoning(t *testing.T) {
	connection := mustConnection(t, Options{})
	replay, _ := json.Marshal(ReplayState(testModel, []ReplayBlock{{Type: "reasoning", Signature: ptr("signed")}, {Type: "text"}}))
	message := llm.CreateAssistantMessage([]llm.ContentBlock{llm.ReasoningBlock(""), llm.TextBlock("answer")},
		llm.AssistantProviderMetadata{Provider: "deepseek-official", Model: testModel, ReplayState: replay})
	_, encoded, _ := wire(t, connection, []llm.Message{userMsg(), message, userMsg()})
	if !strings.Contains(encoded, `{"role":"assistant","content":[{"type":"thinking","thinking":"","signature":"signed"},{"type":"text","text":"answer"}]}`) {
		t.Fatal(encoded)
	}
	_, encoded, _ = wire(t, connection, []llm.Message{assistantMsg(llm.ReasoningBlock("foreign thought"))})
	if !strings.Contains(encoded, `[{"type":"thinking","thinking":"foreign thought"}]`) {
		t.Fatal(encoded)
	}
}

func TestValidatedConfiguration(t *testing.T) {
	connection := mustConnection(t, Options{})
	info := ModelInfo(connection, "deepseek-official", testModel)
	if info.Context == nil || info.Context.ContextWindow != 1_000_000 || info.DefaultMaxTokens == nil || *info.DefaultMaxTokens != 256_000 ||
		info.Reasoning == nil || len(info.Reasoning.Efforts) != 4 || info.Reasoning.DefaultEffort != "high" {
		t.Fatalf("%+v", info)
	}
	if got := ModelInfo(connection, "deepseek-official", "custom").InputModalities; len(got) != 1 || got[0] != llm.ModalityText {
		t.Fatal(got)
	}
	if ModelInfo(connection, "deepseek-official", "deepseek-flash").ToolUpdate != "addition-only" || ModelInfo(connection, "deepseek-official", testModel).ToolUpdate != "" {
		t.Fatal("tool update")
	}
	capable := mustConnection(t, Options{"models": []any{map[string]any{"id": testModel, "systemPromptUpdate": "in-history"}}})
	if ModelInfo(capable, "deepseek-official", testModel).SystemPromptUpdate != "in-history" || ModelInfo(capable, "deepseek-official", "custom").SystemPromptUpdate != "" {
		t.Fatal("system prompt update")
	}
	if efforts := ModelInfo(mustConnection(t, Options{"thinking": "disabled"}), "deepseek-official", testModel).Reasoning.Efforts; len(efforts) != 1 || efforts[0].ID != "off" || efforts[0].Name != "Off" {
		t.Fatalf("%+v", efforts)
	}
	if got := mustConnection(t, Options{"baseURL": "https://example.com/anthropic///"}).BaseURL; got != "https://example.com/anthropic///" {
		t.Fatal(got)
	}
	for i, invalid := range []Options{
		{"thinking": "disabled", "reasoningEffort": "high"}, {"models": []any{map[string]any{"id": ""}}},
		{"models": []any{map[string]any{"id": "a"}, map[string]any{"id": "a"}}}, {"models": []any{map[string]any{"id": "a", "name": ""}}},
		{"maxInlineRequestImageBytes": 1.0}, {"maxImagesPerRequest": 1.0},
		{"baseURL": "ftp://example.com"}, {"baseURL": "https://user:pass@example.com"},
		{"baseURL": "https://example.com/?key=x"}, {"baseURL": "https://example.com/#x"},
		{"maxTokens": 0.0}, {"streamIdleTimeoutMs": 0.0},
		{"models": []any{map[string]any{"id": testModel, "systemPromptUpdate": "unsupported"}}},
		{"models": []any{map[string]any{"id": testModel, "toolUpdate": "unsupported"}}},
	} {
		if _, err := ResolveAdapterOptions(invalid, nil); err == nil {
			t.Fatalf("case %d accepted", i)
		}
	}
}
