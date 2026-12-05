// Shared fixtures for the spill-policy ports of DSH
// packages/spill/spill-policy/tests/*.spec.ts.

package spillpolicy

import (
	"reflect"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// eq compares two values for deep equality.
func eq(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v\nwant %#v", got, want)
	}
}

// Service keys for the optional structural faces the policy consults
// (DSH `ctx.get('llm'|'attachments'|'fs')`).
var (
	testAttachmentsKey = cordis.NewServiceKey[llm.AttachmentHostPaths]("attachments")
	testFSKey          = cordis.NewServiceKey[llm.ProcessPathMapper]("fs")
)

// imagePricingAdapter prices every image occurrence at one fixed cost.
type imagePricingAdapter struct{}

func (imagePricingAdapter) Stream(*llm.GenerateOptions) llm.ChunkStream {
	return func(func(llm.StreamChunk, error) bool) {}
}

func (imagePricingAdapter) ImageRequestPricing(string, string) llm.LlmImageRequestPricing {
	return fixedImagePricing{}
}

// fixedImagePricing prices each occurrence with the same visual tokens.
type fixedImagePricing struct{}

func (fixedImagePricing) PriceImages(images []llm.ContentBlock) []llm.LlmImageRequestPrice {
	prices := make([]llm.LlmImageRequestPrice, len(images))
	for index := range images {
		prices[index] = llm.LlmImageRequestPrice{VisualTokens: 7, Text: ""}
	}
	return prices
}

// routeAttachmentPaths is the `attachments` double: host paths under /host.
type routeAttachmentPaths struct{}

func (routeAttachmentPaths) ImageHostPath(ref llm.ImageAttachmentRef) (string, bool, error) {
	return "/host/" + string(ref.AttachmentID) + ".png", true, nil
}

func (routeAttachmentPaths) FileHostPath(ref llm.FileAttachmentRef) (string, bool, error) {
	return "/host/" + ref.Name, true, nil
}

// routeProcessPaths is the `fs` double mapping /host to /sandbox.
type routeProcessPaths struct{}

func (routeProcessPaths) ProcessPathFromHostPath(hostPath string) (string, bool) {
	return strings.Replace(hostPath, "/host/", "/sandbox/", 1), true
}

// routeSpine mounts the LLM runtime with a pricing adapter and the
// attachment/fs doubles the full-text projection needs.
func routeSpine(t *testing.T, w *world) {
	t.Helper()
	if _, err := w.root.Provide(testAttachmentsKey, llm.AttachmentHostPaths(routeAttachmentPaths{})); err != nil {
		t.Fatal(err)
	}
	if _, err := w.root.Provide(testFSKey, llm.ProcessPathMapper(routeProcessPaths{})); err != nil {
		t.Fatal(err)
	}
	runtime := llm.NewLlmRuntime(w.root)
	if _, err := w.root.Provide(llm.Key, runtime); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.RegisterAdapter(w.root, []string{"vision"}, imagePricingAdapter{}); err != nil {
		t.Fatal(err)
	}
}
