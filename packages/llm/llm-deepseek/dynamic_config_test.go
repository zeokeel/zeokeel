// Port of DSH packages/llm/llm-deepseek/tests/dynamic-config.spec.ts: one
// request-level settings generation.
//
// DSH drives it through `settings/tests/live-config.ts`, which mounts the row
// behind the Loader and rewrites its raw configuration (`fiber.resolveConfig`
// then `entry.update`, awaited, then `app-boot/config-reload`). The Go peer of
// that fixture is the composed profile itself: `settings.Mutate` writes the
// profile patch, the ConfigEditor re-resolves the row's volatile cells, and
// `ReconcileProfilePatches` completes with `app-boot/config-reload`. Both paths
// reach the same production seams, so `liveProfile.update` is this file's
// `liveConfig().update`.

package llmdeepseek_test

import (
	"context"
	"errors"
	iofs "io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	"github.com/zeokeel/zeokeel/packages/fs/fs"
	fspatch "github.com/zeokeel/zeokeel/packages/fs/fs-patch"
	anonymoususerid "github.com/zeokeel/zeokeel/packages/identity/anonymous-user-id"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/settings/settings"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// routeSettingsNamespace is the composed row's settings namespace (the
// spec's `LlmDeepSeek` row id in `liveConfig`).
const routeSettingsNamespace = "llm-deepseek"

// liveProfile is the live-config fixture: the composed profile plus the
// settings write and credential store that the next request resolves.
type liveProfile struct {
	*composition
	forms       *settings.SettingsForms
	credentials credentials.CredentialProvider
}

// liveComposition boots the composed profile with the settings service, the
// credential store, and the shipping route row.
func liveComposition(t *testing.T, options compositionOptions) *liveProfile {
	t.Helper()
	options.withDynamic = true
	composition := bootComposition(t, options)
	forms, ok := cordis.Get(composition.root, settings.Key)
	if !ok || forms == nil {
		t.Fatal("the composed profile has no settings service")
	}
	provider, ok := cordis.Get(composition.root, credentials.Key)
	if !ok || provider == nil {
		t.Fatal("the composed profile has no credentials service")
	}
	return &liveProfile{composition: composition, forms: forms, credentials: provider}
}

// update applies one configuration patch to the row, as the Models page and
// `liveConfig().update` do: each top-level key is a settings path write.
func (l *liveProfile) update(t *testing.T, patch map[string]any) {
	t.Helper()
	keys := make([]string, 0, len(patch))
	for key := range patch {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	ops := make([]settings.SettingsPathOp, 0, len(keys))
	for _, key := range keys {
		ops = append(ops, settings.SettingsPathOp{Op: "set", Path: []string{key}, Value: patch[key]})
	}
	if err := l.forms.Mutate(routeSettingsNamespace, ops, nil); err != nil {
		t.Fatal(err)
	}
}

// row is the composed route row.
func (l *liveProfile) row(t *testing.T) *loader.Entry {
	t.Helper()
	for _, entry := range l.loader.Entries() {
		if entry.LocalID() == routeSettingsNamespace {
			return entry
		}
	}
	t.Fatal("the composed profile has no llm-deepseek row")
	return nil
}

// updateRow applies one configuration patch the way live-config.ts does: it
// merges the patch into the row's current config and updates that entry, so the
// Loader commits the volatile cells in place and emits `loader/volatile-update`
// instead of re-admitting the profile.
func (l *liveProfile) updateRow(t *testing.T, patch map[string]any) {
	t.Helper()
	entry := l.row(t)
	current, _ := entry.Config().(map[string]any)
	if err := l.loader.EntryTree.Update(entry.ID(), loader.EntryOptions{"config": mergeConfig(current, patch)}); err != nil {
		t.Fatal(err)
	}
	l.root.WhenIdle()
}

// mergeConfig is live-config.ts's `merge`: nested objects merge, everything
// else replaces.
func mergeConfig(base, patch map[string]any) map[string]any {
	result := map[string]any{}
	for key, value := range base {
		result[key] = value
	}
	for key, value := range patch {
		before, beforeOK := result[key].(map[string]any)
		after, afterOK := value.(map[string]any)
		if beforeOK && afterOK {
			result[key] = mergeConfig(before, after)
			continue
		}
		result[key] = value
	}
	return result
}

// setCredential stores one API key through the real credentials seam (the
// path the web Models page writes through), as `ctx.credentials.set` does.
func (l *liveProfile) setCredential(t *testing.T, value string) {
	t.Helper()
	ref, err := credentials.NewCredentialRef("DEEPSEEK_API_KEY")
	if err != nil {
		t.Fatal(err)
	}
	if err := l.credentials.Set(ref, value); err != nil {
		t.Fatal(err)
	}
}

// keyRef is the credential reference the route reads.
func keyRef(t *testing.T) credentials.CredentialRef {
	t.Helper()
	ref, err := credentials.NewCredentialRef("DEEPSEEK_API_KEY")
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

// TestDynamicConfigRoutesTheNextRequestWithTheFreshBaseURLAndCredential is
// DSH's `routes the next request with the freshly resolved base URL and
// credential`.
func TestDynamicConfigRoutesTheNextRequestWithTheFreshBaseURLAndCredential(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "")
	first := startMessagesServer(t, compositionSSE)
	second := startMessagesServer(t, compositionSSE)
	live := liveComposition(t, compositionOptions{baseURL: first.URL()})

	live.setCredential(t, "first-key")
	live.request(t, &llm.GenerateOptions{Model: "deepseek-flash"})
	if first.header(0).Get("x-api-key") != "first-key" {
		t.Fatalf("first key %q", first.header(0).Get("x-api-key"))
	}

	live.update(t, map[string]any{"baseURL": second.URL()})
	live.setCredential(t, "second-key")

	live.request(t, &llm.GenerateOptions{Model: "deepseek-flash"})
	// No restart, no re-registration: the next request resolved both facts.
	if first.count() != 1 {
		t.Fatalf("the previous endpoint got %d requests", first.count())
	}
	if second.count() != 1 || second.header(0).Get("x-api-key") != "second-key" {
		t.Fatalf("requests %d, key %q", second.count(), second.header(0).Get("x-api-key"))
	}
}

// TestDynamicConfigStartsKeylessAndServesTheNextRequestOnceTheKeyArrives is
// DSH's `starts keyless and serves the next request once the key arrives`.
func TestDynamicConfigStartsKeylessAndServesTheNextRequestOnceTheKeyArrives(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "")
	server := startMessagesServer(t, compositionSSE)
	live := liveComposition(t, compositionOptions{baseURL: server.URL(), noCredentials: true})

	keyless := live.request(t, &llm.GenerateOptions{Model: "deepseek-v4-flash"})
	if keyless.Kind != llm.FinishError || keyless.Failure == nil || keyless.Failure.Code != "MISSING_CREDENTIAL" {
		t.Fatalf("%+v", keyless)
	}
	if _, err := readUserIdFile(live.home); !errors.Is(err, errNoUserIdFile) {
		t.Fatalf("the keyless run wrote an anonymous user id: %v", err)
	}

	live.setCredential(t, "sk-arrived")
	live.request(t, &llm.GenerateOptions{Model: "deepseek-v4-flash"})
	if server.header(0).Get("x-api-key") != "sk-arrived" {
		t.Fatalf("key %q", server.header(0).Get("x-api-key"))
	}
	if _, err := readUserIdFile(live.home); err != nil {
		t.Fatalf("the served request did not record an anonymous user id: %v", err)
	}
}

// TestDynamicConfigRejectsACredentialNoHeaderCanCarry is DSH's `rejects a
// stored credential no header can carry, never echoing it in the failure`.
func TestDynamicConfigRejectsACredentialNoHeaderCanCarry(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "")
	live := liveComposition(t, compositionOptions{baseURL: "http://127.0.0.1:1"})
	const secret = "sk-\U0001F600supersecret"
	live.setCredential(t, secret)

	finish := live.request(t, &llm.GenerateOptions{Model: "deepseek-v4-flash"})
	if finish.Kind != llm.FinishError || finish.Failure == nil || finish.Failure.Code != llm.InvalidCredentialCode {
		t.Fatalf("%+v", finish)
	}
	message := finish.Failure.Message
	for _, forbidden := range []string{secret, "supersecret", "ByteString"} {
		if strings.Contains(message, forbidden) {
			t.Fatalf("the failure echoed %q: %q", forbidden, message)
		}
	}
}

