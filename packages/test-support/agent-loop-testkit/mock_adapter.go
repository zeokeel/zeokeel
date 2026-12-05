// Port of DSH packages/core/agent-loop/tests/mock-adapter.ts.
//
// Go-only placement: DSH keeps this file in `core/agent-loop/tests/` and other
// packages' specs import it directly. Go test files cannot be imported across
// packages, so the shared scripted adapter and its response helpers live in
// this test-support package instead (see PARITY 偏离 5).

package agentlooptestkit

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// TextResponse is DSH's `textResponse`: one text block streamed per rune,
// its usage, then a `stop` finish.
func TextResponse(text string) []llm.StreamChunk {
	chunks := []llm.StreamChunk{llm.BlockStartChunk(0, llm.BlockText)}
	for _, char := range text {
		chunks = append(chunks, llm.TextDeltaChunk(0, string(char)))
	}
	return append(chunks,
		llm.BlockEndChunk(0, llm.TextBlock(text)),
		llm.UsageChunk(llm.TokenUsage{InputTokens: 10, OutputTokens: len([]rune(text))}),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil),
	)
}

// MaxTokensResponse is DSH's `maxTokensResponse`: a text block cut off at the
// output-token ceiling.
func MaxTokensResponse(text string) []llm.StreamChunk {
	chunks := TextResponse(text)
	chunks[len(chunks)-1] = llm.FinishChunk(llm.FinishReason{Kind: llm.FinishMaxTokens}, nil)
	return chunks
}

// ToolCallResponse is DSH's `toolCallResponse`: an optional leading text block
// then one tool call whose JSON arguments arrive in two deltas.
func ToolCallResponse(callID, name string, args any, text string) []llm.StreamChunk {
	encoded, err := json.Marshal(args)
	if err != nil {
		panic("agent-loop-testkit: tool call arguments must encode as JSON: " + err.Error())
	}
	arguments := string(encoded)
	var chunks []llm.StreamChunk
	index := 0
	if text != "" {
		chunks = append(chunks,
			llm.BlockStartChunk(index, llm.BlockText),
			llm.TextDeltaChunk(index, text),
			llm.BlockEndChunk(index, llm.TextBlock(text)),
		)
		index++
	}
	id := llm.ToolCallID(callID)
	split := min(5, len(arguments))
	return append(chunks,
		llm.BlockStartChunk(index, llm.BlockToolCall),
		llm.ToolCallDeltaChunk(index, id, &name, arguments[:split]),
		llm.ToolCallDeltaChunk(index, id, nil, arguments[split:]),
		llm.BlockEndChunk(index, llm.ToolCallBlock(id, name, arguments)),
		llm.UsageChunk(llm.TokenUsage{InputTokens: 10, OutputTokens: 5}),
		llm.FinishChunk(llm.FinishReason{Kind: llm.FinishToolCalls}, nil),
	)
}

// ErrorResponse is one failed request: a single `error` finish. DSH specs
// script adapter failures inline; this helper keeps that terse.
func ErrorResponse(code, message string) []llm.StreamChunk {
	return []llm.StreamChunk{llm.FinishChunk(llm.FinishReason{
		Kind:    llm.FinishError,
		Failure: &llm.LlmFailure{Code: code, Message: message},
	}, nil)}
}

// HangMode selects how a hanging script entry behaves.
type HangMode int

const (
	// Hang streams one text block then waits until the request is aborted
	// (DSH `'hang'`).
	Hang HangMode = iota
	// HangSlow is DSH `'hang-slow'`: like Hang but takes 50ms to notice the
	// abort, standing in for slow real-world teardown.
	HangSlow
)

