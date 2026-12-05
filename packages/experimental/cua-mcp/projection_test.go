// Port of DSH packages/experimental/cua-mcp/tests/projection.spec.ts: result
// projection — text passes through, screenshots become inline images,
// failures keep isError without DSH's error prefix.

package cuamcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

var fixtureImage = attachment.ImageAttachmentRef{
	AttachmentID: attachment.AttachmentID("sha256:" + strings.Repeat("a", 64)),
	MediaType:    "image/png", Bytes: 3, Width: 400, Height: 200,
}

type imageRead struct {
	ref    attachment.ImageAttachmentRef
	target *attachment.ImageRequestTarget
	signal context.Context
}

type fakeImageStore struct {
	reads    []imageRead
	requests []imageRead
}

func (s *fakeImageStore) ReadImage(signal context.Context, ref attachment.ImageAttachmentRef) (attachment.StoredImageAttachment, error) {
	s.reads = append(s.reads, imageRead{ref: ref, signal: signal})
	return attachment.StoredImageAttachment{Ref: fixtureImage, Data: []byte{1, 2, 3}}, nil
}

func (s *fakeImageStore) ReadImageRequest(signal context.Context, ref attachment.ImageAttachmentRef, target attachment.ImageRequestTarget) (attachment.RequestImageAttachment, error) {
	s.requests = append(s.requests, imageRead{ref: ref, target: &target, signal: signal})
	return attachment.RequestImageAttachment{
		VariantID: "variant", Attachment: fixtureImage, Data: []byte{9, 8}, MediaType: "image/jpeg",
		Bytes: 2, Width: 40, Height: 20, Depth: "uchar", Space: "srgb",
	}, nil
}

var successResult = tools.ToolExecutionResult{IsError: false, Value: json.RawMessage(`"ok"`), Content: []llm.ContentBlock{llm.TextBlock(`{"visits":1}`)}}

var deferredContext = []llm.Message{{Role: "user", Source: llm.MessageSource{Kind: "ptc-mode"}, Content: []llm.ContentBlock{llm.TextBlock(`{"windowId":7}`), llm.ImageBlock(fixtureImage)}}}

func marshalled(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func TestProjectionDeliversTheRequestVersionTheProgramObservedWhenTheProviderFixesATarget(t *testing.T) {
	store := &fakeImageStore{}
	signal := context.Background()
	target := &attachment.ImageRequestTarget{Width: 40, Height: 20, MaxImageBytes: 1024, ImageTargetBytes: 1024}
	result, err := ProjectToolResult(signal, successResult, deferredContext, ScreenshotDelivery{
		Attachments: store, Target: func(attachment.ImageAttachmentRef) *attachment.ImageRequestTarget { return target },
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"content":[{"type":"text","text":"{\"visits\":1}"},{"type":"text","text":"{\"windowId\":7}"},` +
		`{"type":"image","data":"` + base64.StdEncoding.EncodeToString([]byte{9, 8}) + `","mimeType":"image/jpeg"}]}`
	if got := marshalled(t, result); got != want {
		t.Fatalf("projection\n got %s\nwant %s", got, want)
	}
	if len(store.requests) != 1 || store.requests[0].ref != fixtureImage || *store.requests[0].target != *target || store.requests[0].signal != signal {
		t.Fatalf("request reads: %+v", store.requests)
	}
	if len(store.reads) != 0 {
		t.Fatalf("stored reads: %+v", store.reads)
	}
}

func TestProjectionFallsBackToTheStoredImageWithoutAFixedTargetAndNamesUnrenderableBlocks(t *testing.T) {
	store := &fakeImageStore{}
	file := llm.FileBlock(llm.FileAttachmentRef{})
	result, err := ProjectToolResult(context.Background(), tools.ToolExecutionResult{Value: json.RawMessage(`null`), Content: []llm.ContentBlock{file}}, deferredContext,
		ScreenshotDelivery{Attachments: store, Target: func(attachment.ImageAttachmentRef) *attachment.ImageRequestTarget { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"content":[{"type":"text","text":"[file content omitted]"},{"type":"text","text":"{\"windowId\":7}"},` +
		`{"type":"image","data":"` + base64.StdEncoding.EncodeToString([]byte{1, 2, 3}) + `","mimeType":"image/png"}]}`
	if got := marshalled(t, result); got != want {
		t.Fatalf("projection\n got %s\nwant %s", got, want)
	}
	if len(store.reads) != 1 || len(store.requests) != 0 {
		t.Fatalf("reads %+v requests %+v", store.reads, store.requests)
	}
}

func TestProjectionKeepsTheFlagOfAFailedExecutionAndReportsItsMessageOnceWithoutTheDSHErrorPrefix(t *testing.T) {
	store := &fakeImageStore{}
	none := ScreenshotDelivery{Attachments: store, Target: func(attachment.ImageAttachmentRef) *attachment.ImageRequestTarget { return nil }}
	failed := tools.ToolExecutionResult{
		IsError: true,
		Error:   &tools.ToolFailure{Message: "code run failed (exception): boom", Info: &tools.ToolErrorInfo{Name: "CodeRunFailedError", Code: "CODE_RUN_FAILED"}},
		// The failure rendering, then output the program displayed before it
		// failed; only the rendering carries the prefix.
		Content: []llm.ContentBlock{llm.TextBlock("Error: code run failed (exception): boom"), llm.TextBlock("Error: shown by the program")},
	}
	result, err := ProjectToolResult(context.Background(), failed, nil, none)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := marshalled(t, result), `{"content":[{"type":"text","text":"code run failed (exception): boom"},{"type":"text","text":"Error: shown by the program"}],"isError":true}`; got != want {
		t.Fatalf("failure\n got %s\nwant %s", got, want)
	}
	// A successful program that displays the same words keeps them.
	shown := tools.ToolExecutionResult{Value: json.RawMessage(`"ok"`), Content: []llm.ContentBlock{llm.TextBlock("Error: code run failed (exception): boom")}}
	result, err = ProjectToolResult(context.Background(), shown, nil, none)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := marshalled(t, result), `{"content":[{"type":"text","text":"Error: code run failed (exception): boom"}]}`; got != want {
		t.Fatalf("shown\n got %s\nwant %s", got, want)
	}
}