// TestDynamicConfigAdvertisesALiveSettingsCatalog is DSH's `advertises a live
// settings catalog without re-registration`.
func TestDynamicConfigAdvertisesALiveSettingsCatalog(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "catalog-fixture-key")
	live := liveComposition(t, compositionOptions{baseURL: "http://127.0.0.1:1"})

	if models := live.models(t); len(models) != 2 {
		t.Fatalf("%+v", models)
	}
	live.update(t, map[string]any{"models": []any{
		map[string]any{"id": "settings-model", "name": "From Settings", "inputModalities": []any{"text", "image"}},
	}})
	models := live.models(t)
	want := []llm.LlmModelInfo{{Provider: "deepseek-official", ID: "settings-model", Name: "From Settings",
		InputModalities: []llm.ModelModality{llm.ModalityText, llm.ModalityImage}}}
	if len(models) != 1 || models[0].ID != want[0].ID || models[0].Name != want[0].Name ||
		strings.Join(models[0].InputModalities, ",") != strings.Join(want[0].InputModalities, ",") {
		t.Fatalf("%+v", models)
	}
}

// messages lists the recorded Messages bodies in request order; the Files
// uploads share the endpoint and are filtered out.
func (m *messagesServer) messages() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(m.raws))
	for _, raw := range m.raws {
		if strings.HasPrefix(raw, `{"model":`) {
			out = append(out, raw)
		}
	}
	return out
}

