// Port of DSH packages/llm/llm-retry/tests/transport-recovery.spec.ts: bounded
// retry through the real DeepSeek HTTP/SSE adapter (`llm-deepseek-api-key`
// row), the real loop and the real session log, with
// `packages/test-support/llm-mock-server` as the provider.

package llmretry

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	deepseekauth "github.com/zeokeel/zeokeel/packages/account/deepseek-auth"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	ext "github.com/zeokeel/zeokeel/packages/llm/deepseek-llm-api-extensions"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	llmdeepseek "github.com/zeokeel/zeokeel/packages/llm/llm-deepseek"
	llmdeepseekapikey "github.com/zeokeel/zeokeel/packages/llm/llm-deepseek-api-key"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	llmmockserver "github.com/zeokeel/zeokeel/packages/test-support/llm-mock-server"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
	launchenvironment "github.com/zeokeel/zeokeel/packages/util/launch-environment"
)

// wireHost is the spec's `harness()`: the loop's dependencies, the DeepSeek
// provider row configured for one mock endpoint, and this plugin.
type wireHost struct {
	t       *testing.T
	root    cordis.Context
	harness *agentlooptestkit.Harness
}

// wireOptions are the spec's per-case provider settings.
type wireOptions struct {
	streamIdleTimeoutMs float64
	initialDelayMs      float64
}

// mustMount mounts one plugin and fails unless it activates.
func mustMount(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	if fiber.State() != cordis.Active {
		t.Fatalf("%s: %v", plugin.Name(), fiber.Error())
	}
}

func newWireHost(t *testing.T, baseURL string, options wireOptions) *wireHost {
	t.Helper()
	if options.streamIdleTimeoutMs == 0 {
		options.streamIdleTimeoutMs = 1_000
	}
	if options.initialDelayMs == 0 {
		options.initialDelayMs = 10
	}
	t.Setenv(homepaths.DshHomeEnv, t.TempDir())
	// The credentials fallback reads the process environment (DSH vi.stubEnv);
	// the snapshot keeps the same value visible to a launch-environment reader.
	t.Setenv("DEEPSEEK_API_KEY", "mock-key")
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, nil); err != nil {
		t.Fatal(err)
	}
	snapshot := launchenvironment.CreateLaunchEnvironmentSnapshot([]launchenvironment.LaunchEnvironmentLayerInput{
		{Source: launchenvironment.SourceProcess, Values: map[string]string{"DEEPSEEK_API_KEY": "mock-key"}},
	})
	if _, err := root.Provide(launchenvironment.LaunchEnvironmentKey, snapshot); err != nil {
		t.Fatal(err)
	}
	mustMount(t, root, deepseekauth.Plugin{}, nil)
	mustMount(t, root, llmdeepseekapikey.Plugin{}, map[string]any{
		"baseURL":             baseURL,
		"streamIdleTimeoutMs": options.streamIdleTimeoutMs,
		"retryPolicy": map[string]any{
			"mode": "normal", "maxRetries": 2.0,
			"backoff": map[string]any{"initialDelayMs": options.initialDelayMs,
				"maxDelayMs": options.initialDelayMs, "jitterRatio": 0.0},
		},
	})
	mustMount(t, root, &Plugin{}, map[string]any{})
	harness, err := agentlooptestkit.MountHarness(root)
	if err != nil {
		t.Fatal(err)
	}
	return &wireHost{t: t, root: root, harness: harness}
}

