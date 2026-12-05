// Port of DSH packages/core/tool-registry-ptc/tests/ptc.spec.ts: the
// `tools/ptc-dispatch-log` waterfall cases — a listener may replace the
// durable copy, and a throwing listener is contained with the original
// settled content logged.

package toolregistryptc

import (
	"context"
	"strconv"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
)

func TestPtcDispatchLogListenerReplacesOnlyTheDurableCopy(t *testing.T) {
	h := setup(t, setupOptions{})
	stub := h.agent(t)
	h.registerEcho(t, "echo")
	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		value, err := call(spec, "echo", map[string]any{"value": "x"})
		if err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		return printed(anyText(value)), nil
	})
	preview := "(Omitted 100 bytes. Full result stored at: /tmp/spill.txt.)"
	disposer, err := OnPtcDispatchLog(h.root, func(_ context.Context, dispatch *PtcDispatchLog, next func() ([]llm.ContentBlock, error)) ([]llm.ContentBlock, error) {
		if _, err := next(); err != nil {
			return nil, err
		}
		return []llm.ContentBlock{llm.TextBlock(preview)}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(disposer.Dispose)
	result := h.runCode(t, "program", runExtras{agent: stub})
	if result.IsError {
		t.Fatalf("unexpected error: %+v", result.Error)
	}
	// The program and the model-visible result keep the settled value.
	if got := contentText(result.Content); got != "echo:x" {
		t.Fatalf("model-visible content = %q", got)
	}
	events := ptcEvents(t, stub, EventPtcDispatch)
	if len(events) != 1 {
		t.Fatalf("dispatch events = %d, want 1", len(events))
	}
	blocks, _ := events[0]["content"].([]any)
	if len(blocks) != 1 {
		t.Fatalf("durable content = %v", events[0]["content"])
	}
	block, _ := blocks[0].(map[string]any)
	if block["text"] != preview {
		t.Fatalf("durable content = %v", events[0]["content"])
	}
}

func TestPtcDispatchLogThrowingListenerIsContained(t *testing.T) {
	h := setup(t, setupOptions{})
	stub := h.agent(t)
	h.registerEcho(t, "echo")
	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		value, err := call(spec, "echo", map[string]any{"value": "y"})
		if err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		return printed(anyText(value)), nil
	})
	disposer, err := OnPtcDispatchLog(h.root, func(context.Context, *PtcDispatchLog, func() ([]llm.ContentBlock, error)) ([]llm.ContentBlock, error) {
		panic("listener failed")
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(disposer.Dispose)
	result := h.runCode(t, "program", runExtras{agent: stub})
	if result.IsError {
		t.Fatalf("a throwing log listener must not fail the dispatch: %+v", result.Error)
	}
	if got := contentText(result.Content); got != "echo:y" {
		t.Fatalf("content = %q", got)
	}
	events := ptcEvents(t, stub, EventPtcDispatch)
	if len(events) != 1 {
		t.Fatalf("dispatch events = %d, want 1", len(events))
	}
	blocks, _ := events[0]["content"].([]any)
	block, _ := blocks[0].(map[string]any)
	if block["text"] != "echo:y" {
		t.Fatalf("durable content = %v, want the original settled content", events[0]["content"])
	}
}

// TestPtcDispatchNeverDerivesAModelMessage ports the reconstruction rule: a
// `tool/ptc-dispatch` event is log-only.
func TestPtcDispatchNeverDerivesAModelMessage(t *testing.T) {
	h := setup(t, setupOptions{})
	stub := h.agent(t)
	h.registerEcho(t, "echo")
	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		value, err := call(spec, "echo", map[string]any{"value": "x"})
		if err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		return printed(anyText(value)), nil
	})
	result := h.runCode(t, "program", runExtras{agent: stub})
	if result.IsError {
		t.Fatalf("unexpected error: %+v", result.Error)
	}
	messages, err := stub.Session().DeriveMessages()
	if err != nil {
		t.Fatal(err)
	}
	for _, message := range messages {
		for _, block := range message.Content {
			if block.Type == llm.BlockToolCall {
				t.Fatalf("a sub-dispatch derived a model tool call: %+v", block)
			}
		}
	}
	_ = tools.RunCodeName
}

// TestDurableDispatchEventsKeepSubmissionOrder pins the append order the DSH
// microtask queue gives `tool/ptc-dispatch`: settle events are appended in
// commit (submission) order even though their log-content listeners run
// concurrently.
func TestDurableDispatchEventsKeepSubmissionOrder(t *testing.T) {
	for round := 0; round < 20; round++ {
		h := setup(t, setupOptions{})
		a := h.agent(t)
		h.registerEcho(t, "echo")
		h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
			for index := 0; index < 6; index++ {
				if _, err := call(spec, "echo", map[string]any{"value": string(rune('a' + index))}); err != nil {
					return ptcruntime.PtcRunResult{}, err
				}
			}
			return printed("done"), nil
		})
		if result := h.runCode(t, "program", runExtras{agent: a}); result.IsError {
			t.Fatalf("unexpected error: %+v", result.Error)
		}
		events := ptcEvents(t, a, EventPtcDispatch)
		if len(events) != 6 {
			t.Fatalf("dispatch events = %d, want 6", len(events))
		}
		for index, event := range events {
			want := "call-1:ptc:" + strconv.Itoa(index+1)
			if event["subCallId"] != want {
				t.Fatalf("round %d: event %d is %v, want %s", round, index, event["subCallId"], want)
			}
		}
	}
}
