// Port of DSH packages/llm/llm-deepseek/tests/serialize.spec.ts ("Messages
// images" and the request-only image conversion case).

package llmdeepseek

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// projectedAttachments supplies only the request projection operation; any
// unexpected storage work fails (DSH `requestImageStore`).
type projectedAttachments struct {
	attachment.Unsupported
	read func(ctx context.Context, ref llm.ImageAttachmentRef, target llm.ImageRequestTarget) (llm.RequestImageAttachment, error)
}

func (p *projectedAttachments) ImageLimits() attachment.ImageAttachmentLimits {
	panic("unexpected image policy read")
}

func (p *projectedAttachments) ValidateImage(attachment.SaveImageAttachment) error {
	panic("unexpected image validation")
}

func (p *projectedAttachments) SaveImages([]attachment.SaveImageAttachment) ([]llm.ImageAttachmentRef, error) {
	panic("unexpected image batch save")
}

func (p *projectedAttachments) SaveImage(attachment.SaveImageAttachment) (llm.ImageAttachmentRef, error) {
	panic("unexpected image save")
}

func (p *projectedAttachments) ReadImage(context.Context, llm.ImageAttachmentRef) (attachment.StoredImageAttachment, error) {
	panic("unexpected original image read")
}

func (p *projectedAttachments) ReadImageRequest(ctx context.Context, ref llm.ImageAttachmentRef, target llm.ImageRequestTarget) (llm.RequestImageAttachment, error) {
	return p.read(ctx, ref, target)
}

// digestRef is `sha256:` followed by 64 copies of digit.
func digestRef(digit string) llm.ImageAttachmentRef {
	return llm.ImageAttachmentRef{AttachmentID: llm.AttachmentID("sha256:" + strings.Repeat(digit, 64)),
		MediaType: llm.ImagePNG, Bytes: 3, Width: 1, Height: 1}
}

// requestVersion is the spec's `version` fixture for one attachment.
func requestVersion(ref llm.ImageAttachmentRef, variantDigit string) llm.RequestImageAttachment {
	return llm.RequestImageAttachment{
		VariantID: llm.ImageVariantID("sha256:" + strings.Repeat(variantDigit, 64)), Attachment: ref,
		Data: []byte{1, 2, 3}, MediaType: llm.ImagePNG, Bytes: 3, Width: 1, Height: 1,
		Depth: "uchar", Space: "srgb", HasAlpha: true,
	}
}

