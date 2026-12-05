// Port of DSH packages/core/tool-registry-ptc/tests/ptc.spec.ts: the
// per-program execution-control validation (timeout values) and the program
// image cases (value substitution, deferred result images, policy-removed
// image output).

package toolregistryptc

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
)

func TestRejectsInvalidTimeoutsBeforeRuntimeExecution(t *testing.T) {
	cases := map[string]any{
		"zero":     0.0,
		"negative": -1.0,
		"string":   "1000",
		"null":     nil,
	}
	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			h := controlledSetup(t, true)
			stub := h.agent(t)
			result := h.runCode(t, "program", runExtras{agent: stub, args: map[string]any{"timeoutMs": value}})
			if !result.IsError {
				t.Fatalf("timeoutMs %v was accepted", value)
			}
			if code := errorCode(result); code != "INVALID_ARGS" {
				t.Fatalf("code = %q, want INVALID_ARGS (%+v)", code, result.Error)
			}
			if got := len(h.runtime.runRequests()); got != 0 {
				t.Fatalf("the program ran %d times, want 0", got)
			}
		})
	}
}

// TestSubstituteProgramImages ports `substituteProgramImages`: only entries
// naming one of the finalized result images are replaced, an unreadable
// image fails the whole substitution, and entries naming another (removed)
// attachment stay JSON.
func TestSubstituteProgramImages(t *testing.T) {
	ref := func(id string) llm.ImageAttachmentRef {
		return llm.ImageAttachmentRef{AttachmentID: llm.AttachmentID(id), MediaType: "image/png"}
	}
	imageEntry := func(id string) map[string]any {
		return map[string]any{"type": "image", "attachment": map[string]any{"attachmentId": id}}
	}
	images := []llm.ContentBlock{llm.ImageBlock(ref("sha256:kept"))}
	programImage := func(got llm.ImageAttachmentRef) *ptcruntime.PtcImage {
		if got.AttachmentID != "sha256:kept" {
			return nil
		}
		return &ptcruntime.PtcImage{Path: "/images/kept.png", Attachment: got}
	}

	t.Run("substitutes every finalized reference", func(t *testing.T) {
		value := map[string]any{"items": []any{imageEntry("sha256:kept")}}
		result, ok := SubstituteProgramImages(value, images, programImage)
		if !ok {
			t.Fatal("a fully substitutable value must succeed")
		}
		entry, _ := result.(map[string]any)["items"].([]any)[0].(*ptcruntime.PtcImage)
		if entry == nil || entry.Path != "/images/kept.png" {
			t.Fatalf("result = %#v", result)
		}
		// The canonical value is not modified.
		if value["items"].([]any)[0].(map[string]any)["type"] != "image" {
			t.Fatal("the input value was mutated")
		}
	})

	t.Run("keeps entries naming another attachment as JSON", func(t *testing.T) {
		value := []any{imageEntry("sha256:kept"), imageEntry("sha256:removed")}
		result, ok := SubstituteProgramImages(value, images, programImage)
		if !ok {
			t.Fatal("a non-finalized attachment must not block substitution")
		}
		items := result.([]any)
		if _, isImage := items[0].(*ptcruntime.PtcImage); !isImage {
			t.Fatalf("first entry = %#v", items[0])
		}
		kept, isMap := items[1].(map[string]any)
		if !isMap || kept["type"] != "image" {
			t.Fatalf("second entry = %#v", items[1])
		}
	})

	t.Run("fails when a finalized image is not readable", func(t *testing.T) {
		value := imageEntry("sha256:kept")
		if _, ok := SubstituteProgramImages(value, images, func(llm.ImageAttachmentRef) *ptcruntime.PtcImage {
			return nil
		}); ok {
			t.Fatal("an unreadable finalized image must fail the substitution")
		}
	})
}

