// DSH has no equivalent test: its mock-server spec stops at the raw wire
// bytes. This case is the Go-specific proof that the mock actually feeds a
// real provider transport — the reason the package exists (llm-deepseek's SSE
// streaming) — so the acceptance "覆盖 SSE 流式帧" is checked end to end.

package llmmockserver_test

import (
	"context"
	"strings"
	"testing"
	"time"

	ext "github.com/zeokeel/zeokeel/packages/llm/deepseek-llm-api-extensions"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	llmdeepseek "github.com/zeokeel/zeokeel/packages/llm/llm-deepseek"
	llmmockserver "github.com/zeokeel/zeokeel/packages/test-support/llm-mock-server"
)

// deepSeekAdapterOver points DSH's real Messages adapter at the mock.
func deepSeekAdapterOver(t *testing.T, server *llmmockserver.Server) *llmdeepseek.DeepSeekAdapter[*llmdeepseek.DeepSeekConnectionOptions] {
	t.Helper()
	files := llmdeepseek.NewDeepSeekFileStore(llmdeepseek.FileStoreOptions{Index: llmdeepseek.NewDeepSeekUploadIndex(t.TempDir() + "/files.json")})
	return llmdeepseek.NewDeepSeekAdapter(llmdeepseek.DeepSeekAdapterOptions[*llmdeepseek.DeepSeekConnectionOptions]{
		Options: func() (*llmdeepseek.DeepSeekConnectionOptions, error) {
			return llmdeepseek.ResolveAdapterOptions(llmdeepseek.Options{"baseURL": server.BaseURL}, nil)
		},
		ResolveAuth: func(context.Context, *llmdeepseek.DeepSeekConnectionOptions, string) (*llmdeepseek.DeepSeekRequestAuth, error) {
			return &llmdeepseek.DeepSeekRequestAuth{Headers: map[string]string{"x-api-key": "mock-key"}}, nil
		},
		ResolveUserID: func() string { return "test-user" },
		ResolveFiles:  func() *llmdeepseek.DeepSeekFileStore { return files },
		PrepareExtensions: func(ext.DeepSeekLlmApiExtensionRequest) (*ext.PreparedDeepSeekLlmApiExtensions, error) {
			return &ext.PreparedDeepSeekLlmApiExtensions{Fields: map[string]any{}}, nil
		},
	})
}

// generateOptions is the adapter's request shape for one user turn.
func generateOptions() *llm.GenerateOptions {
	return &llm.GenerateOptions{
		Provider: "deepseek-official",
		Model:    "deepseek-v4-flash",
		Messages: []llm.Message{llm.CreateUserMessage(
			[]llm.ContentBlock{llm.TextBlock("hello")}, llm.MessageSource{Kind: llm.SourceUser})},
	}
}

func TestFeedsTheRealDeepSeekAdapterASuccessfulStream(t *testing.T) {
	server := start(t, []string{"success"}, llmmockserver.Options{APIKey: "mock-key", SuccessText: "recovered"})
	adapter := deepSeekAdapterOver(t, server)
	var text strings.Builder
	var sawFinish bool
	for chunk, err := range adapter.Stream(generateOptions()) {
		if err != nil {
			t.Fatalf("stream error: %v", err)
		}
		switch chunk.Type {
		case llm.ChunkTextDelta:
			text.WriteString(chunk.Text)
		case llm.ChunkFinish:
			sawFinish = true
		}
	}
	if text.String() != "recovered" {
		t.Fatalf("text = %q", text.String())
	}
	if !sawFinish {
		t.Fatal("no finish chunk")
	}
	// The server records the outcome once it finishes writing the body, which
	// can land just after the client saw the last chunk: wait for it instead of
	// racing the recorder.
	records := waitForCompletedRequests(t, server, 1)
	if len(records) != 1 {
		t.Fatalf("records = %+v", records)
	}
	if got := records[0].Headers.Get("x-api-key"); got != "mock-key" {
		t.Fatalf("x-api-key = %q", got)
	}
}

func TestFeedsTheRealDeepSeekAdapterAToolCallAndATransportFailure(t *testing.T) {
	server := start(t, []string{"tool_call_success", "partial_disconnect"}, llmmockserver.Options{
		APIKey: "mock-key", ToolName: "lookup", ToolArguments: `{"id":7}`,
		PartialText: "half", ChunkDelayMs: 1, ChunkDelaySet: true,
	})
	adapter := deepSeekAdapterOver(t, server)
	var toolName string
	for chunk, err := range adapter.Stream(generateOptions()) {
		if err != nil {
			t.Fatalf("stream error: %v", err)
		}
		if chunk.Block != nil && chunk.Block.Type == llm.BlockToolCall {
			toolName = chunk.Block.Name
		}
		if chunk.Name != nil && *chunk.Name != "" {
			toolName = *chunk.Name
		}
	}
	if toolName != "lookup" {
		t.Fatalf("toolName = %q", toolName)
	}
	var streamErr error
	for _, err := range adapter.Stream(generateOptions()) {
		if err != nil {
			streamErr = err
			break
		}
	}
	if streamErr == nil {
		t.Fatal("the disconnected stream reported success")
	}
	records := server.Requests()
	if len(records) != 2 || records[0].Behavior != "tool_call_success" || records[1].Behavior != "partial_disconnect" {
		t.Fatalf("records = %+v", records)
	}
}

// waitForCompletedRequests waits until the server has recorded want requests and
// every one of them reports a terminal outcome: the recorder settles just after
// the client sees the last chunk, so asserting straight away races it.
func waitForCompletedRequests(t *testing.T, server *llmmockserver.Server, want int) []llmmockserver.RequestRecord {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		records := server.Requests()
		settled := len(records) == want
		for _, record := range records {
			if record.Outcome == "" {
				settled = false
			}
		}
		if settled {
			return records
		}
		if time.Now().After(deadline) {
			t.Fatalf("records = %+v (want %d settled)", records, want)
		}
		time.Sleep(time.Millisecond)
	}
}
