// Go-only attachment-storage cases: an attachment refusal and a storage
// failure the attachment service does not classify.
//
// DSH's equivalent (tests/tool-document.spec.ts "reports attachment refusals
// and passes other storage failures through") substitutes a fake Office
// service returning invalid image bytes and spies on `saveImages`. The Go case
// drives the real Office provider, the real Kit CLI and the real local
// attachment store: malformed bytes are refused by the store's own decoder, and
// a store whose home cannot be created fails with the operating system's error.

package tooldocument

import (
	"errors"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	attachmentlocal "github.com/zeokeel/zeokeel/packages/attachment/attachment-local"
)

// TestPassesTheAggregateImageByteLimitToTheEngine shows where the deployment's
// aggregate byte limit is enforced: the tool composes it into the engine's
// request, so the engine refuses an over-budget batch before anything reaches
// storage. (The one attachment refusal this row still rethrows itself is the
// image-count gate: the scripted engine of
// TestRefusesAMessageBatchAboveTheAttachmentImageCountLimit ignores the page
// hint that the real engine honours.)
func TestPassesTheAggregateImageByteLimitToTheEngine(t *testing.T) {
	host := newOfficeHostWith(t, officeHostOptions{KitCLI: fakeKitCLI(t),
		Store: attachmentlocal.Config{MaxMessageImageBytes: 8}})
	input := host.write(t, "deck.pptx", []byte("PK\x03\x04office"))
	stub := host.agent(t, "vision-model")
	_, _, err := host.execute(t, ToolRender, map[string]any{"input": "deck.pptx"}, stub)
	if err == nil {
		t.Fatal("an image batch above the aggregate byte limit was stored")
	}
	if code := codeOfTool(err); code != CodeOutputTooLarge {
		t.Fatalf("code = %q (%v)", code, err)
	}
	// The provider enforces the composed byte budget on the engine's declared
	// image total before it reads a single image.
	want := `cannot render "` + input + `": The rendered images total`
	if !strings.HasPrefix(err.Error(), want) {
		t.Fatalf("message = %q, want the %q prefix", err.Error(), want)
	}
}

// failingStore delegates every attachment operation to the real local store
// except `SaveImages`, which fails with an error the attachment package does not
// classify (DSH's `vi.spyOn(attachments, 'saveImages')`).
type failingStore struct {
	attachment.AttachmentStore
	err error
}

// SaveImages implements attachment.AttachmentStore.
func (s failingStore) SaveImages([]attachment.SaveImageAttachment) ([]attachment.ImageAttachmentRef, error) {
	return nil, s.err
}

// TestPassesAnUnclassifiedStorageFailureThrough covers DSH "passes other storage
// failures through": a storage failure the attachment service does not classify
// reaches the model unchanged, with no attachment and no Office tool code.
func TestPassesAnUnclassifiedStorageFailureThrough(t *testing.T) {
	host := newOfficeHostWith(t, officeHostOptions{KitCLI: fakeKitCLI(t),
		WrapStore: func(inner attachment.AttachmentStore) attachment.AttachmentStore {
			return failingStore{AttachmentStore: inner, err: errors.New("disk failure")}
		}})
	host.write(t, "deck.pptx", []byte("PK\x03\x04office"))
	stub := host.agent(t, "vision-model")
	_, _, err := host.execute(t, ToolRender, map[string]any{"input": "deck.pptx"}, stub)
	if err == nil {
		t.Fatal("an image was stored by a store that cannot save")
	}
	if attachment.IsAttachmentError(err) {
		t.Fatalf("the failure was classified as an attachment refusal: %v", err)
	}
	if code := codeOfTool(err); code != "" {
		t.Fatalf("the failure was classified as an Office tool error: %q", code)
	}
	if err.Error() != "disk failure" {
		t.Fatalf("message = %q, want the storage failure unchanged", err.Error())
	}
}

// TestReportsAStoreThatCannotPersist covers the operating system's own failure:
// the store cannot create its home directory, reports the classified
// `ATTACHMENT_WRITE_FAILED` refusal, and the tool rethrows it with the call.
func TestReportsAStoreThatCannotPersist(t *testing.T) {
	host := newOfficeHostWith(t, officeHostOptions{KitCLI: fakeKitCLI(t), StoreFailure: true})
	input := host.write(t, "deck.pptx", []byte("PK\x03\x04office"))
	stub := host.agent(t, "vision-model")
	_, _, err := host.execute(t, ToolRender, map[string]any{"input": "deck.pptx"}, stub)
	if err == nil {
		t.Fatal("an image was stored by a store that cannot commit")
	}
	if !attachment.IsAttachmentError(err) || attachment.CodeOf(err) != "ATTACHMENT_WRITE_FAILED" {
		t.Fatalf("code = %q (%v)", attachment.CodeOf(err), err)
	}
	want := `cannot render "` + input + `": Unable to persist attachment.`
	if err.Error() != want {
		t.Fatalf("message = %q, want %q", err.Error(), want)
	}
}