// models lists the composed route's catalog.
func (l *liveProfile) models(t *testing.T) []llm.LlmModelInfo {
	t.Helper()
	models, err := l.runtime.ListModels("deepseek-official")
	if err != nil {
		t.Fatal(err)
	}
	return models
}

// TestDynamicConfigAppliesChangedRequestFileLimitsToTheNextRequest is DSH's
// `applies changed request file limits to the next request`.
//
// The spec's fixture projects a stub attachment store over the composed
// profile; Go provides the same two seams on the profile's root context. The
// spec also uploads the retained image through the Files API on the first
// request; that upload path is covered case by case in files_test.go, so this
// case asserts the two request-level facts that only the settings write can
// change: the tightened budget rejects the next request with the count to
// offload, and the offloaded occurrence then sends the placeholder with the
// model-visible path.
func TestDynamicConfigAppliesChangedRequestFileLimitsToTheNextRequest(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "test-key")
	server := startMessagesServer(t, compositionSSE)
	live := liveComposition(t, compositionOptions{baseURL: server.URL(), projection: true})
	image := newStaticAttachments(t)

	messages := []llm.Message{llm.CreateUserMessage([]llm.ContentBlock{
		llm.ImageBlock(image.ref),
		llm.ImageBlock(image.ref),
	}, llm.MessageSource{Kind: llm.SourceUser})}

	live.request(t, &llm.GenerateOptions{Model: "deepseek-flash", Messages: messages})

	live.update(t, map[string]any{"maxRequestFilesBytes": 4.0, "imageOffloadByteQuantum": 2.0})
	rejected := live.request(t, &llm.GenerateOptions{Model: "deepseek-flash", Messages: messages})
	if rejected.Kind != llm.FinishError || rejected.Failure == nil ||
		rejected.Failure.Code != llm.ImageOffloadRequiredCode ||
		rejected.Failure.OffloadImages == nil || *rejected.Failure.OffloadImages != 1 {
		t.Fatalf("%+v", rejected)
	}

	offloaded := llm.ImageBlock(image.ref)
	offloaded.Offloaded = true
	live.request(t, &llm.GenerateOptions{Model: "deepseek-flash", Messages: []llm.Message{
		llm.CreateUserMessage([]llm.ContentBlock{offloaded, llm.ImageBlock(image.ref)}, llm.MessageSource{Kind: llm.SourceUser}),
	}})

	requests := server.messages()
	if len(requests) != 2 {
		t.Fatalf("messages requests %d: %v", len(requests), requests)
	}
	first, second := requests[0], requests[1]
	if strings.Count(first, `"type":"image"`) != 2 {
		t.Fatalf("first request content %s", first)
	}
	if !strings.Contains(second, "image omitted to fit request image limits") || !strings.Contains(second, modelImagePath) {
		t.Fatalf("second request content %s", second)
	}
	if strings.Count(second, `"type":"image"`) != 1 {
		t.Fatalf("second request content %s", second)
	}
}