// startMock starts one scripted provider endpoint and closes it with the test.
func startMock(t *testing.T, sequence []string, options llmmockserver.Options) *llmmockserver.Server {
	t.Helper()
	options.Sequence = sequence
	server, err := llmmockserver.Start(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	return server
}

// run creates one agent, sends the spec's prompt and waits for idle.
func (h *wireHost) run(id string) coreagent.Agent {
	h.t.Helper()
	agent, err := h.harness.Create(session.SessionID(id), &coreagent.AgentOptions{
		Provider: "deepseek-official", Model: "mock-model"}, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	if err := agent.Followup(llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock("recover through the provider boundary")},
		llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		h.t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := agent.WhenIdle(ctx); err != nil {
		h.t.Fatalf("agent did not become idle: %v", err)
	}
	return agent
}

// finalAssistantText is the last derived assistant text, or "".
func finalAssistantText(t *testing.T, agent coreagent.Agent) string {
	t.Helper()
	messages, err := agent.Session().DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) == 0 {
		return ""
	}
	last := messages[len(messages)-1]
	if last.Role != llm.RoleAssistant {
		return ""
	}
	parts := []string{}
	for _, block := range last.Content {
		if block.Type == llm.BlockText {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "")
}

// retryCodes keeps the recorded retry failure codes.
func retryCodes(t *testing.T, agent coreagent.Agent) []string {
	t.Helper()
	out := []string{}
	for _, event := range events(agent.Session(), EventRetry) {
		data, err := session.DecodeData[LlmRetryEventData](event)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, data.Failure.Code)
	}
	return out
}

// turnEnd decodes the final turn/end reason.
func turnEnd(t *testing.T, agent coreagent.Agent) session.TurnEndData {
	t.Helper()
	ends := events(agent.Session(), session.EventTurnEnd)
	if len(ends) != 1 {
		t.Fatalf("turn/end events = %d", len(ends))
	}
	data, err := session.DecodeData[session.TurnEndData](ends[0])
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestRecoversFromATrueRefusedConnectionAfterTheEndpointStartsDuringBackoff is
// the spec's first case: the endpoint does not exist yet, the request fails on
// a refused connection, and the server appears during the retry backoff.
func TestRecoversFromATrueRefusedConnectionAfterTheEndpointStartsDuringBackoff(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	h := newWireHost(t, "http://127.0.0.1:"+strconv.Itoa(port), wireOptions{initialDelayMs: 100})
	agent, err := h.harness.Create("wire-refused", &coreagent.AgentOptions{
		Provider: "deepseek-official", Model: "mock-model"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	go func() {
		defer close(started)
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if len(events(agent.Session(), EventRetry)) > 0 {
				break
			}
			time.Sleep(time.Millisecond)
		}
		startMock(t, []string{"success"}, llmmockserver.Options{Port: port, APIKey: "mock-key", SuccessText: "connected after retry"})
	}()
	if err := agent.Followup(llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock("recover through the provider boundary")},
		llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := agent.WhenIdle(ctx); err != nil {
		t.Fatalf("agent did not become idle: %v", err)
	}
	<-started
	stepStarts := events(agent.Session(), session.EventStepStart)
	if len(stepStarts) != 1 {
		t.Fatalf("step/start events = %d", len(stepStarts))
	}
	if codes := retryCodes(t, agent); len(codes) != 1 || codes[0] != "TRANSPORT" {
		t.Fatalf("retry codes = %v", codes)
	}
	if text := finalAssistantText(t, agent); text != "connected after retry" {
		t.Fatalf("final text = %q", text)
	}
}

// TestRetriesTransportFailuresWithoutCommittingFailedChunks is the spec's
// `stream_disconnect` / `partial_disconnect` table.
func TestRetriesTransportFailuresWithoutCommittingFailedChunks(t *testing.T) {
	for _, c := range []struct {
		behavior         string
		failedChunkCount int
	}{
		{"stream_disconnect", 1},
		{"partial_disconnect", 3},
	} {
		t.Run(c.behavior, func(t *testing.T) {
			server := startMock(t, []string{c.behavior, "success"}, llmmockserver.Options{
				APIKey: "mock-key", PartialText: "discard me", ChunkSize: 100,
				DisconnectDelayMs: 20, DisconnectDelaySet: true, SuccessText: "recovered response",
			})
			h := newWireHost(t, server.BaseURL, wireOptions{})
			agent := h.run("wire-" + c.behavior)

			requests := server.Requests()
			if len(requests) != 2 {
				t.Fatalf("requests = %d", len(requests))
			}
			first, _ := json.Marshal(requests[0].Body)
			second, _ := json.Marshal(requests[1].Body)
			if string(first) != string(second) {
				t.Fatalf("retried body changed:\n%s\n%s", first, second)
			}
			retries := events(agent.Session(), EventRetry)
			if len(retries) != 1 {
				t.Fatalf("llm/retry events = %d", len(retries))
			}
			failed := []session.AssistantAttemptData{}
			for _, event := range events(agent.Session(), session.EventAssistantAttempt) {
				if event.Seq < retries[0].Seq {
					data, err := session.DecodeData[session.AssistantAttemptData](event)
					if err != nil {
						t.Fatal(err)
					}
					failed = append(failed, data)
				}
			}
			if len(failed) != 1 {
				t.Fatalf("failed attempts = %d", len(failed))
			}
			expanded, err := llm.ExpandAssistantStream(failed[0].Stream)
			if err != nil {
				t.Fatal(err)
			}
			if len(expanded) != c.failedChunkCount {
				t.Fatalf("failed chunks = %d want %d", len(expanded), c.failedChunkCount)
			}
			assistants := events(agent.Session(), session.EventAssistantMessage)
			if len(assistants) != 1 {
				t.Fatalf("assistant messages = %d", len(assistants))
			}
			if data, err := session.DecodeData[session.AssistantMessageData](assistants[0]); err != nil ||
				data.Turn != 1 || data.Step != 1 {
				t.Fatalf("assistant message = %+v %v", data, err)
			}
			if codes := retryCodes(t, agent); len(codes) != 1 || codes[0] != "TRANSPORT" {
				t.Fatalf("retry codes = %v", codes)
			}
			if text := finalAssistantText(t, agent); text != "recovered response" {
				t.Fatalf("final text = %q", text)
			}
		})
	}
}

// TestRetriesAWireValidContentLessCompletion is the spec's `empty` case.
func TestRetriesAWireValidContentLessCompletion(t *testing.T) {
	server := startMock(t, []string{"empty", "success"}, llmmockserver.Options{
		APIKey: "mock-key", SuccessText: "recovered from empty"})
	h := newWireHost(t, server.BaseURL, wireOptions{})
	agent := h.run("wire-empty")

	if len(server.Requests()) != 2 {
		t.Fatalf("requests = %d", len(server.Requests()))
	}
	if codes := retryCodes(t, agent); len(codes) != 1 || codes[0] != "EMPTY_RESPONSE" {
		t.Fatalf("retry codes = %v", codes)
	}
	if got := len(events(agent.Session(), session.EventAssistantMessage)); got != 1 {
		t.Fatalf("assistant messages = %d", got)
	}
	if end := turnEnd(t, agent); end.Reason.Kind != "completed" {
		t.Fatalf("turn end = %+v", end.Reason)
	}
	if text := finalAssistantText(t, agent); text != "recovered from empty" {
		t.Fatalf("final text = %q", text)
	}
}

// TestExposesACleanPartialEOFAsNonRetryableStreamClosed is the spec's
// `partial_eof` case: STREAM_CLOSED is not in the default retryable codes.
func TestExposesACleanPartialEOFAsNonRetryableStreamClosed(t *testing.T) {
	server := startMock(t, []string{"partial_eof", "success"}, llmmockserver.Options{
		APIKey: "mock-key", PartialText: "discarded clean eof", ChunkSize: 100})
	h := newWireHost(t, server.BaseURL, wireOptions{})
	agent := h.run("wire-partial-eof")

	if len(server.Requests()) != 1 {
		t.Fatalf("requests = %d", len(server.Requests()))
	}
	attempts := events(agent.Session(), session.EventAssistantAttempt)
	if len(attempts) != 1 {
		t.Fatalf("assistant attempts = %d", len(attempts))
	}
	data, err := session.DecodeData[session.AssistantAttemptData](attempts[0])
	if err != nil {
		t.Fatal(err)
	}
	expanded, err := llm.ExpandAssistantStream(data.Stream)
	if err != nil {
		t.Fatal(err)
	}
	if len(expanded) != 3 {
		t.Fatalf("attempt chunks = %d", len(expanded))
	}
	if got := len(events(agent.Session(), session.EventAssistantMessage)); got != 0 {
		t.Fatalf("assistant messages = %d", got)
	}
	if got := len(events(agent.Session(), EventRetry)); got != 0 {
		t.Fatalf("llm/retry events = %d", got)
	}
	end := turnEnd(t, agent)
	if end.Reason.Kind != "error" || end.Reason.Error == nil ||
		end.Reason.Error.Code != "STREAM_CLOSED" ||
		end.Reason.Error.Message != "DeepSeek Messages stream ended before message_stop" {
		t.Fatalf("turn end = %+v", end.Reason)
	}
}

// TestTurnsAStalledBodyIntoTimeoutAndSucceeds is the spec's `stall` case, which
// crosses the adapter's real idle timer.
func TestTurnsAStalledBodyIntoTimeoutAndSucceeds(t *testing.T) {
	server := startMock(t, []string{"stall", "success"}, llmmockserver.Options{
		APIKey: "mock-key", SuccessText: "recovered after timeout"})
	h := newWireHost(t, server.BaseURL, wireOptions{streamIdleTimeoutMs: 1_000})
	agent := h.run("wire-stall")

	behaviors := []string{}
	for _, record := range server.Requests() {
		behaviors = append(behaviors, record.Behavior)
	}
	if strings.Join(behaviors, ",") != "stall,success" {
		t.Fatalf("behaviors = %v", behaviors)
	}
	if codes := retryCodes(t, agent); len(codes) != 1 || codes[0] != "TIMEOUT" {
		t.Fatalf("retry codes = %v", codes)
	}
	if text := finalAssistantText(t, agent); text != "recovered after timeout" {
		t.Fatalf("final text = %q", text)
	}
}

// TestStopsAfterTheConfiguredTransportRetryBudgetIsExhausted is the spec's
// last case.
func TestStopsAfterTheConfiguredTransportRetryBudgetIsExhausted(t *testing.T) {
	server := startMock(t, []string{"connection_reset", "connection_reset", "connection_reset"},
		llmmockserver.Options{APIKey: "mock-key"})
	h := newWireHost(t, server.BaseURL, wireOptions{})
	agent := h.run("wire-exhausted")

	if got := len(server.Requests()); got != 3 {
		t.Fatalf("requests = %d", got)
	}
	if got := len(events(agent.Session(), session.EventStepStart)); got != 1 {
		t.Fatalf("step/start events = %d", got)
	}
	if got := len(events(agent.Session(), EventRetry)); got != 2 {
		t.Fatalf("llm/retry events = %d", got)
	}
	end := turnEnd(t, agent)
	if end.Reason.Kind != "error" || end.Reason.Error == nil ||
		end.Reason.Error.Code != "TRANSPORT" ||
		end.Reason.Error.Message != "DeepSeek Messages transport failed" {
		t.Fatalf("turn end = %+v", end.Reason)
	}
}

// successSSE is one complete Messages text stream.
const successSSE = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"model\":\"mock-model\",\"usage\":{\"input_tokens\":12,\"output_tokens\":1}}}\n\n" +
	"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
	"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Hello 世界\"}}\n\n" +
	"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
	"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":5}}\n\n" +
	"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"

// ignoringTransport issues the first request with a body that never settles and
// never observes the abort, and answers every later request with the mock
// server's text stream.
type ignoringTransport struct {
	mu       sync.Mutex
	attempts int
	writer   *io.PipeWriter
}

func (t *ignoringTransport) Do(request *http.Request) (*http.Response, error) {
	t.mu.Lock()
	t.attempts++
	attempt := t.attempts
	t.mu.Unlock()
	header := http.Header{"Content-Type": {"text/event-stream"}}
	if attempt == 1 {
		reader, writer := io.Pipe()
		t.mu.Lock()
		t.writer = writer
		t.mu.Unlock()
		return &http.Response{StatusCode: 200, Status: "200 OK", Header: header, Body: reader, Request: request}, nil
	}
	return &http.Response{StatusCode: 200, Status: "200 OK", Header: header,
		Body: io.NopCloser(strings.NewReader(successSSE)), Request: request}, nil
}

func (t *ignoringTransport) count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.attempts
}

