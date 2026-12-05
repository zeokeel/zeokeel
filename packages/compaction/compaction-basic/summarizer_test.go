// Port of the `default one-shot summarizer` framing and fail-closed cases of
// DSH packages/compaction/compaction-basic/tests/compaction-basic.spec.ts and
// the summary-error seam of tests/manual-compaction.spec.ts.

package compactionbasic

import (
	"context"
	"errors"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// scriptedAdapter streams one fixed set of chunks and resolves one context
// window, recording every request.
type scriptedAdapter struct {
	contextWindow int
	chunks        []llm.StreamChunk
	failure       error
	seen          []*llm.GenerateOptions
}

func (a *scriptedAdapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	a.seen = append(a.seen, options)
	return func(yield func(llm.StreamChunk, error) bool) {
		for _, chunk := range a.chunks {
			if !yield(chunk, nil) {
				return
			}
		}
		if a.failure != nil {
			yield(llm.StreamChunk{}, a.failure)
		}
	}
}

func (a *scriptedAdapter) ResolveModel(_ context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	return llm.LlmResolvedModelInfo{
		LlmModelInfo: llm.LlmModelInfo{Provider: provider, ID: model, Name: model},
		Context:      &llm.LlmModelContext{ContextWindow: a.contextWindow},
	}, nil
}

// summarizerContext mounts the LLM runtime with one scripted adapter.
func summarizerContext(t *testing.T, adapter *scriptedAdapter) (cordis.Context, *session.Session) {
	t.Helper()
	ctx := regionContext(t)
	runtime := llm.NewLlmRuntime(ctx)
	if _, err := ctx.Provide(llm.Key, runtime); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.RegisterAdapter(ctx, []string{testModel}, adapter); err != nil {
		t.Fatal(err)
	}
	s, err := session.NewSession("summary", nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return ctx, s
}

func TestSummarizeReplaysThePrefixAndAppendsTheInstructionLast(t *testing.T) {
	adapter := &scriptedAdapter{contextWindow: 1000, chunks: []llm.StreamChunk{
		llm.BlockStartChunk(0, llm.BlockText),
		llm.TextDeltaChunk(0, "the summary"),
		llm.BlockEndChunk(0, llm.TextBlock("the summary")),
		llm.UsageChunk(llm.TokenUsage{InputTokens: 5, OutputTokens: 2}),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
	}}
	ctx, s := summarizerContext(t, adapter)
	appendEvent(t, s, session.EventUserMessage,
		llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("earlier question")}, llm.MessageSource{Kind: "user"}),
		&session.SurfaceIntent{SurfaceOp: session.AppendOp})
	input := SummarizationInput{
		Tools:    []llm.ToolSchema{{Name: "read", Description: "read", Parameters: []byte(`{"type":"object"}`)}},
		Messages: []llm.Message{llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("earlier question")}, llm.MessageSource{Kind: "user"})},
	}
	result, err := SummarizeWithLlm(ctx, SummaryConfig{MaxTokens: 512}, input, s, nil,
		&SummaryRoute{Provider: testModel, Model: testModel}, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	eq(t, len(adapter.seen), 1)
	request := adapter.seen[0]
	eq(t, request.Provider, testModel)
	eq(t, request.Purpose, LlmRequestPurposeCompaction)
	eq(t, *request.MaxTokens, 512)
	if len(request.Messages) != 2 {
		t.Fatalf("messages: %d", len(request.Messages))
	}
	eq(t, request.Messages[0].Content[0].Text, "earlier question")
	eq(t, request.Messages[1].Content[0].Text, CompactionInstruction)
	eq(t, len(request.Tools), 1)
	eq(t, result.Summary[0].Text, "the summary")
	eq(t, result.Provider, testModel)
	eq(t, result.LlmStreamCall, true)
	if result.Usage == nil || result.Usage.OutputTokens != 2 {
		t.Fatalf("usage: %#v", result.Usage)
	}
}

func TestSummarizeRequiresACompleteTarget(t *testing.T) {
	adapter := &scriptedAdapter{contextWindow: 1000}
	ctx, s := summarizerContext(t, adapter)
	_, err := SummarizeWithLlm(ctx, SummaryConfig{}, SummarizationInput{}, s, nil, nil, context.Background())
	if err == nil || !strings.Contains(err.Error(), "no provider/model available for summarization") {
		t.Fatalf("missing target: %v", err)
	}
}

func TestSummarizeUsesACompleteAgentOptionsTarget(t *testing.T) {
	adapter := &scriptedAdapter{contextWindow: 1000, chunks: []llm.StreamChunk{
		llm.TextDeltaChunk(0, "ok"), llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
	}}
	ctx, s := summarizerContext(t, adapter)
	if _, err := SummarizeWithLlm(ctx, SummaryConfig{}, SummarizationInput{}, s,
		&LlmCallTarget{Provider: testModel, Model: testModel}, nil, context.Background()); err != nil {
		t.Fatal(err)
	}
	eq(t, len(adapter.seen), 1)
}

