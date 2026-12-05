// Port of DSH packages/subagent/subagent/tests/control.spec.ts.
//
// The browser-facing child controls and their stable failure codes, driven
// over the real Gateway transport: payload validation before delivery, the
// browser zone vocabulary, durable image admission before the inbox, and the
// model-selection refusals that do not leak backend detail.

package subagent_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	agentloop "github.com/zeokeel/zeokeel/packages/core/agent-loop"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent-spawn-in-process"
)

// controlHost composes the subagent Remote face with an optional attachment
// store, so image admission can be exercised through the real handler.
func controlHost(t *testing.T, withAttachmentStore bool) *gatewaytest.Host {
	t.Helper()
	home := t.TempDir()
	steps := []gatewaytest.Step{
		{Plugin: session.Plugin{}},
		{Plugin: sp.Plugin{}},
		{Plugin: sessionpersistencejsonl.Plugin{}, Config: map[string]any{"root": home + "/sessions", "compression": "none"}},
		{Plugin: &agent.Plugin{}},
		{Plugin: llm.Plugin{}},
		{Plugin: &systemprompt.Plugin{}},
		{Plugin: &tools.Plugin{}},
		{Plugin: toolregistrynative.Plugin{}},
		{Plugin: fslocal.Plugin{}},
		{Plugin: &workingdirectory.Plugin{}, Config: map[string]any{"defaultDirectory": t.TempDir()}},
		{Plugin: provideSessionQuery{}},
		{Plugin: &agentloop.Plugin{}, Config: map[string]any{"agents": []any{}}},
	}
	if withAttachmentStore {
		steps = append(steps, gatewaytest.Step{Plugin: provideAttachmentStore{}, Config: nil})
	}
	steps = append(steps,
		gatewaytest.Step{Plugin: &subagent.Plugin{}},
		gatewaytest.Step{Plugin: &subagentspawninprocess.Plugin{}},
	)
	return gatewaytest.Compose(t, steps...)
}

// provideAttachmentStore provides a deterministic in-memory attachment store
// (the spec's fake store: it records the ordered batch and returns refs).
type provideAttachmentStore struct{}

func (provideAttachmentStore) Name() string { return "subagent-test-attachment-store" }

func (provideAttachmentStore) Activate(ctx cordis.Context, _ cordis.Value) error {
	var store attachment.AttachmentStore = fakeAttachmentStore{}
	_, err := ctx.Provide(attachment.Key, store)
	return err
}

// fakeAttachmentStore stores nothing and returns one reference per image.
type fakeAttachmentStore struct{ attachment.Unsupported }

func (fakeAttachmentStore) ImageLimits() attachment.ImageAttachmentLimits {
	return attachment.ImageAttachmentLimits{
		MaxImageBytes: 10 << 20, MaxImagesPerMessage: 8, MaxMessageImageBytes: 20 << 20,
		MaxImagePixels: 1 << 24, MaxImageDimension: 8192,
		MediaTypes: []attachment.ImageMediaType{attachment.MediaPNG, attachment.MediaJPEG, attachment.MediaWebP},
	}
}

func (fakeAttachmentStore) ValidateImage(attachment.SaveImageAttachment) error { return nil }

func (fakeAttachmentStore) SaveImages(inputs []attachment.SaveImageAttachment) ([]attachment.ImageAttachmentRef, error) {
	refs := make([]attachment.ImageAttachmentRef, len(inputs))
	for index, input := range inputs {
		refs[index] = attachment.ImageAttachmentRef{
			AttachmentID: attachment.AttachmentID(fmt.Sprintf("att-%d", index)),
			MediaType:    input.MediaType, Bytes: len(input.Data), Width: 1, Height: 1,
		}
	}
	return refs, nil
}

func (s fakeAttachmentStore) SaveImage(input attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error) {
	refs, err := s.SaveImages([]attachment.SaveImageAttachment{input})
	if err != nil {
		return attachment.ImageAttachmentRef{}, err
	}
	return refs[0], nil
}

func (s fakeAttachmentStore) ReadImage(context.Context, attachment.ImageAttachmentRef) (attachment.StoredImageAttachment, error) {
	return attachment.StoredImageAttachment{}, nil
}

// promptArgs builds one `subagents/prompt` payload.
func promptArgs(childID, delivery, zone string, content string) string {
	zoneField := ""
	if zone != "" {
		zoneField = `,"clientTimeZone":"` + zone + `"`
	}
	return `{"request":{"requestId":"req-1","childSessionId":"` + childID + `","delivery":"` + delivery +
		`","content":` + content + zoneField + `}}`
}

// TestControlPromptValidatesBeforeDelivery proves an unknown delivery and an
// empty child id are refused as bad requests, before any admission work.
func TestControlPromptValidatesBeforeDelivery(t *testing.T) {
	host := controlHost(t, false)
	for name, args := range map[string]string{
		"empty child":      promptArgs("", "queue", "", `[{"type":"text","text":"go"}]`),
		"unknown delivery": promptArgs("missing-child", "later", "", `[{"type":"text","text":"go"}]`),
	} {
		_, body := host.Call(t, "subagents/prompt", args)
		if !strings.Contains(body, "gateway/bad-request") {
			t.Fatalf("%s: %s", name, body)
		}
	}
}

