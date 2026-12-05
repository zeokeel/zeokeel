// Port of the `--json` usage accounting from DSH
// packages/bundle/headless/src/json-stream.ts (and the retried-attempt case in
// tests/headless.spec.ts): one step's usage is the sum of every attempt's own
// sample, and a step whose attempt reported none omits the total.

package headless

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// bufferSink records one projection's JSON lines.
type bufferSink struct {
	mu    sync.Mutex
	lines []string
}

// Write implements JsonSink.
func (s *bufferSink) Write(chunk string) (int, error) {
	s.mu.Lock()
	s.lines = append(s.lines, chunk)
	s.mu.Unlock()
	return len(chunk), nil
}

// all joins the recorded lines.
func (s *bufferSink) all() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.lines, "")
}

// stepEndUsage returns the `usage` object of the last step_end line.
func stepEndUsage(t *testing.T, output string) (map[string]any, bool) {
	t.Helper()
	var found map[string]any
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		if line == "" {
			continue
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("decode %q: %v", line, err)
		}
		if event["type"] != "status" || event["phase"] != "step_end" {
			continue
		}
		found, _ = event["usage"].(map[string]any)
	}
	return found, found != nil
}

// projectionBench builds a live Agent and its JSON projection.
func projectionBench(t *testing.T) (cordis.Context, coreagent.Agent, *bufferSink) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		t.Fatal(err)
	}
	harness, err := agentlooptestkit.MountHarness(root)
	if err != nil {
		t.Fatal(err)
	}
	runtime, _ := cordis.Get(root, llm.Key)
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, agentlooptestkit.NewMockAdapter()); err != nil {
		t.Fatal(err)
	}
	agent, err := harness.Create("usage-projection", &coreagent.AgentOptions{Provider: "mock", Model: "mock"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	sink := &bufferSink{}
	projection, err := ProjectJSONRun(root, agent, sink, JSONProjectionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(projection.Dispose)
	return root, agent, sink
}

// usageRecord builds one raw `usage` stream record.
func usageRecord(input, output int) llm.AssistantStreamRecord {
	chunk := llm.UsageChunk(llm.TokenUsage{InputTokens: input, OutputTokens: output})
	return llm.AssistantStreamRecord{Type: llm.RecordChunk, Chunk: &chunk}
}

// TestJSONStepUsageSumsEveryAttemptSample is DSH's retried-attempt accounting: a
// discarded attempt contributes its own stream sample, so the step total covers
// billed tokens the committed message never reports.
func TestJSONStepUsageSumsEveryAttemptSample(t *testing.T) {
	_, agent, sink := projectionBench(t)
	sess := agent.Session()
	append := func(kind string, data any, surface *session.SurfaceIntent) {
		t.Helper()
		if _, err := sess.Append(kind, data, surface); err != nil {
			t.Fatalf("append %s: %v", kind, err)
		}
	}
	append(session.EventStepStart, session.StepData{Turn: 1, Step: 1}, nil)
	// The discarded attempt billed 5+1 through its stream only.
	append(session.EventAssistantAttempt, session.AssistantAttemptData{
		Turn: 1, Step: 1,
		Stream: []llm.AssistantStreamRecord{
			{Type: llm.RecordChunk, Chunk: chunkOf(llm.BlockStartChunk(0, llm.BlockText))},
			usageRecord(5, 1),
		},
	}, nil)
	// The committed message reports the retry's own usage.
	committed := llm.TokenUsage{InputTokens: 7, OutputTokens: 2}
	append(session.EventAssistantMessage, session.AssistantMessageData{
		Turn: 1, Step: 1,
		Message: llm.CreateAssistantMessage([]llm.ContentBlock{llm.TextBlock("recovered")}, llm.AssistantProviderMetadata{}),
		Usage:   &committed,
	}, &session.SurfaceIntent{})
	append(session.EventStepEnd, session.StepData{Turn: 1, Step: 1}, nil)

	usage, ok := stepEndUsage(t, sink.all())
	if !ok {
		t.Fatalf("step_end carried no usage: %s", sink.all())
	}
	if usage["inputTokens"] != float64(12) || usage["outputTokens"] != float64(3) {
		t.Fatalf("usage = %v", usage)
	}
}

// TestJSONStepUsageOmitsAnUnknowableTotal is DSH's `omits usage entirely when
// any attempt failed to report it`.
func TestJSONStepUsageOmitsAnUnknowableTotal(t *testing.T) {
	_, agent, sink := projectionBench(t)
	sess := agent.Session()
	append := func(kind string, data any, surface *session.SurfaceIntent) {
		t.Helper()
		if _, err := sess.Append(kind, data, surface); err != nil {
			t.Fatalf("append %s: %v", kind, err)
		}
	}
	append(session.EventStepStart, session.StepData{Turn: 1, Step: 1}, nil)
	// The discarded attempt reported no usage sample at all.
	append(session.EventAssistantAttempt, session.AssistantAttemptData{
		Turn: 1, Step: 1,
		Stream: []llm.AssistantStreamRecord{
			{Type: llm.RecordChunk, Chunk: chunkOf(llm.BlockStartChunk(0, llm.BlockText))},
		},
	}, nil)
	committed := llm.TokenUsage{InputTokens: 7, OutputTokens: 2}
	append(session.EventAssistantMessage, session.AssistantMessageData{
		Turn: 1, Step: 1,
		Message: llm.CreateAssistantMessage([]llm.ContentBlock{llm.TextBlock("answer")}, llm.AssistantProviderMetadata{}),
		Usage:   &committed,
	}, &session.SurfaceIntent{})
	append(session.EventStepEnd, session.StepData{Turn: 1, Step: 1}, nil)

	if usage, ok := stepEndUsage(t, sink.all()); ok {
		t.Fatalf("a partial total was published: %v", usage)
	}
}

// chunkOf copies one chunk into a record-safe pointer.
func chunkOf(chunk llm.StreamChunk) *llm.StreamChunk {
	copied := chunk
	return &copied
}