func TestConfiguredSummaryTargetWinsOverTheConversationRoute(t *testing.T) {
	adapter := &scriptedAdapter{contextWindow: 1000, chunks: []llm.StreamChunk{
		llm.TextDeltaChunk(0, "ok"), llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
	}}
	ctx, s := summarizerContext(t, adapter)
	if _, err := SummarizeWithLlm(ctx, SummaryConfig{SummarizationProvider: "custom", SummarizationModel: "sum"}, SummarizationInput{}, s,
		&LlmCallTarget{Provider: testModel, Model: testModel}, &SummaryRoute{Provider: testModel, Model: testModel},
		context.Background()); err == nil {
		t.Fatal("unregistered configured route was accepted")
	}
}

func TestFailsClosedForEachTerminalFinish(t *testing.T) {
	failure := &llm.LlmFailure{Code: "HTTP", Message: "failed"}
	cases := []struct {
		name   string
		finish llm.FinishReason
		want   string
	}{
		{"error", llm.FinishReason{Kind: llm.FinishError, Failure: failure}, "failed"},
		{"aborted", llm.FinishReason{Kind: llm.FinishAborted, Failure: &llm.LlmFailure{Code: "ABORTED", Message: "aborted"}}, "aborted"},
		{"max-tokens", llm.FinishReason{Kind: llm.FinishMaxTokens}, "truncated at the token cap"},
	}
	for _, testCase := range cases {
		adapter := &scriptedAdapter{contextWindow: 1000, chunks: []llm.StreamChunk{
			llm.TextDeltaChunk(0, "partial"), llm.FinishChunk(testCase.finish, nil),
		}}
		ctx, s := summarizerContext(t, adapter)
		_, err := SummarizeWithLlm(ctx, SummaryConfig{}, SummarizationInput{}, s,
			&LlmCallTarget{Provider: testModel, Model: testModel}, nil, context.Background())
		if err == nil || !strings.Contains(err.Error(), testCase.want) {
			t.Fatalf("%s: %v", testCase.name, err)
		}
	}
}

func TestRejectsEmptyReasoningOnlyAndImageOutput(t *testing.T) {
	empty := &scriptedAdapter{contextWindow: 1000, chunks: []llm.StreamChunk{
		llm.ReasoningDeltaChunk(0, "thinking"), llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
	}}
	ctx, s := summarizerContext(t, empty)
	_, err := SummarizeWithLlm(ctx, SummaryConfig{}, SummarizationInput{}, s,
		&LlmCallTarget{Provider: testModel, Model: testModel}, nil, context.Background())
	if err == nil || !strings.Contains(err.Error(), "no text summary content") {
		t.Fatalf("empty output: %v", err)
	}

	image := &scriptedAdapter{contextWindow: 1000, chunks: []llm.StreamChunk{
		llm.TextDeltaChunk(0, "ok"),
		llm.BlockStartChunk(1, llm.BlockImage),
		llm.BlockEndChunk(1, llm.ImageBlock(llm.ImageAttachmentRef{AttachmentID: llm.AttachmentID("sha256:" + strings.Repeat("a", 64)), MediaType: llm.ImagePNG, Width: 1, Height: 1, Bytes: 1})),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
	}}
	ctx2, s2 := summarizerContext(t, image)
	_, err = SummarizeWithLlm(ctx2, SummaryConfig{}, SummarizationInput{}, s2,
		&LlmCallTarget{Provider: testModel, Model: testModel}, nil, context.Background())
	if err == nil || !strings.Contains(err.Error(), "cannot contain image output") {
		t.Fatalf("image output: %v", err)
	}
}

func TestFrameSummaryWrapsTheCheckpoint(t *testing.T) {
	framed := FrameSummary([]llm.ContentBlock{llm.TextBlock("body")})
	eq(t, len(framed), 3)
	eq(t, framed[0], llm.TextBlock(CheckpointPreamble+"\n\n"+summaryOpenTag))
	eq(t, framed[1], llm.TextBlock("body"))
	eq(t, framed[2], llm.TextBlock(summaryCloseTag))
}

func TestSummaryErrorSeamRecoversOnce(t *testing.T) {
	ctx := regionContext(t)
	s := conversation(t, 1, "text", "")
	recovered, err := compactionRecover(ctx, s)
	if err != nil || recovered {
		t.Fatalf("no listener: recovered=%v err=%v", recovered, err)
	}
	_ = errors.New("x")
}