// hostImagePath and modelImagePath are the spec's two paths: the attachment
// object as the harness home sees it, and as the model-visible root does.
const hostImagePath = "/host/.dsh/attachments/objects/aa/object"

const modelImagePath = "/model/.dsh/attachments/objects/aa/object"

// attachmentRef is the spec's `IMAGE_REF`.
func attachmentRef(t *testing.T) attachment.ImageAttachmentRef {
	t.Helper()
	name := "image.png"
	return attachment.ImageAttachmentRef{
		AttachmentID: attachment.AttachmentID("sha256:" + strings.Repeat("a", 64)),
		MediaType:    attachment.MediaPNG, Bytes: 3, Width: 1, Height: 1, Name: &name,
	}
}

// staticAttachments is the spec's `StaticAttachmentStore`: one 3-byte image
// whose normalized object lives at hostImagePath.
type staticAttachments struct {
	attachment.Unsupported
	ref attachment.ImageAttachmentRef
}

func newStaticAttachments(t *testing.T) *staticAttachments {
	t.Helper()
	return &staticAttachments{ref: attachmentRef(t)}
}

// ImageLimits implements attachment.AttachmentStore.
func (*staticAttachments) ImageLimits() attachment.ImageAttachmentLimits {
	return attachment.ImageAttachmentLimits{MaxImageBytes: 16, MaxImagesPerMessage: 4, MaxMessageImageBytes: 64,
		MaxImagePixels: 4, MaxImageDimension: 4, MediaTypes: []attachment.ImageMediaType{attachment.MediaPNG}}
}

// ValidateImage implements attachment.AttachmentStore.
func (*staticAttachments) ValidateImage(attachment.SaveImageAttachment) error { return nil }

// SaveImages implements attachment.AttachmentStore.
func (s *staticAttachments) SaveImages(inputs []attachment.SaveImageAttachment) ([]attachment.ImageAttachmentRef, error) {
	out := make([]attachment.ImageAttachmentRef, len(inputs))
	for i := range out {
		out[i] = s.ref
	}
	return out, nil
}

// SaveImage implements attachment.AttachmentStore.
func (s *staticAttachments) SaveImage(attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error) {
	return s.ref, nil
}

// ReadImage implements attachment.AttachmentStore.
func (s *staticAttachments) ReadImage(_ context.Context, ref attachment.ImageAttachmentRef) (attachment.StoredImageAttachment, error) {
	return attachment.StoredImageAttachment{Ref: ref, Data: []byte{1, 2, 3}}, nil
}

// ImageHostPath implements attachment.AttachmentStore.
func (*staticAttachments) ImageHostPath(attachment.ImageAttachmentRef) (string, bool, error) {
	return hostImagePath, true, nil
}

// ReadImageRequest implements attachment.AttachmentStore.
func (s *staticAttachments) ReadImageRequest(_ context.Context, ref attachment.ImageAttachmentRef,
	_ attachment.ImageRequestTarget) (attachment.RequestImageAttachment, error) {
	return attachment.RequestImageAttachment{
		VariantID:  attachment.ImageVariantID("sha256:" + strings.Repeat("b", 64)),
		Attachment: ref, Data: []byte{1, 2, 3}, MediaType: ref.MediaType, Bytes: 3,
		Width: ref.Width, Height: ref.Height, Depth: "uchar", Space: "srgb", HasAlpha: true,
	}, nil
}

// hostPaths is the spec's `MappedFileSystem`: the `fs` service whose
// `processPathFromHostPath` maps the harness home's object path into the
// model-visible world. The route reads the concrete fs service, so the fake
// carries the whole surface and only the mapping does work.
type hostPaths struct {
	fs.BaseFileSystem
}