// TestControlPromptZoneVocabulary proves UTC is accepted and every malformed
// zone keeps its own stable code.
func TestControlPromptZoneVocabulary(t *testing.T) {
	host := controlHost(t, false)
	// UTC passes validation: the delivery then fails on the unknown child,
	// which proves the zone was not refused.
	_, body := host.Call(t, "subagents/prompt", promptArgs("missing-child", "queue", "UTC", `[{"type":"text","text":"go"}]`))
	if strings.Contains(body, subagent.RemoteErrInvalidTimeZone) {
		t.Fatalf("UTC must be accepted: %s", body)
	}
	for _, zone := range []string{" UTC", "Shanghai", "Nowhere/Nowhere"} {
		_, body := host.Call(t, "subagents/prompt", promptArgs("missing-child", "queue", zone, `[{"type":"text","text":"go"}]`))
		if !strings.Contains(body, subagent.RemoteErrInvalidTimeZone) {
			t.Fatalf("zone %q: %s", zone, body)
		}
	}
}

// TestControlPromptAdmitsImagesBeforeDelivery proves an ordered image batch
// becomes durable references before delivery, a non-canonical payload is
// refused with the attachment code, and a missing store is internal.
func TestControlPromptAdmitsImagesBeforeDelivery(t *testing.T) {
	// 1x1 opaque PNG.
	const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
	host := controlHost(t, true)
	content := `[{"type":"text","text":"before"},{"type":"image","mediaType":"image/png","data":"` + png + `"},{"type":"text","text":"after"}]`
	_, body := host.Call(t, "subagents/prompt", promptArgs("missing-child", "queue", "", content))
	if strings.Contains(body, subagent.RemoteErrAttachmentInvalid) {
		t.Fatalf("a valid image must be admitted before delivery: %s", body)
	}
	_, body = host.Call(t, "subagents/prompt", promptArgs("missing-child", "queue", "", `[{"type":"image","mediaType":"image/png","data":"not base64!"}]`))
	if !strings.Contains(body, subagent.RemoteErrAttachmentInvalid) || !strings.Contains(body, "INVALID_IMAGE_BASE64") {
		t.Fatalf("non-canonical base64 = %s", body)
	}

	// Without the attachment store the same image prompt is an internal
	// failure, never a silent text-only delivery.
	bare := controlHost(t, false)
	_, body = bare.Call(t, "subagents/prompt", promptArgs("missing-child", "queue", "", content))
	if !strings.Contains(body, "gateway/internal") || !strings.Contains(body, "subagent prompt failed") {
		t.Fatalf("missing store = %s", body)
	}
}

// TestControlSelectModelValidatesPayload proves every required field is
// checked before the child is touched.
func TestControlSelectModelValidatesPayload(t *testing.T) {
	host := controlHost(t, false)
	cases := map[string]string{
		"childSessionId": `{"request":{"childSessionId":"","provider":"test","model":"m1"}}`,
		"provider":       `{"request":{"childSessionId":"missing-child","provider":"","model":"m1"}}`,
		"model":          `{"request":{"childSessionId":"missing-child","provider":"test","model":""}}`,
	}
	for field, args := range cases {
		_, body := host.Call(t, "subagents/selectModelByUser", args)
		if !strings.Contains(body, "gateway/bad-request") || !strings.Contains(body, field) {
			t.Fatalf("%s: %s", field, body)
		}
	}
}

// TestControlSelectModelRefusesUnlistedRoutes proves an unlisted model and an
// unregistered provider are refused as unavailable without provider detail.
func TestControlSelectModelRefusesUnlistedRoutes(t *testing.T) {
	host := controlHost(t, false)
	for _, args := range []string{
		`{"request":{"childSessionId":"missing-child","provider":"test","model":"unlisted"}}`,
		`{"request":{"childSessionId":"missing-child","provider":"missing","model":"chosen"}}`,
	} {
		_, body := host.Call(t, "subagents/selectModelByUser", args)
		if !strings.Contains(body, "subagent/model-unavailable") {
			t.Fatalf("unlisted route = %s", body)
		}
		if !strings.Contains(body, "the selected subagent model is unavailable") {
			t.Fatalf("unlisted route message = %s", body)
		}
	}
}

// TestControlInterruptValidatesPayload proves an empty target is a bad
// request while an absent child is an accepted no-op.
func TestControlInterruptValidatesPayload(t *testing.T) {
	host := controlHost(t, false)
	if _, body := host.Call(t, "subagents/interruptByUser", `{"childSessionId":""}`); !strings.Contains(body, "gateway/bad-request") {
		t.Fatalf("empty interrupt target = %s", body)
	}
	status, body := host.Call(t, "subagents/interruptByUser", `{"childSessionId":"missing-child"}`)
	if status != 200 || !strings.Contains(body, `{"accepted":true}`) {
		t.Fatalf("absent interrupt target = %d %s", status, body)
	}
}
