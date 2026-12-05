// End-to-end journey over the real Host transport (internal/gatewaytest):
// empty home → `session/create` → `session/prompt` → `session/follow` streams
// the assistant frames and `turn/end`, and the Session is durably stored.
//
// This is the 阶段 1.8 prerequisite: the browser can send one sentence and
// receive a streaming answer. The model is a scripted fake adapter registered
// through packages/llm/llm (the same shape as
// packages/core/agent-loop/harness_test.go's `mockAdapter`), so the journey
// runs without network access.

package sessioncontroller

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	"github.com/zeokeel/zeokeel/internal/workspacetest"
	remoteaccess "github.com/zeokeel/zeokeel/packages/api/remote-access"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/client/file-upload"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	agentdefaultmodel "github.com/zeokeel/zeokeel/packages/core/agent-default-model"
	agentloop "github.com/zeokeel/zeokeel/packages/core/agent-loop"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	sessiontitle "github.com/zeokeel/zeokeel/packages/session/session-title"
)

// fakeStreamAdapter is a scripted adapter: every model call streams one text
// block and a stop finish.
type fakeStreamAdapter struct {
	requests int
	// release, when non-nil, holds each stream open until it is closed so a
	// test can observe a turn in flight.
	release chan struct{}
}

// Stream implements llm.LlmAdapter.
func (a *fakeStreamAdapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	a.requests++
	text := "hello from the fake model"
	chunks := []llm.StreamChunk{llm.BlockStartChunk(0, llm.BlockText)}
	for _, r := range text {
		chunks = append(chunks, llm.TextDeltaChunk(0, string(r)))
	}
	chunks = append(chunks,
		llm.BlockEndChunk(0, llm.TextBlock(text)),
		llm.UsageChunk(llm.TokenUsage{InputTokens: 5, OutputTokens: len([]rune(text))}),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
	)
	return func(yield func(llm.StreamChunk, error) bool) {
		if a.release != nil {
			select {
			case <-a.release:
			case <-options.Signal.Done():
				yield(llm.StreamChunk{}, options.Signal.Err())
				return
			}
		}
		for _, chunk := range chunks {
			if options.Signal != nil && options.Signal.Err() != nil {
				yield(llm.StreamChunk{}, options.Signal.Err())
				return
			}
			if !yield(chunk, nil) {
				return
			}
		}
	}
}

// composeConversationHost mounts the whole conversation loop on one root.
func composeConversationHost(t *testing.T, home string, adapter *fakeStreamAdapter) *gatewaytest.Host {
	t.Helper()
	attachments := &testAttachmentStore{limits: testImageLimits}
	h := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: session.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: sp.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: sessionpersistencejsonl.Plugin{}, Config: map[string]any{
			"root": filepath.Join(home, "sessions"), "compression": "none",
		}},
		gatewaytest.Step{Plugin: &agent.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: llm.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: &systemprompt.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: &tools.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: toolregistrynative.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: &agentloop.Plugin{}, Config: map[string]any{"agents": []any{}}},
		gatewaytest.Step{Plugin: &commands.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: fslocal.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: &sessiontitle.Plugin{}, Config: map[string]any{
			"fallbackMaxWords": 8, "fallbackMaxBytes": 64, "maxTitleBytes": 200,
		}},
		gatewaytest.Step{Plugin: remoteaccess.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: &agentdefaultmodel.Plugin{}, Config: map[string]any{
			"provider": "mock", "model": "mock",
		}},
		gatewaytest.Step{Plugin: seamPlugin{name: "test-attachments", provide: func(ctx cordis.Context) error {
			_, err := ctx.Provide(attachment.Key, attachment.AttachmentStore(attachments))
			return err
		}}, Config: nil},
		gatewaytest.Step{Plugin: seamPlugin{name: "test-session-query", provide: func(ctx cordis.Context) error {
			engine, err := sessionquery.NewSessionQueryEngine(ctx, sessionquery.Config{}, stubSearchBackend{})
			if err != nil {
				return err
			}
			return engine.Provide()
		}}, Config: nil},
		gatewaytest.Step{Plugin: fileupload.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: workspacetest.Plugin{}, Config: nil},
		gatewaytest.Step{Plugin: &Plugin{}, Config: nil},
	)
	runtime, ok := cordis.Get(h.Root, llm.Key)
	if !ok || runtime == nil {
		t.Fatal("the llm service is not available")
	}
	if _, err := runtime.RegisterAdapter(h.Root, []string{"mock"}, adapter); err != nil {
		t.Fatal(err)
	}
	return h
}