// ScriptEntry is one model call: fixed chunks, chunks computed from the
// request, or a hang with optional already-delivered chunks (DSH
// `StreamChunk[] | ((options) => StreamChunk[]) | 'hang' | 'hang-slow' |
// { hangAfter }`).
type ScriptEntry struct {
	// Chunks are streamed as is when non-nil and Compute is nil.
	Chunks []llm.StreamChunk
	// Compute derives the chunks from the request.
	Compute func(options *llm.GenerateOptions) []llm.StreamChunk
	// Hang makes the entry hang after HangAfter instead of finishing.
	Hang bool
	// HangMode selects the hang behaviour (default Hang).
	HangMode HangMode
	// HangAfter are the chunks delivered before the hang (default: one
	// `block-start` + `partial` text delta, as DSH `'hang'`).
	HangAfter []llm.StreamChunk
	// Err is thrown by the request: for an empty entry it throws before any
	// chunk (DSH's `() => never`); with chunks it throws after streaming them,
	// which is DSH's `partialToolFailure` shape.
	Err error
}

// ChunksEntry is a script entry that streams fixed chunks.
func ChunksEntry(chunks []llm.StreamChunk) ScriptEntry { return ScriptEntry{Chunks: chunks} }

// ComputeEntry is a script entry computed from the request.
func ComputeEntry(compute func(options *llm.GenerateOptions) []llm.StreamChunk) ScriptEntry {
	return ScriptEntry{Compute: compute}
}

// HangEntry is DSH `'hang'`.
func HangEntry() ScriptEntry { return ScriptEntry{Hang: true} }

// HangSlowEntry is DSH `'hang-slow'`.
func HangSlowEntry() ScriptEntry { return ScriptEntry{Hang: true, HangMode: HangSlow} }

// ThrowEntry is DSH's `() => never` script entry: the request fails with err.
func ThrowEntry(err error) ScriptEntry { return ScriptEntry{Err: err} }

// HangAfterEntry is DSH `{ hangAfter }`.
func HangAfterEntry(chunks ...llm.StreamChunk) ScriptEntry {
	return ScriptEntry{Hang: true, HangAfter: chunks}
}

// ErrScriptExhausted is the error a MockAdapter reports when the script runs
// out (DSH `MockAdapter: script exhausted`).
var ErrScriptExhausted = errors.New("MockAdapter: script exhausted")

// ErrAborted is the error a hanging entry reports once its request is
// aborted (DSH `new Error('aborted')`).
var ErrAborted = errors.New("aborted")

// MockAdapter is DSH's `MockAdapter`: each model call consumes the next script
// entry and every request is recorded for assertions.
type MockAdapter struct {
	mu       sync.Mutex
	script   []ScriptEntry
	requests []*llm.GenerateOptions
	// SystemPromptUpdate and ToolUpdate are the declared update modes of every
	// route this adapter serves.
	SystemPromptUpdate string
	ToolUpdate         string
	// Reasoning and DefaultMaxTokens are echoed by ResolveModel when non-nil.
	Reasoning        *llm.LlmModelReasoningInfo
	DefaultMaxTokens *int
	// RetryPolicies are the provider-owned retry policies this adapter
	// declares (DSH `configureRetryPolicies`).
	RetryPolicies map[string]*llm.ResolvedRetryPolicy
	// BeforePrepare runs inside PrepareCall, i.e. after the loop assembled the
	// step and before the request is dispatched (DSH specs spy on
	// `adapter.prepareCall` to change state in that window).
	BeforePrepare func()
}

// NewMockAdapter creates an adapter that plays entries in order.
func NewMockAdapter(entries ...ScriptEntry) *MockAdapter {
	return &MockAdapter{script: append([]ScriptEntry{}, entries...)}
}

// AppendScript appends entries to the replay script after construction; DSH
// specs push onto the harness's script array in the middle of a case.
func (a *MockAdapter) AppendScript(entries ...ScriptEntry) {
	a.mu.Lock()
	a.script = append(a.script, entries...)
	a.mu.Unlock()
}

// Requests returns the recorded requests, oldest first.
func (a *MockAdapter) Requests() []*llm.GenerateOptions {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]*llm.GenerateOptions{}, a.requests...)
}

// Remaining reports how many script entries are still unplayed.
func (a *MockAdapter) Remaining() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.script)
}