// TestTurnsABodyThatNeverObservesTheAbortIntoTimeout is the spec's last
// transport-substitution case: the adapter seam that replaces `fetch` with a
// transport whose in-flight read never settles. It is reachable here through
// the adapter's HTTPClient seam rather than the Loader row (which exposes no
// transport). The only idle deadline can end that attempt, and the retry
// recovers.
func TestTurnsABodyThatNeverObservesTheAbortIntoTimeout(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, nil); err != nil {
		t.Fatal(err)
	}
	transport := &ignoringTransport{}
	t.Cleanup(func() {
		transport.mu.Lock()
		writer := transport.writer
		transport.mu.Unlock()
		if writer != nil {
			_ = writer.Close()
		}
	})
	connection, err := llmdeepseek.ResolveAdapterOptions(llmdeepseek.Options{
		"baseURL": "http://127.0.0.1:1", "streamIdleTimeoutMs": 200.0,
		"retryPolicy": map[string]any{"mode": "normal", "maxRetries": 2.0,
			"backoff": map[string]any{"initialDelayMs": 10.0, "maxDelayMs": 10.0, "jitterRatio": 0.0}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	adapter := llmdeepseek.NewDeepSeekAdapter(llmdeepseek.DeepSeekAdapterOptions[*llmdeepseek.DeepSeekConnectionOptions]{
		Options: func() (*llmdeepseek.DeepSeekConnectionOptions, error) { return connection, nil },
		ResolveAuth: func(context.Context, *llmdeepseek.DeepSeekConnectionOptions, string) (*llmdeepseek.DeepSeekRequestAuth, error) {
			return &llmdeepseek.DeepSeekRequestAuth{Headers: map[string]string{"x-api-key": "mock-key"}}, nil
		},
		ResolveUserID: func() string { return "wire-user" },
		PrepareExtensions: func(ext.DeepSeekLlmApiExtensionRequest) (*ext.PreparedDeepSeekLlmApiExtensions, error) {
			return &ext.PreparedDeepSeekLlmApiExtensions{Fields: map[string]any{}}, nil
		},
		HTTPClient: transport,
	})
	mustMount(t, root, &Plugin{}, map[string]any{})
	runtime, ok := cordis.Get(root, llm.Key)
	if !ok || runtime == nil {
		t.Fatal("llm not live")
	}
	if _, err := runtime.RegisterAdapter(root, []string{"deepseek-official"}, adapter); err != nil {
		t.Fatal(err)
	}
	harness, err := agentlooptestkit.MountHarness(root)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := harness.Create("wire-ignored-abort", &coreagent.AgentOptions{
		Provider: "deepseek-official", Model: "mock-model"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.Followup(llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock("recover through the provider boundary")},
		llm.MessageSource{Kind: llm.SourceUser})); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := agent.WhenIdle(ctx); err != nil {
		t.Fatalf("agent did not become idle: %v", err)
	}
	if got := transport.count(); got != 2 {
		t.Fatalf("attempts = %d", got)
	}
	if codes := retryCodes(t, agent); len(codes) != 1 || codes[0] != "TIMEOUT" {
		t.Fatalf("retry codes = %v", codes)
	}
	if text := finalAssistantText(t, agent); text != "Hello 世界" {
		t.Fatalf("final text = %q", text)
	}
}
