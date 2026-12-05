// Port of the remaining DSH packages/core/tool-registry-ptc/tests/ptc.spec.ts
// areas: program images backed by the real attachment store, the exclusive
// call barrier through post-execute, and the submission-ordered commit of
// post-execute contexts under out-of-order completion.

package toolregistryptc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	attachmentlocal "github.com/zeokeel/zeokeel/packages/attachment/attachment-local"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
)

// pngBytes returns a real 2x2 PNG accepted by the attachment store.
func pngBytes(t *testing.T) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, 2, 2))
	picture.Set(0, 0, color.RGBA{R: 255, A: 255})
	picture.Set(1, 1, color.RGBA{G: 255, A: 255})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

// imageContentTool registers a content-style tool whose canonical value is
// one image block list referencing the given attachment (DSH's
// `defineContentToolFixture`).
func imageContentTool(t *testing.T, h *harness, name string, ref attachment.ImageAttachmentRef) {
	t.Helper()
	value := map[string]any{"value": []any{map[string]any{
		"type": "image",
		"attachment": map[string]any{
			"attachmentId": string(ref.AttachmentID), "mediaType": string(ref.MediaType),
			"bytes": ref.Bytes, "width": ref.Width, "height": ref.Height,
		},
	}}}
	definition := &tools.ToolDefinition{
		ToolSchema: llm.ToolSchema{Name: name, Description: "Return one image.", Parameters: json.RawMessage(`{"type":"object","properties":{}}`)},
		Output: tools.ToolOutputDefinition{
			Schema: &tools.JsonSchemaNode{Type: "object"},
			Render: func(_ json.RawMessage, raw json.RawMessage) ([]llm.ContentBlock, error) {
				return []llm.ContentBlock{llm.TextBlock("captured"), llm.ImageBlock(ref)}, nil
			},
		},
		Execute: func(_ json.RawMessage, _ *tools.ToolExecution) (any, error) {
			return value, nil
		},
	}
	if _, err := h.tools.Register(h.root, definition); err != nil {
		t.Fatal(err)
	}
}

// textContentTool registers a content-style tool returning one text block.
func textContentTool(t *testing.T, h *harness, name, text string) {
	t.Helper()
	definition := &tools.ToolDefinition{
		ToolSchema: llm.ToolSchema{Name: name, Description: "Return text.", Parameters: json.RawMessage(`{"type":"object","properties":{}}`)},
		Output: tools.ToolOutputDefinition{
			Schema: &tools.JsonSchemaNode{Type: "object"},
			Render: func(_ json.RawMessage, _ json.RawMessage) ([]llm.ContentBlock, error) {
				return []llm.ContentBlock{llm.TextBlock(text)}, nil
			},
		},
		Execute: func(_ json.RawMessage, _ *tools.ToolExecution) (any, error) {
			return map[string]any{"value": []any{map[string]any{"type": "text", "text": text}}}, nil
		},
	}
	if _, err := h.tools.Register(h.root, definition); err != nil {
		t.Fatal(err)
	}
}

// TestProgramImageFromTheRealAttachmentStore ports "returns one read_image
// result as a program image when storage exposes its program path": the
// program value carries a PtcImage whose path is the attachment's host file
// mapped into the program filesystem.
func TestProgramImageFromTheRealAttachmentStore(t *testing.T) {
	h := setup(t, setupOptions{})
	mount(t, h.root, attachmentlocal.Plugin{}, map[string]any{"dshHome": h.dir})
	store, ok := cordis.Get(h.root, attachment.Key)
	if !ok || store == nil {
		t.Fatal("attachments service missing")
	}
	files, ok := cordis.Get(h.root, fs.Key)
	if !ok || files == nil {
		t.Fatal("fs service missing")
	}
	ref, err := store.SaveImage(attachment.SaveImageAttachment{Data: pngBytes(t), MediaType: "image/png"})
	if err != nil {
		t.Fatal(err)
	}
	hostPath, ok, err := store.ImageHostPath(ref)
	if err != nil || !ok {
		t.Fatalf("image host path: %v, %v", ok, err)
	}
	programPath, ok := files.ProcessPathFromHostPath(hostPath)
	if !ok {
		t.Fatalf("fs must expose %s", hostPath)
	}
	imageContentTool(t, h, "read_image", ref)
	var value any
	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		got, err := call(spec, "read_image", map[string]any{})
		if err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		value = got
		return printed("ok"), nil
	})
	result := h.runCode(t, "program", runExtras{})
	if result.IsError {
		t.Fatalf("unexpected error: %+v", result.Error)
	}
	image, isImage := value.(*ptcruntime.PtcImage)
	if !isImage {
		t.Fatalf("binding value = %#v, want a PtcImage", value)
	}
	if image.Path != programPath {
		t.Fatalf("path = %q, want %q", image.Path, programPath)
	}
	if image.Attachment.AttachmentID != ref.AttachmentID || image.Attachment.MediaType != ref.MediaType {
		t.Fatalf("attachment = %+v, want %+v", image.Attachment, ref)
	}
}