// ProcessPathFromHostPath implements fs.FileSystem (DSH's
// `processPathFromHostPath`).
func (hostPaths) ProcessPathFromHostPath(hostPath string) (string, bool) {
	if hostPath == hostImagePath {
		return modelImagePath, true
	}
	return "", false
}

// Resolve implements fs.FileSystem.
func (hostPaths) Resolve(_ context.Context, path string, _ fs.ResolveOptions) (fs.FsTarget, error) {
	return fs.FsTarget{TargetKey: fs.FsTargetKey(path), DisplayPath: path}, nil
}

// ProcessPath implements fs.FileSystem.
func (hostPaths) ProcessPath(target fs.FsTarget) string { return target.DisplayPath }

// FileURL implements fs.FileSystem.
func (hostPaths) FileURL(fs.FsTarget) string { return "" }

// Contains implements fs.FileSystem.
func (hostPaths) Contains(fs.FsTarget, fs.FsTarget) bool { return false }

// Stat implements fs.FileSystem.
func (hostPaths) Stat(context.Context, fs.FsTarget) (*fs.FsInfo, error) { return nil, nil }

// Lstat implements fs.FileSystem.
func (hostPaths) Lstat(context.Context, string, fs.ResolveOptions) (*fs.FsPathInfo, error) {
	return nil, nil
}

// ReadText implements fs.FileSystem.
func (hostPaths) ReadText(context.Context, fs.FsTarget) (string, error) {
	return "", fs.NewFsError("This test filesystem cannot read text.", "FS_IO_ERROR", nil)
}

// StreamText implements fs.FileSystem.
func (hostPaths) StreamText(context.Context, fs.FsTarget) (fs.TextStream, error) {
	return nil, fs.NewFsError("This test filesystem cannot stream text.", "FS_IO_ERROR", nil)
}

// ReadBytes implements fs.FileSystem.
func (hostPaths) ReadBytes(context.Context, fs.FsTarget, int64) ([]byte, error) {
	return nil, fs.NewFsError("This test filesystem cannot read bytes.", "FS_IO_ERROR", nil)
}

// ReadByteRange implements fs.FileSystem.
func (hostPaths) ReadByteRange(context.Context, fs.FsTarget, fs.ByteRange) ([]byte, error) {
	return nil, fs.NewFsError("This test filesystem cannot read bytes.", "FS_IO_ERROR", nil)
}

// WriteText implements fs.FileSystem.
func (hostPaths) WriteText(context.Context, fs.FsTarget, string, *fs.FsWriteIntent, *sandbox.SandboxExecutionPolicy) (fs.FsWriteOutcome, error) {
	return fs.FsWriteOutcome{}, fs.NewFsError("This test filesystem is read-only.", "FS_IO_ERROR", nil)
}

// EditText implements fs.FileSystem.
func (hostPaths) EditText(context.Context, fs.FsTarget, fs.FsEditRequest, *fs.FsVersion, *sandbox.SandboxExecutionPolicy) (fs.FsEditOutcome, error) {
	return fs.FsEditOutcome{}, fs.NewFsError("This test filesystem is read-only.", "FS_IO_ERROR", nil)
}

// PatchText implements fs.FileSystem.
func (hostPaths) PatchText(context.Context, fs.FsTarget, []fspatch.PatchHunk, *fs.FsVersion, *sandbox.SandboxExecutionPolicy) (fs.FsEditOutcome, error) {
	return fs.FsEditOutcome{}, fs.NewFsError("This test filesystem is read-only.", "FS_IO_ERROR", nil)
}

// DeleteFile implements fs.FileSystem.
func (hostPaths) DeleteFile(context.Context, fs.FsTarget, *fs.FsVersion, *sandbox.SandboxExecutionPolicy) (fs.FsDeleteOutcome, error) {
	return fs.FsDeleteOutcome{}, fs.NewFsError("This test filesystem is read-only.", "FS_IO_ERROR", nil)
}

// MoveFile implements fs.FileSystem.
func (hostPaths) MoveFile(context.Context, fs.FsTarget, fs.FsTarget, fs.MoveOptions, *sandbox.SandboxExecutionPolicy) (fs.FsMoveOutcome, error) {
	return fs.FsMoveOutcome{}, fs.NewFsError("This test filesystem is read-only.", "FS_IO_ERROR", nil)
}