// imageTool registers a tool whose content carries one image block; the
// image is not stored, so only the content-level paths run.
func imageTool(t *testing.T, h *harness, name, value string, images int) {
	t.Helper()
	definition, err := tools.DefineTool(tools.DefineToolOptions[map[string]any, string]{
		Name: name, Description: "Image tool " + name + ".",
		Parameters: tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[map[string]any, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(map[string]any, string) []llm.ContentBlock {
				blocks := []llm.ContentBlock{llm.TextBlock("captured")}
				for index := 0; index < images; index++ {
					blocks = append(blocks, llm.ImageBlock(llm.ImageAttachmentRef{
						AttachmentID: llm.AttachmentID("sha256:image" + string(rune('a'+index))),
						MediaType:    "image/png", Bytes: 8, Width: 1, Height: 1,
					}))
				}
				return blocks
			},
		},
		Execute: func(map[string]any, *tools.ToolExecution) (string, error) { return value, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.tools.Register(h.root, definition); err != nil {
		t.Fatal(err)
	}
}

// TestDeliversResultImagesTheProgramValueDoesNotReferenceAsDeferredContext
// ports the deferred-image case: when the value does not carry the image
// entries, the finalized content reaches the model through the outer
// run_code result instead of the program.
func TestDeliversResultImagesTheProgramValueDoesNotReferenceAsDeferredContext(t *testing.T) {
	h := setup(t, setupOptions{})
	imageTool(t, h, "screenshot", "taken", 1)
	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		value, err := call(spec, "screenshot", map[string]any{})
		if err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		return printed(anyText(value)), nil
	})
	batch, err := h.tools.Execute(tools.ToolBatchInput{
		Calls:  []llm.ContentBlock{llm.ToolCallBlock("call-1", tools.RunCodeName, `{"code":"x","description":"Take a screenshot"}`)},
		Signal: context.Background(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if batch.Results[0].Result.IsError {
		t.Fatalf("unexpected error: %+v", batch.Results[0].Result.Error)
	}
	if len(batch.AdditionalContexts) != 1 {
		t.Fatalf("deferred contexts = %d, want 1", len(batch.AdditionalContexts))
	}
	hasImage := false
	for _, block := range batch.AdditionalContexts[0].Content {
		if block.Type == llm.BlockImage {
			hasImage = true
		}
	}
	if !hasImage {
		t.Fatalf("the deferred context did not carry the image: %+v", batch.AdditionalContexts[0])
	}
	if batch.AdditionalContexts[0].Source.Kind != SourcePtcMode {
		t.Fatalf("source = %q, want %q", batch.AdditionalContexts[0].Source.Kind, SourcePtcMode)
	}
}

// TestRejectsImageProducingToolsWithoutExactlyOneImage ports the
// `read_image` / multi-image rejection of the program binding.
func TestRejectsImageProducingToolsWithoutExactlyOneImage(t *testing.T) {
	cases := []struct {
		name   string
		tool   string
		images int
	}{
		{"read_image without an image", "read_image", 0},
		{"cua with two images", "cua", 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := setup(t, setupOptions{})
			imageTool(t, h, tc.tool, "value", tc.images)
			h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
				_, err := call(spec, tc.tool, map[string]any{})
				if err == nil {
					return printed("unexpected"), nil
				}
				return ptcruntime.PtcRunResult{}, err
			})
			result := h.runCode(t, "program", runExtras{})
			if !result.IsError {
				t.Fatal("the program call must fail")
			}
			if !strings.Contains(result.Error.Message, "Image-producing tools must return exactly one image") {
				t.Fatalf("message = %q", result.Error.Message)
			}
		})
	}
}

// TestRejectsAnImageRemovedByANestedPostExecuteDecision ports the
// policy-removed image case: the program receives the removal notice rather
// than a stale value.
func TestRejectsAnImageRemovedByANestedPostExecuteDecision(t *testing.T) {
	h := setup(t, setupOptions{})
	imageTool(t, h, "read_image", "value", 1)
	disposer, err := tools.OnPostExecute(h.root, func(_ context.Context, exec *tools.ToolExecution, result tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		if exec.Name != "read_image" {
			return next()
		}
		return tools.PostToolDecision{Kind: tools.DecisionAccept, Content: []llm.ContentBlock{llm.TextBlock("removed by policy")}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(disposer.Dispose)
	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		_, err := call(spec, "read_image", map[string]any{})
		if err == nil {
			return printed("unexpected"), nil
		}
		return ptcruntime.PtcRunResult{}, err
	})
	result := h.runCode(t, "program", runExtras{})
	if !result.IsError {
		t.Fatal("the program call must fail")
	}
	mustContain(t, result.Error.Message, "Image output was removed by a tool output policy.", "removed by policy")
}

// TestLogsIndependentArgumentSnapshots ports "dispatches and logs
// independent snapshots of the same lossless JSON value": the tool and the
// durable log never share a mutable value.
func TestLogsIndependentArgumentSnapshots(t *testing.T) {
	h := setup(t, setupOptions{})
	h.registerEcho(t, "echo")
	var logged []map[string]any
	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		value, err := call(spec, "echo", map[string]any{"value": "same"})
		if err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		return printed(anyText(value)), nil
	})
	agentStub := h.agent(t)
	result := h.runCode(t, "program", runExtras{agent: agentStub})
	if result.IsError {
		t.Fatalf("unexpected error: %+v", result.Error)
	}
	for _, data := range ptcEvents(t, agentStub, EventPtcDispatch) {
		logged = append(logged, data)
	}
	if len(logged) != 1 {
		t.Fatalf("dispatch events = %d, want 1", len(logged))
	}
	encoded, _ := json.Marshal(logged[0]["arguments"])
	if string(encoded) != `{"value":"same"}` {
		t.Fatalf("logged arguments = %s", encoded)
	}
}