// TestProgramImageRequiresAReadableStoragePath ports the rejection when the
// stored image has no readable path in the program filesystem.
func TestProgramImageRequiresAReadableStoragePath(t *testing.T) {
	h := setup(t, setupOptions{})
	ref := attachment.ImageAttachmentRef{AttachmentID: attachment.AttachmentID("sha256:" + repeatChar('a', 64)), MediaType: "image/png", Bytes: 1, Width: 1, Height: 1}
	imageContentTool(t, h, "read_image", ref)
	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		if _, err := call(spec, "read_image", map[string]any{}); err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		return printed("unexpected"), nil
	})
	result := h.runCode(t, "program", runExtras{})
	if !result.IsError {
		t.Fatal("the program call must fail")
	}
	mustContain(t, result.Error.Message, "Image storage must expose a readable path in the program filesystem")
}

// TestCuaReturnsAnInspectableTextObservation ports the `cua` text-observation
// presentation case.
func TestCuaReturnsAnInspectableTextObservation(t *testing.T) {
	h := setup(t, setupOptions{})
	textContentTool(t, h, "cua", "Window selected")
	var printedValue any
	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		got, err := call(spec, "cua", map[string]any{})
		if err != nil {
			return ptcruntime.PtcRunResult{}, err
		}
		value, ok := got.(*ptcruntime.PtcInspectableValue)
		if !ok {
			return ptcruntime.PtcRunResult{}, fmt.Errorf("expected rendered binding value, got %#v", got)
		}
		printedValue = value
		return printed(anyText(value)), nil
	})
	result := h.runCode(t, "program", runExtras{})
	if result.IsError {
		t.Fatalf("unexpected error: %+v", result.Error)
	}
	inspectable, _ := printedValue.(*ptcruntime.PtcInspectableValue)
	if inspectable == nil || inspectable.Text != "Window selected" {
		t.Fatalf("inspectable = %#v", printedValue)
	}
	if len(result.Content) != 1 || !strings.Contains(result.Content[0].Text, "Window selected") {
		t.Fatalf("content = %+v", result.Content)
	}
}

func repeatChar(c byte, n int) string {
	return string(bytes.Repeat([]byte{c}, n))
}

// gate is a channel-based execution gate used to hold one tool body.
type gate struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func newGate() *gate {
	return &gate{entered: make(chan struct{}, 8), release: make(chan struct{})}
}

func (g *gate) enter() {
	g.entered <- struct{}{}
	<-g.release
}

func (g *gate) waitEntered(t *testing.T) {
	t.Helper()
	select {
	case <-g.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the tool body did not start")
	}
}

func (g *gate) open() { g.once.Do(func() { close(g.release) }) }