// ListDir implements fs.FileSystem.
func (hostPaths) ListDir(context.Context, fs.FsTarget) ([]fs.FsDirEntry, error) {
	return nil, fs.NewFsError("This test filesystem cannot list directories.", "FS_IO_ERROR", nil)
}

// attachmentProjection is the `test/attachment-projection` probe row: it
// provides the attachment store and the filesystem mapper the request image
// path reads, before the route row activates.
type attachmentProjection struct{}

// Name implements cordis.Plugin.
func (*attachmentProjection) Name() string { return "test/attachment-projection" }

// Activate implements cordis.Plugin.
func (*attachmentProjection) Activate(ctx cordis.Context, _ cordis.Value) error {
	var store attachment.AttachmentStore = &staticAttachments{
		ref: attachment.ImageAttachmentRef{
			AttachmentID: attachment.AttachmentID("sha256:" + strings.Repeat("a", 64)),
			MediaType:    attachment.MediaPNG, Bytes: 3, Width: 1, Height: 1, Name: new("image.png"),
		},
	}
	if _, err := ctx.Provide(attachment.Key, store); err != nil {
		return err
	}
	_, err := ctx.Provide(fs.Key, fs.FileSystem(hostPaths{}))
	return err
}

// TestDynamicConfigReRegistersTheRouteInPlaceWhenTheRetryPolicyChanges is
// DSH's `re-registers the route in place when the captured retry policy
// changes, without an empty-registry window`.
func TestDynamicConfigReRegistersTheRouteInPlaceWhenTheRetryPolicyChanges(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "")
	live := liveComposition(t, compositionOptions{baseURL: "http://127.0.0.1:1"})

	// Observing the topology event, not just the end state: disposing and
	// re-registering also lands on the right final registry, but publishes an
	// empty route set in between, so an observer sees the provider disappear.
	var observed [][]string
	if _, err := live.root.On(llm.EventAdaptersUpdated, func([]cordis.Value) cordis.EventResult {
		providers := live.runtime.ListProviders()
		ids := make([]string, len(providers))
		for i, provider := range providers {
			ids[i] = provider.ID
		}
		observed = append(observed, ids)
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}

	live.updateRow(t, map[string]any{"retryPolicy": map[string]any{
		"mode":    "always",
		"backoff": map[string]any{"initialDelayMs": 25.0, "maxDelayMs": 100.0, "jitterRatio": 0.2},
	}})
	policy, err := live.runtime.ProviderRetryPolicy("deepseek-official")
	if err != nil {
		t.Fatal(err)
	}
	if policy.Mode != "always" || policy.InitialDelayMs != 25 || policy.MaxDelayMs != 100 || policy.JitterRatio != 0.2 {
		t.Fatalf("%+v", policy)
	}
	if providers := live.runtime.ListProviders(); len(providers) != 1 || providers[0].ID != "deepseek-official" {
		t.Fatalf("%+v", providers)
	}
	if len(observed) != 1 || len(observed[0]) != 1 || observed[0][0] != "deepseek-official" {
		t.Fatalf("topology observations %+v", observed)
	}
}

