// Port of DSH packages/experimental/deepseek-chat-import/tests/resume.host.spec.ts.
//
// An imported Session resumes through the production agent loop with the
// imported history as model context. DSH mounts
// `@deepseek-ai/dsh-agent-loop-testkit`; Go has no exported testkit, so the
// same real services (llm, session, projection, system prompt, tools, native
// tool registry, agent registry, JSONL persistence, agent loop) are mounted
// directly, with a scripted adapter in place of DSH's MockAdapter.

package deepseekchatimport

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	agentloop "github.com/zeokeel/zeokeel/packages/core/agent-loop"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// scriptedAdapter answers each request with the next scripted text reply.
type scriptedAdapter struct {
	mu       sync.Mutex
	replies  []string
	requests []*llm.GenerateOptions
}

func (a *scriptedAdapter) ResolveModel(_ context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	return llm.LlmResolvedModelInfo{LlmModelInfo: llm.LlmModelInfo{Provider: provider, ID: model, Name: model}}, nil
}

func (a *scriptedAdapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	return func(yield func(llm.StreamChunk, error) bool) {
		a.mu.Lock()
		a.requests = append(a.requests, options)
		if len(a.replies) == 0 {
			a.mu.Unlock()
			yield(llm.StreamChunk{}, errors.New("scripted adapter: script exhausted"))
			return
		}
		text := a.replies[0]
		a.replies = a.replies[1:]
		a.mu.Unlock()
		for _, chunk := range []llm.StreamChunk{
			llm.BlockStartChunk(0, llm.BlockText),
			llm.TextDeltaChunk(0, text),
			llm.BlockEndChunk(0, llm.TextBlock(text)),
			llm.UsageChunk(llm.TokenUsage{InputTokens: 10, OutputTokens: len([]rune(text))}),
			llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
		} {
			if !yield(chunk, nil) {
				return
			}
		}
	}
}

func (a *scriptedAdapter) recorded() []*llm.GenerateOptions {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]*llm.GenerateOptions{}, a.requests...)
}

func blockText(t *testing.T, content []llm.ContentBlock) string {
	t.Helper()
	parts := []string{}
	for _, block := range jsonOf(t, content).([]any) {
		item := block.(obj)
		switch item["type"] {
		case "text", "reasoning":
			parts = append(parts, item["type"].(string)+":"+item["text"].(string))
		case "tool-call":
			parts = append(parts, "call:"+item["name"].(string))
		default:
			parts = append(parts, item["type"].(string))
		}
	}
	return strings.Join(parts, " | ")
}