// gatedTool registers a tool whose body blocks until its gate opens, with the
// declared concurrency safety (DSH `registerGated`).
func gatedTool(t *testing.T, h *harness, name string, safe bool) *gate {
	t.Helper()
	g := newGate()
	definition := &tools.ToolDefinition{
		ToolSchema: llm.ToolSchema{
			Name: name, Description: "Gated tool " + name + ".",
			Parameters: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}}}`),
		},
		Output: tools.ToolOutputDefinition{
			Schema: &tools.JsonSchemaNode{Type: "object"},
			Render: func(_ json.RawMessage, _ json.RawMessage) ([]llm.ContentBlock, error) {
				return []llm.ContentBlock{llm.TextBlock("gated")}, nil
			},
		},
		IsConcurrencySafe: func(json.RawMessage) bool { return safe },
		Execute: func(_ json.RawMessage, _ *tools.ToolExecution) (any, error) {
			g.enter()
			return map[string]any{"done": true}, nil
		},
	}
	if _, err := h.tools.Register(h.root, definition); err != nil {
		t.Fatal(err)
	}
	return g
}

// TestExclusiveCallHoldsItsBarrierThroughPostExecute ports "an exclusive call
// holds its barrier through post-execute: the next start waits for the
// commit": a parallel read must not start while the exclusive call's
// post-execute pipeline is open.
func TestExclusiveCallHoldsItsBarrierThroughPostExecute(t *testing.T) {
	h := setup(t, setupOptions{})
	writer := gatedTool(t, h, "writer", false)
	reader := gatedTool(t, h, "safe_read", true)
	var mu sync.Mutex
	var stages []string
	postEntered := make(chan struct{})
	releasePost := make(chan struct{})
	disposer, err := tools.OnPostExecute(h.root, func(_ context.Context, exec *tools.ToolExecution, _ tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		if exec.Name == "writer" {
			mu.Lock()
			stages = append(stages, "post-enter:writer")
			mu.Unlock()
			close(postEntered)
			<-releasePost
			mu.Lock()
			stages = append(stages, "post-exit:writer")
			mu.Unlock()
		}
		return next()
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(disposer.Dispose)

	var writerErr, readerErr error
	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, writerErr = call(spec, "writer", map[string]any{"id": "w"})
		}()
		writer.waitEntered(t)
		writer.open()
		<-postEntered
		// The writer's body is done and its post-execute is running; the
		// parallel read must not have started.
		select {
		case <-reader.entered:
			t.Error("the parallel read started before the exclusive commit finished")
		default:
		}
		close(releasePost)
		go func() {
			defer wg.Done()
			_, readerErr = call(spec, "safe_read", map[string]any{"id": "r"})
		}()
		reader.waitEntered(t)
		reader.open()
		wg.Wait()
		return printed("barrier-through-commit"), nil
	})
	result := h.runCode(t, "program", runExtras{})
	if result.IsError {
		t.Fatalf("unexpected error: %+v (%v, %v)", result.Error, writerErr, readerErr)
	}
	if writerErr != nil || readerErr != nil {
		t.Fatalf("writer %v, reader %v", writerErr, readerErr)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(stages) != 2 || stages[0] != "post-enter:writer" || stages[1] != "post-exit:writer" {
		t.Fatalf("stages = %v", stages)
	}
}

// TestPostExecuteAndContextsStayInSubmissionOrder ports "post-execute and
// context commitment stay in submission order under out-of-order completion".
func TestPostExecuteAndContextsStayInSubmissionOrder(t *testing.T) {
	h := setup(t, setupOptions{})
	first := gatedTool(t, h, "safe_read", true)
	var mu sync.Mutex
	var postOrder []string
	disposer, err := tools.OnPostExecute(h.root, func(_ context.Context, exec *tools.ToolExecution, _ tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		if exec.Name != "safe_read" {
			return next()
		}
		mu.Lock()
		postOrder = append(postOrder, string(exec.CallID))
		mu.Unlock()
		return tools.PostToolDecision{
			Kind: tools.DecisionAccept,
			AdditionalContexts: []llm.Message{llm.CreateUserMessage(
				[]llm.ContentBlock{llm.TextBlock("ctx:" + string(exec.CallID))},
				llm.MessageSource{Kind: "order-probe"})},
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(disposer.Dispose)

	h.runtime.setBehavior(func(spec ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
		var wg sync.WaitGroup
		var errs [2]error
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, errs[0] = call(spec, "safe_read", map[string]any{"id": "a"})
		}()
		go func() {
			defer wg.Done()
			_, errs[1] = call(spec, "safe_read", map[string]any{"id": "b"})
		}()
		// Both calls are queued on the same gate: they enter in submission
		// order, then complete.
		first.waitEntered(t)
		first.waitEntered(t)
		first.open()
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				return ptcruntime.PtcRunResult{}, err
			}
		}
		return printed("ordered-commit"), nil
	})
	result := h.runCode(t, "program", runExtras{})
	if result.IsError {
		t.Fatalf("unexpected error: %+v", result.Error)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(postOrder) != 2 || postOrder[0] == postOrder[1] {
		t.Fatalf("post order = %v", postOrder)
	}
	if len(result.AdditionalContexts) != 2 {
		t.Fatalf("additional contexts = %d", len(result.AdditionalContexts))
	}
	for index, message := range result.AdditionalContexts {
		want := "ctx:" + postOrder[index]
		if len(message.Content) != 1 || message.Content[0].Text != want {
			t.Fatalf("context %d = %+v, want %s", index, message, want)
		}
	}
}