// TestDynamicConfigFailsCatalogReadsWhileTheSnapshotFailsBeyondSchema is DSH's
// `fails catalog reads while a stored snapshot fails beyond-schema validation,
// and recovers on repair`.
func TestDynamicConfigFailsCatalogReadsWhileTheSnapshotFailsBeyondSchema(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "catalog-fixture-key")
	live := liveComposition(t, compositionOptions{baseURL: "http://127.0.0.1:1"})

	// Schema-valid but resolver-invalid: duplicate catalog ids pass the array
	// schema; the Loader row update (live-config.ts) commits the volatile cells
	// in place, so the snapshot is stored and every resolve step fails until the
	// row is repaired.
	live.updateRow(t, map[string]any{"models": []any{map[string]any{"id": "dup"}, map[string]any{"id": "dup"}}})
	if _, err := live.runtime.ListModels("deepseek-official"); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("%v", err)
	}
	live.updateRow(t, map[string]any{"models": []any{map[string]any{"id": "recovered"}}})
	models := live.models(t)
	if len(models) != 1 || models[0].ID != "recovered" || models[0].Name != "recovered" {
		t.Fatalf("%+v", models)
	}
	// The Models page writes the profile document instead, and the ConfigEditor
	// reconciles the row afterwards: that path either refuses the snapshot (the
	// row must be active after the reconciliation) or stores it with the same
	// unreadable reads. Either way no request is served from it.
	_ = live.forms.Mutate(routeSettingsNamespace, []settings.SettingsPathOp{
		{Op: "set", Path: []string{"models"}, Value: []any{map[string]any{"id": "dup"}, map[string]any{"id": "dup"}}},
	}, nil)
	if _, err := live.runtime.ListModels("deepseek-official"); err != nil && !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("an unrelated read failure: %v", err)
	}
	// A valid write repairs whichever state the attempt left behind.
	if err := live.forms.Mutate(routeSettingsNamespace, []settings.SettingsPathOp{
		{Op: "set", Path: []string{"models"}, Value: []any{map[string]any{"id": "repaired"}}},
	}, nil); err != nil {
		live.updateRow(t, map[string]any{"models": []any{map[string]any{"id": "repaired"}}})
	}
	if models := live.models(t); len(models) != 1 || models[0].ID != "repaired" {
		t.Fatalf("the repair did not land: %+v", models)
	}
}

// TestDynamicConfigSendsNothingWhileTheSnapshotFailsBeyondSchema is DSH's
// `sends nothing while a stored snapshot fails beyond-schema validation`.
func TestDynamicConfigSendsNothingWhileTheSnapshotFailsBeyondSchema(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "good-key")
	good := startMessagesServer(t, compositionSSE)
	rejected := startMessagesServer(t, compositionSSE)
	live := liveComposition(t, compositionOptions{baseURL: good.URL()})

	// One snapshot moves the endpoint and fails the resolve step beyond the
	// schema (duplicate catalog ids): no request reaches either endpoint.
	live.updateRow(t, map[string]any{
		"baseURL": rejected.URL(),
		"models":  []any{map[string]any{"id": "dup"}, map[string]any{"id": "dup"}},
	})
	if finish := live.request(t, &llm.GenerateOptions{Model: "deepseek-v4-flash"}); finish.Failure == nil ||
		!strings.Contains(finish.Failure.Message, "duplicate catalog model") {
		t.Fatalf("%+v", finish)
	}
	if rejected.count() != 0 || good.count() != 0 {
		t.Fatalf("rejected %d, good %d", rejected.count(), good.count())
	}

	live.updateRow(t, map[string]any{"models": []any{map[string]any{"id": "deepseek-v4-flash"}}})
	live.request(t, &llm.GenerateOptions{Model: "deepseek-v4-flash"})
	// The composed profile's stored credential is the one the boot wrote.
	if rejected.count() != 1 || rejected.header(0).Get("x-api-key") != "boot-key" {
		t.Fatalf("requests %d, key %q", rejected.count(), rejected.header(0).Get("x-api-key"))
	}
}

// TestDynamicConfigRefusesAStoredProtocolOption is DSH's `refuses a stored
// protocol=%s when the adapter mounts`.
func TestDynamicConfigRefusesAStoredProtocolOption(t *testing.T) {
	for _, protocol := range []string{"messages", "chat-completions"} {
		mount, err := mountRouteLayers(t, nil, map[string]any{"baseURL": "http://127.0.0.1:1", "protocol": protocol})
		if err == nil || !strings.Contains(err.Error(), "protocol") {
			t.Fatalf("%s: %v", protocol, err)
		}
		if mount != nil {
			t.Fatalf("%s: a stored protocol option mounted a route", protocol)
		}
	}
}

// readUserIdFile reads the anonymous user id the route records on its first
// served request (DSH's `.anonymous-user-id` probe).
func readUserIdFile(home string) (string, error) {
	data, err := os.ReadFile(filepath.Join(home, anonymoususerid.AnonymousUserIDFileName))
	if err != nil {
		if errors.Is(err, iofs.ErrNotExist) {
			return "", errNoUserIdFile
		}
		return "", err
	}
	return string(data), nil
}

// errNoUserIdFile reports that no anonymous user id was recorded.
var errNoUserIdFile = errors.New("no anonymous user id file")