// TestJourneyCreatePromptFollow asserts the whole first conversation journey:
// a created Session accepts a prompt, the follow stream delivers the opening
// snapshot, assistant-stream frames and the durable `turn/end`, and the log is
// stored on disk.
func TestJourneyCreatePromptFollow(t *testing.T) {
	home := t.TempDir()
	adapter := &fakeStreamAdapter{}
	h := composeConversationHost(t, home, adapter)
	workspace := t.TempDir()

	status, body := h.Call(t, "session/create", `{"request":{"cwd":"`+workspace+`"}}`)
	if status != 200 {
		t.Fatalf("session/create status = %d body = %s", status, body)
	}
	var created struct {
		Result struct {
			Ok    bool `json:"ok"`
			Value struct {
				SessionID string `json:"sessionId"`
			} `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &created); err != nil {
		t.Fatalf("session/create body = %s: %v", body, err)
	}
	sessionID := created.Result.Value.SessionID
	if !strings.HasPrefix(sessionID, "session-") {
		t.Fatalf("sessionId = %q, want a minted identity", sessionID)
	}

	mux := h.Dial(t)
	mux.Open("follow", "session/follow",
		`{"request":{"address":{"kind":"session","sessionId":"`+sessionID+`"},"assistantStream":true}}`)
	opening := mux.Read()
	if !strings.Contains(opening, `"type":"snapshot"`) || !strings.Contains(opening, `"revision":0`) {
		t.Fatalf("follow opening = %s", opening)
	}

	status, body = h.Call(t, "session/prompt",
		`{"request":{"requestId":"r1","sessionId":"`+sessionID+`","mode":"queue","content":[{"type":"text","text":"hi"}]}}`)
	if status != 200 || !strings.Contains(body, `"accepted":true`) {
		t.Fatalf("session/prompt status = %d body = %s", status, body)
	}

	var sawAssistantStream, sawAssistantMessage, sawTurnEnd bool
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) && !sawTurnEnd {
		frame := mux.Read()
		switch {
		case strings.Contains(frame, `"type":"assistant-stream"`):
			sawAssistantStream = true
		case strings.Contains(frame, `"type":"event"`):
			if strings.Contains(frame, `"type":"assistant/message"`) {
				sawAssistantMessage = true
			}
			if strings.Contains(frame, `"type":"turn/end"`) {
				sawTurnEnd = true
			}
		}
	}
	if !sawAssistantStream {
		t.Fatal("follow delivered no assistant-stream frame")
	}
	if !sawAssistantMessage {
		t.Fatal("follow delivered no assistant/message event")
	}
	if !sawTurnEnd {
		t.Fatal("follow delivered no turn/end event")
	}
	if adapter.requests == 0 {
		t.Fatal("the scripted model was never called")
	}

	// The Session is durably stored under the composed root.
	// Live writes are batched (DSH `LiveWriteBatchMaxDelay`), so wait for the
	// durability window before looking at the root.
	root := filepath.Join(home, "sessions")
	deadline = time.Now().Add(5 * time.Second)
	for {
		if artifactExists(t, root, sessionID) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("persistence root %q holds no artifact for %q", root, sessionID)
		}
		time.Sleep(50 * time.Millisecond)
	}

	// The persisted log is readable by the same Session-query path the browser
	// uses: `session/events` returns the durable prompt and answer.
	status, body = h.Call(t, "session/events",
		`{"request":{"address":{"kind":"session","sessionId":"`+sessionID+`"}}}`)
	if status != 200 {
		t.Fatalf("session/events status = %d body = %s", status, body)
	}
	if !strings.Contains(body, `"user/message"`) || !strings.Contains(body, `"assistant/message"`) ||
		!strings.Contains(body, `"turn/end"`) {
		t.Fatalf("session/events body = %s", body)
	}

	// `session/state` reports the live Agent as idle after the turn.
	status, body = h.Call(t, "session/state", `{"request":{"sessionId":"`+sessionID+`"}}`)
	if status != 200 || !strings.Contains(body, `"active":true`) || !strings.Contains(body, `"running":false`) {
		t.Fatalf("session/state status = %d body = %s", status, body)
	}
}

// artifactExists reports whether the persistence root holds an artifact naming
// the Session.
func artifactExists(t *testing.T, root string, sessionID string) bool {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), sessionID) {
			return true
		}
		if entry.IsDir() {
			nested, err := os.ReadDir(filepath.Join(root, entry.Name()))
			if err != nil {
				continue
			}
			for _, inner := range nested {
				if strings.Contains(inner.Name(), sessionID) {
					return true
				}
			}
		}
	}
	return false
}