func wireValue(t *testing.T, request WireRequest) map[string]any {
	t.Helper()
	encoded, err := request.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	var value map[string]any
	if err := json.Unmarshal(encoded, &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func TestPreservesRequestOnlyImageContent(t *testing.T) {
	ref := digestRef("e")
	version := requestVersion(ref, "f")
	content := []llm.ContentBlock{llm.TextBlock("before"), llm.ImageBlock(ref), llm.TextBlock("after")}
	input := llm.Message{Role: llm.RoleUser, Content: append([]llm.ContentBlock{}, content...)}
	durable := llm.CreateUserMessage(append([]llm.ContentBlock{}, content...), llm.MessageSource{Kind: llm.SourceUser})
	store := &projectedAttachments{read: func(context.Context, llm.ImageAttachmentRef, llm.ImageRequestTarget) (llm.RequestImageAttachment, error) {
		return version, nil
	}}
	vision := mustConnection(t, Options{"models": []any{
		map[string]any{"id": testModel, "inputModalities": []any{"text", "image"}},
	}})
	access := func(llm.ImageAttachmentRef) *llm.ImageAttachmentAccess {
		return &llm.ImageAttachmentAccess{ReadonlyPath: "/workspace/image.png"}
	}
	actualMessages, actualVersions, err := prepareImages(context.Background(), []llm.Message{input}, vision, testModel, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	expectedMessages, expectedVersions, err := prepareImages(context.Background(), []llm.Message{durable}, vision, testModel, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	actual := wireValue(t, mustSerialize(t, vision, []llm.Message{input}, actualMessages, actualVersions.versions, access))
	expected := wireValue(t, mustSerialize(t, vision, []llm.Message{durable}, expectedMessages, expectedVersions.versions, access))
	actualJSON, _ := json.Marshal(actual)
	expectedJSON, _ := json.Marshal(expected)
	if string(actualJSON) != string(expectedJSON) {
		t.Fatalf("request-only input differs: %s vs %s", actualJSON, expectedJSON)
	}
	if !actualMessages[0].IsRequestInput() {
		t.Fatal("request-only input gained an identity")
	}
	if !input.IsRequestInput() {
		t.Fatal("input was mutated")
	}
}

func mustSerialize(t *testing.T, connection *DeepSeekConnectionOptions, history, prepared []llm.Message,
	versions map[llm.AttachmentID]llm.RequestImageAttachment, access llm.ImageAttachmentAccessResolver) WireRequest {
	t.Helper()
	options := testOptions(func(o *llm.GenerateOptions) { o.Messages = history })
	request, err := Serialize(options, connection, prepared, versions, access, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return request
}

func TestDoesNotStartTheNextFilesCandidateWhenTheFirstImageReadFails(t *testing.T) {
	first := digestRef("a")
	second := digestRef("c")
	failure := context.DeadlineExceeded
	read := []llm.AttachmentID{}
	store := &projectedAttachments{read: func(_ context.Context, ref llm.ImageAttachmentRef, _ llm.ImageRequestTarget) (llm.RequestImageAttachment, error) {
		read = append(read, ref.AttachmentID)
		return llm.RequestImageAttachment{}, failure
	}}
	connection := mustConnection(t, Options{})
	history := []llm.Message{resultMsg("a", llm.ImageBlock(first), llm.ImageBlock(second))}
	_, _, err := prepareImages(context.Background(), history, connection, "deepseek-flash", store, nil)
	if err != failure {
		t.Fatalf("%v", err)
	}
	if len(read) != 1 || read[0] != first.AttachmentID {
		t.Fatalf("%v", read)
	}
}

func TestKeepsImageBytesInsideToolResultsAndDeduplicatesNormalization(t *testing.T) {
	ref := digestRef("a")
	version := requestVersion(ref, "b")
	version.HasAlpha = false
	reads := 0
	store := &projectedAttachments{read: func(context.Context, llm.ImageAttachmentRef, llm.ImageRequestTarget) (llm.RequestImageAttachment, error) {
		reads++
		return version, nil
	}}
	access := func(llm.ImageAttachmentRef) *llm.ImageAttachmentAccess {
		return &llm.ImageAttachmentAccess{ReadonlyPath: "/workspace/image.png"}
	}
	connection := mustConnection(t, Options{})
	history := []llm.Message{assistantMsg(callBlock()), resultMsg("a", llm.ImageBlock(ref), llm.ImageBlock(ref))}
	messages, versions, err := prepareImages(context.Background(), history, connection, "deepseek-flash", store, access)
	if err != nil {
		t.Fatal(err)
	}
	if reads != 1 || len(versions.versions) != 1 {
		t.Fatalf("reads=%d versions=%d", reads, len(versions.versions))
	}
	body := wireValue(t, mustSerialize(t, connection, history, messages, versions.versions, access))
	tool := body["messages"].([]any)[1].(map[string]any)["content"].([]any)[0].(map[string]any)
	if tool["type"] != "tool_result" {
		t.Fatalf("%+v", tool)
	}
	content := tool["content"].([]any)
	if len(content) != 4 {
		t.Fatalf("%+v", content)
	}
	if text := content[0].(map[string]any); text["type"] != "text" || !strings.Contains(text["text"].(string), "/workspace/image.png") {
		t.Fatalf("%+v", text)
	}
	for _, index := range []int{1, 3} {
		image := content[index].(map[string]any)
		source := image["source"].(map[string]any)
		if image["type"] != "image" || source["type"] != "base64" || source["media_type"] != "image/png" || source["data"] != "AQID" {
			t.Fatalf("%+v", image)
		}
	}
	vision := DeepSeekImageRequestPricing(connection, "deepseek-flash", access).PriceImages([]llm.ContentBlock{llm.ImageBlock(ref)})
	if len(vision) != 1 || vision[0].VisualTokens <= 0 {
		t.Fatalf("%+v", vision)
	}
	textOnly := DeepSeekImageRequestPricing(connection, testModel, access).PriceImages([]llm.ContentBlock{llm.ImageBlock(ref)})
	if len(textOnly) != 1 || textOnly[0].VisualTokens != 0 {
		t.Fatalf("%+v", textOnly)
	}
}

func TestRequiresLoggedOffloadAtExactEncodedBytes(t *testing.T) {
	ref := digestRef("a")
	version := requestVersion(ref, "b")
	version.HasAlpha = false
	access := func(llm.ImageAttachmentRef) *llm.ImageAttachmentAccess {
		return &llm.ImageAttachmentAccess{ReadonlyPath: "/workspace/image.png"}
	}
	config := mustConnection(t, Options{
		"maxInlineRequestImageBytes": 4, "inlineImageOffloadByteQuantum": 1,
		"maxImagesPerRequest": 2, "imageOffloadCountQuantum": 1,
	})
	byBytes := func(bytes int) *projectedAttachments {
		return &projectedAttachments{read: func(context.Context, llm.ImageAttachmentRef, llm.ImageRequestTarget) (llm.RequestImageAttachment, error) {
			copied := version
			copied.Bytes = bytes
			copied.Data = make([]byte, bytes)
			return copied, nil
		}}
	}
	history := []llm.Message{resultMsg("a", llm.ImageBlock(ref), llm.ImageBlock(ref))}
	messages, versions, err := prepareImages(context.Background(), history, config, "deepseek-flash", byBytes(3), access)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages[0].Content) != 2 {
		t.Fatalf("%+v", messages[0].Content)
	}
	if _, err := inlineImages(messages, versions, config); codeOf(err) != llm.ImageOffloadRequiredCode {
		t.Fatalf("%v", err)
	}
	offloaded := llm.ImageBlock(ref)
	offloaded.Offloaded = true
	retryMessages, retryVersions, err := prepareImages(context.Background(),
		[]llm.Message{resultMsg("a", offloaded, llm.ImageBlock(ref))}, config, "deepseek-flash", byBytes(3), access)
	if err != nil {
		t.Fatal(err)
	}
	inlined, err := inlineImages(retryMessages, retryVersions, config)
	if err != nil {
		t.Fatal(err)
	}
	if len(inlined[0].Content) != 2 || inlined[0].Content[0].Type != llm.BlockText || inlined[0].Content[1].Type != llm.BlockImage {
		t.Fatalf("%+v", inlined[0].Content)
	}
	if len(history[0].Content) != 2 || history[0].Content[0].Offloaded {
		t.Fatal("history was mutated")
	}
	for _, price := range DeepSeekImageRequestPricing(config, "deepseek-flash", access).PriceImages(
		[]llm.ContentBlock{llm.ImageBlock(ref), llm.ImageBlock(ref)}) {
		if price.VisualTokens <= 0 {
			t.Fatalf("%+v", price)
		}
	}
	exactMessages, exactVersions, err := prepareImages(context.Background(),
		[]llm.Message{resultMsg("a", llm.ImageBlock(ref))}, config, "deepseek-flash", byBytes(30), access)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inlineImages(exactMessages, exactVersions, config); codeOf(err) != llm.ImageOffloadRequiredCode {
		t.Fatalf("%v", err)
	}
}

func TestRejectsUnsupportedRolesAndUnavailableImageCapabilities(t *testing.T) {
	ref := digestRef("a")
	version := requestVersion(ref, "b")
	store := &projectedAttachments{read: func(context.Context, llm.ImageAttachmentRef, llm.ImageRequestTarget) (llm.RequestImageAttachment, error) {
		return version, nil
	}}
	access := func(llm.ImageAttachmentRef) *llm.ImageAttachmentAccess {
		return &llm.ImageAttachmentAccess{ReadonlyPath: "/workspace/image.png"}
	}
	textOnly := mustConnection(t, Options{})
	vision := mustConnection(t, Options{"models": []any{
		map[string]any{"id": "deepseek-flash", "inputModalities": []any{"text", "image"}},
	}})
	history := []llm.Message{resultMsg("a", llm.ImageBlock(ref))}
	for name, run := range map[string]func() error{
		"text-only model": func() error {
			_, _, err := prepareImages(context.Background(), history, textOnly, testModel, store, access)
			return err
		},
		"no attachment service": func() error {
			_, _, err := prepareImages(context.Background(), history, vision, "deepseek-flash", nil, access)
			return err
		},
		"assistant image": func() error {
			_, _, err := prepareImages(context.Background(), []llm.Message{assistantMsg(llm.ImageBlock(ref))}, vision, "deepseek-flash", store, access)
			return err
		},
	} {
		if err := run(); err == nil || codeOf(err) != "UNSUPPORTED_CONTENT" {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := mustSerializeError(vision, history, nil); err == nil || !strings.Contains(err.Error(), "image") {
		t.Fatalf("%v", err)
	}
	if _, err := mustSerializeError(vision, []llm.Message{assistantMsg(llm.ImageBlock(ref))}, nil); err == nil || !strings.Contains(err.Error(), "assistant") {
		t.Fatalf("%v", err)
	}
	if _, err := mustSerializeError(vision, []llm.Message{resultMsg("a", llm.ContentBlock{Type: "tool-result", ID: "nested"})}, nil); err == nil ||
		!strings.Contains(err.Error(), "user/tool-result content tool-result") {
		t.Fatalf("%v", err)
	}
	options := testOptions(func(o *llm.GenerateOptions) { o.Model = "deepseek-flash" })
	_, err := Serialize(options, vision, history, map[llm.AttachmentID]llm.RequestImageAttachment{ref.AttachmentID: version},
		access, nil, map[llm.AttachmentID]DeepSeekFileID{})
	if err == nil || !strings.Contains(err.Error(), "request file id is missing") {
		t.Fatalf("%v", err)
	}
}

func mustSerializeError(connection *DeepSeekConnectionOptions, history []llm.Message, access llm.ImageAttachmentAccessResolver) (WireRequest, error) {
	options := testOptions(func(o *llm.GenerateOptions) { o.Model = "deepseek-flash"; o.Messages = history })
	return Serialize(options, connection, history, nil, access, nil, nil)
}