func TestResumeContinuesAnImportedConversation(t *testing.T) {
	dir := t.TempDir()
	conversation := obj{
		"id": "c1", "title": "Bus route", "inserted_at": at(0),
		"messages": []obj{
			{"id": 1, "parent_id": nil, "role": "USER", "status": "FINISHED", "inserted_at": at(1_000), "fragments": []obj{{"type": "REQUEST", "content": "Find a bus route"}}},
			{"id": 2, "parent_id": 1, "role": "ASSISTANT", "status": "FINISHED", "inserted_at": at(1_000), "fragments": []obj{
				{"type": "THINK", "content": "Search first.", "elapsed_secs": 1},
				{"type": "TOOL_SEARCH", "queries": []any{"bus route"}, "results": []any{obj{"url": "https://a.example/", "title": "A", "snippet": "Bus 1", "published_at": nil, "site_name": nil}}},
				{"type": "THINK", "content": "Found it.", "elapsed_secs": 1},
				{"type": "RESPONSE", "content": "Take bus 1."},
			}},
			{"id": 3, "parent_id": 2, "role": "USER", "status": "FINISHED", "inserted_at": at(5_000), "fragments": []obj{{"type": "REQUEST", "content": "Anything faster?"}}},
			{"id": 4, "parent_id": 3, "role": "ASSISTANT", "status": "CONTENT_FILTER", "inserted_at": at(5_000), "fragments": []obj{{"type": "RESPONSE", "content": "withdrawn answer"}}},
		},
	}
	archive := zipSync(t,
		textEntry("manifest.json", `{"export_format_version":3}`),
		textEntry("chat_session_index.json", jsonText(t, []obj{{"id": "c1", "title": "Bus route", "pinned": false, "inserted_at": at(0), "updated_at": at(5_000), "message_count": 4}})),
		textEntry("chat_sessions/c1.json", jsonText(t, conversation)),
	)

	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{llm.Plugin{}, nil},
		{session.Plugin{}, nil},
		{sessionprojection.Plugin{}, nil},
		{&systemprompt.Plugin{}, nil},
		{&tools.Plugin{}, nil},
		{toolregistrynative.Plugin{}, nil},
		{&coreagent.Plugin{}, nil},
		{sessionpersistencejsonl.Plugin{}, map[string]any{"root": filepath.Join(dir, "sessions"), "compression": "none"}},
		{&agentloop.Plugin{}, map[string]any{"agents": []any{}, "maxParallelToolCalls": float64(agentloop.DefaultMaxParallelToolCalls)}},
	} {
		fiber, err := root.Plugin(step.plugin, step.config)
		if err == nil && fiber.State() != cordis.Active {
			err = fiber.Error()
		}
		if err != nil {
			t.Fatalf("%s: %v", step.plugin.Name(), err)
		}
	}
	runtime, _ := cordis.Get(root, llm.Key)
	adapter := &scriptedAdapter{replies: []string{"Bus 2 is faster."}}
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}

	workspacePath := filepath.Join(dir, "workspace")
	if err := os.Mkdir(workspacePath, 0o755); err != nil {
		t.Fatal(err)
	}
	persistence, _ := cordis.Get(root, sessionpersistence.Key)
	result, err := ImportDeepseekChatExport(context.Background(), DeepseekChatImportDependencies{
		Persistence:         persistenceAdapter{persistence},
		WorkspaceRegistered: func(string) bool { return true },
		CreateID:            randomUUID,
		Warn:                func(message string) { t.Errorf("warning: %s", message) },
	}, DeepseekChatImportRequest{
		Archive:    archive,
		Workspace:  DeepseekChatImportWorkspace{ID: "workspace", Path: workspacePath, AttachSession: func(session.SessionID) error { return nil }},
		Limits:     ImportLimits{MaxSessions: 10, MaxEntryBytes: 1024 * 1024, MaxTitleBytes: 80},
		OnProgress: func(int, int) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.WorkspacePath != workspacePath {
		t.Fatalf("workspacePath = %q", result.WorkspacePath)
	}

	sessionID := session.SessionID(result.SessionIDs[0])
	agents, _ := cordis.Get(root, coreagent.Key)
	handle, err := agents.Resume(root, coreagent.ResumeAgentOptions{ResumeSessionID: sessionID, AgentOptions: &coreagent.AgentOptions{Provider: "mock", Model: "mock"}})
	if err != nil {
		t.Fatal(err)
	}
	disposed := false
	t.Cleanup(func() {
		if !disposed {
			_ = handle.Dispose()
		}
	})
	if err := handle.Agent.Followup(llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("Thanks")}, llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	idle, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := handle.Agent.WhenIdle(idle); err != nil {
		t.Fatal(err)
	}

	requests := adapter.recorded()
	if len(requests) != 1 {
		t.Fatalf("%d requests", len(requests))
	}
	visible := []string{}
	systems := 0
	for _, message := range requests[0].Messages {
		if message.Role == "system" {
			systems++
			continue
		}
		if message.Role == "user" && message.Source.Kind != llm.SourceUser {
			continue
		}
		visible = append(visible, message.Role+" "+blockText(t, message.Content))
	}
	if len(visible) != 5 || visible[0] != "user text:Find a bus route" || visible[1] != "assistant reasoning:Search first. | call:web_search" ||
		!regexp.MustCompile(`^tool text:External web content follows\.`).MatchString(visible[2]) ||
		visible[3] != "assistant reasoning:Found it. | text:Take bus 1." || visible[4] != "user text:Thanks" {
		t.Fatalf("visible = %q", visible)
	}
	// The question whose reply was withdrawn is left out together with the reply.
	if regexp.MustCompile(`withdrawn answer|Anything faster`).MatchString(string(mustJSON(t, requests[0].Messages))) {
		t.Fatal("a withdrawn question reached the model")
	}
	// The resumed Agent replaces the imported empty system head instead of appending a second prompt.
	if systems != 1 {
		t.Fatalf("%d system messages", systems)
	}
	live := handle.Agent.Session()
	events := live.Events()
	heads := []session.SessionEvent{}
	for _, event := range events {
		if event.Type == "system/message" {
			heads = append(heads, event)
		}
	}
	if len(heads) != 2 {
		t.Fatalf("%d system messages", len(heads))
	}
	hasContent := func(event session.SessionEvent) bool {
		content := jsonOf(t, event).(obj)["data"].(obj)["message"].(obj)["content"].([]any)
		return len(content) > 0
	}
	if *heads[0].SurfaceOp != session.AppendOp || hasContent(heads[0]) ||
		*heads[1].SurfaceOp != session.ReplaceOp(heads[0].Seq, heads[0].Seq) || !hasContent(heads[1]) {
		t.Fatalf("system heads = %+v", heads)
	}
	surfaced := []session.SessionSeq{}
	for _, seq := range live.Surface().Nodes() {
		if int(seq) < len(events) && events[seq].Type == "system/message" {
			surfaced = append(surfaced, seq)
		}
	}
	if !reflect.DeepEqual(surfaced, []session.SessionSeq{heads[1].Seq}) {
		t.Fatalf("surface system nodes = %v", surfaced)
	}

	// Reading the stored log back runs the released-format relationship checks.
	if err := handle.Dispose(); err != nil {
		t.Fatal(err)
	}
	disposed = true
	reopened, err := persistence.Open(context.Background(), sessionID, sessionpersistence.AccessRead)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	stored, err := reopened.Read(context.Background(), 0, sessionpersistence.ReadAll)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(eventTypes(stored.Events), eventTypes(events)) {
		t.Fatalf("stored types = %v\nlive types = %v", eventTypes(stored.Events), eventTypes(events))
	}
}