// ResolveModel implements the adapter's model resolution, echoing the
// adapter-level defaults exactly as DSH's MockAdapter does.
func (a *MockAdapter) ResolveModel(_ context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	info := llm.LlmResolvedModelInfo{
		LlmModelInfo:       llm.LlmModelInfo{Provider: provider, ID: model, Name: model},
		DefaultMaxTokens:   a.DefaultMaxTokens,
		Reasoning:          a.Reasoning,
		SystemPromptUpdate: a.SystemPromptUpdate,
		ToolUpdate:         a.ToolUpdate,
	}
	return info, nil
}

// PrepareCall implements llm.CallPreparerAdapter: it runs the optional
// BeforePrepare hook and then returns the adapter's ordinary prepared call.
func (a *MockAdapter) PrepareCall(signal context.Context, provider, model string) (llm.PreparedAdapterCall, error) {
	if a.BeforePrepare != nil {
		a.BeforePrepare()
	}
	// The default prepared call, inlined: llm.AdapterPrepareCall would call
	// this method again (the adapter is a CallPreparerAdapter itself).
	info, err := llm.AdapterResolveModel(a, signal, provider, model)
	if err != nil {
		return llm.PreparedAdapterCall{}, err
	}
	return llm.PreparedAdapterCall{Model: info, Stream: a.Stream}, nil
}

// ProviderRetryPolicy implements llm.RetryPolicyAdapter.
func (a *MockAdapter) ProviderRetryPolicy(provider string) *llm.ResolvedRetryPolicy {
	if a.RetryPolicies == nil {
		return nil
	}
	return a.RetryPolicies[provider]
}

// Stream implements llm.LlmAdapter.
func (a *MockAdapter) Stream(options *llm.GenerateOptions) llm.ChunkStream {
	return func(yield func(llm.StreamChunk, error) bool) {
		a.mu.Lock()
		a.requests = append(a.requests, options)
		if len(a.script) == 0 {
			a.mu.Unlock()
			yield(llm.StreamChunk{}, ErrScriptExhausted)
			return
		}
		entry := a.script[0]
		a.script = a.script[1:]
		a.mu.Unlock()

		if entry.Err != nil && entry.Chunks == nil && entry.Compute == nil {
			yield(llm.StreamChunk{}, entry.Err)
			return
		}

		if entry.Hang {
			delivered := entry.HangAfter
			if delivered == nil && entry.HangMode == Hang {
				delivered = []llm.StreamChunk{llm.BlockStartChunk(0, llm.BlockText), llm.TextDeltaChunk(0, "partial")}
			}
			for _, chunk := range delivered {
				if !yield(chunk, nil) {
					return
				}
			}
			// Delivered chunks are pushed by the time yield returns.
			if entry.HangMode == HangSlow {
				if !waitAbort(options.Signal, true) {
					return
				}
			} else if !waitAbort(options.Signal, false) {
				return
			}
			yield(llm.StreamChunk{}, ErrAborted)
			return
		}

		chunks := entry.Chunks
		if entry.Compute != nil {
			chunks = entry.Compute(options)
		}
		for _, chunk := range chunks {
			if options.Signal != nil && options.Signal.Err() != nil {
				yield(llm.StreamChunk{}, ErrAborted)
				return
			}
			if !yield(chunk, nil) {
				return
			}
		}
		if entry.Err != nil {
			yield(llm.StreamChunk{}, entry.Err)
		}
	}
}

// hangSlowDelay is DSH's `hang-slow` observation delay.
const hangSlowDelay = 50 * time.Millisecond

// waitAbort blocks until signal aborts or was already aborted, reporting
// whether the request is aborted. slow models DSH's `hang-slow` 50ms
// observation delay. A nil signal cannot abort, so the entry settles at once.
func waitAbort(signal context.Context, slow bool) bool {
	if signal == nil {
		return true
	}
	if slow {
		defer time.Sleep(hangSlowDelay)
	}
	if signal.Err() != nil {
		return true
	}
	<-signal.Done()
	return true
}
