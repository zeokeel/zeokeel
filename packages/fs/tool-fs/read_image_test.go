// Port of DSH packages/fs/tool-fs/tests/read-image.spec.ts over the real
// local filesystem and the real local attachment store, with a fake exact-route
// LLM adapter and a stubbed attachment store for the failure arms.

package toolfs

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"iter"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment-local"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	fsobservationpolicy "github.com/zeokeel/zeokeel/packages/fs/fs-observation-policy"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// PNG1x1 is a 1x1 red PNG (valid signature, IHDR, IDAT).
var PNG1x1 = mustBase64("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGP4z8AAAAMBAQDJ/pLvAAAAAElFTkSuQmCC")

// GIF1x1 is a 1x1 red GIF (GIF89a).
var GIF1x1 = mustBase64("R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7")

func mustBase64(text string) []byte {
	data, err := base64.StdEncoding.DecodeString(text)
	if err != nil {
		panic(err)
	}
	return data
}

// routeAdapter is the exact-route fake adapter: it declares input modalities
// per model id and never streams.
type routeAdapter struct {
	modalities map[string][]llm.ModelModality
}

func (a *routeAdapter) Stream(*llm.GenerateOptions) llm.ChunkStream {
	return iter.Seq2[llm.StreamChunk, error](func(yield func(llm.StreamChunk, error) bool) {
		yield(llm.StreamChunk{}, errors.New("read_image tests never stream"))
	})
}

func (a *routeAdapter) ResolveModel(_ context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	info := llm.LlmResolvedModelInfo{LlmModelInfo: llm.LlmModelInfo{Provider: provider, ID: model, Name: model}}
	if modalities, ok := a.modalities[model]; ok {
		info.InputModalities = slices.Clone(modalities)
	}
	return info, nil
}

// localProvider mounts the real local filesystem and provides it as ctx.fs.
type localProvider struct{ root string }

func (localProvider) Name() string { return "test-fs-local" }

func (p localProvider) Activate(ctx cordis.Context, _ cordis.Value) error {
	config, err := schemastery.Parse[fslocal.Config](fslocal.ConfigSchema, map[string]any{"cwd": p.root})
	if err != nil {
		return err
	}
	inner, err := fslocal.NewLocalFileSystem(ctx, config)
	if err != nil {
		return err
	}
	_, err = ctx.Provide(dshfs.Key, dshfs.FileSystem(inner))
	return err
}

// wrappingStore overrides the attachment limits and/or the save result of a
// real store (DSH's spec monkey-patches the store).
type wrappingStore struct {
	attachment.AttachmentStore
	limits attachment.ImageAttachmentLimits
	save   func(attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error)
}

func (s *wrappingStore) ImageLimits() attachment.ImageAttachmentLimits { return s.limits }

func (s *wrappingStore) SaveImage(input attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error) {
	if s.save != nil {
		return s.save(input)
	}
	return s.AttachmentStore.SaveImage(input)
}

type storeProvider struct{ store attachment.AttachmentStore }

func (storeProvider) Name() string { return "test-attachments" }

func (p storeProvider) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(attachment.Key, p.store)
	return err
}

// imageEnv is a composition with the real local filesystem, the real local
// attachment store, and the fake routed LLM catalog.
type imageEnv struct {
	*env
	workspace string
	store     *attachmentlocal.LocalAttachmentStore
	wrapped   *wrappingStore
	runtime   *llm.LlmRuntime
}

func setupImages(t *testing.T) *imageEnv {
	t.Helper()
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	r := &imageEnv{workspace: workspace}
	e := base(t, nil)
	r.env = e
	mount(t, e.root, localProvider{root: workspace}, nil)
	mount(t, e.root, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": workspace})
	mount(t, e.root, &fsobservationpolicy.Plugin{}, nil)
	store, err := attachmentlocal.NewLocalAttachmentStore(attachmentlocal.Config{DshHome: home})
	if err != nil {
		t.Fatal(err)
	}
	r.store = store
	r.wrapped = &wrappingStore{AttachmentStore: store, limits: store.ImageLimits()}
	mount(t, e.root, storeProvider{r.wrapped}, nil)
	runtime := llm.NewLlmRuntime(e.root)
	if _, err := e.root.Provide(llm.Key, runtime); err != nil {
		t.Fatal(err)
	}
	adapter := &routeAdapter{modalities: map[string][]llm.ModelModality{
		"vision-model":    {llm.ModalityText, llm.ModalityImage},
		"text-model":      {llm.ModalityText},
		"legacy-model":    nil,
		"per-axis-model":  {llm.ModalityText, llm.ModalityImage},
		"header-model":    {llm.ModalityText, llm.ModalityImage},
		"rejected-model":  {llm.ModalityText, llm.ModalityImage},
		"no-route-model2": {llm.ModalityText, llm.ModalityImage},
	}}
	if _, err := runtime.RegisterAdapter(e.root, []string{"visual"}, adapter); err != nil {
		t.Fatal(err)
	}
	r.runtime = runtime
	e.toolfs(map[string]any{})
	return r
}

// routedAgent is a stub agent whose Session routes through the request header.
func (r *imageEnv) routedAgent(t *testing.T, provider, model string) *agenttest.Stub {
	t.Helper()
	stub := r.agent(r.workspace)
	if model == "" {
		return stub
	}
	header := session.RequestHeaderData{
		Header: session.EpochHeader{
			Config: llm.LlmCallConfig{Provider: provider, Model: model},
			Tools:  []llm.ToolSchema{{Name: "read", Description: "Read a UTF-8 text file.", Parameters: []byte(`{"type":"object"}`)}},
		},
		Reason: session.HeaderInitial,
	}
	if _, err := stub.Session().Append(session.EventRequestHeader, header, nil); err != nil {
		t.Fatal(err)
	}
	return stub
}

// optionAgent is a stub agent with no request header that falls back to its
// own agent options (DSH `agent.options.provider/model`).
func (r *imageEnv) optionAgent(provider, model string) *agenttest.Stub {
	stub := r.agent(r.workspace)
	stub.Options().Provider = provider
	stub.Options().Model = model
	return stub
}

func (r *imageEnv) write(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(r.workspace, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// observed subscribes to `fs/observed` and returns a reader for what it saw.
func (r *imageEnv) observed(t *testing.T) func() []observed {
	t.Helper()
	var mu sync.Mutex
	var recorded []observed
	if _, err := dshfs.OnObserved(r.root, func(target dshfs.FsTarget, observation dshfs.FsObservation, _ any) {
		mu.Lock()
		recorded = append(recorded, observed{target.DisplayPath, observation})
		mu.Unlock()
	}); err != nil {
		t.Fatal(err)
	}
	return func() []observed {
		mu.Lock()
		defer mu.Unlock()
		return append([]observed(nil), recorded...)
	}
}

func decodeImageValue(t *testing.T, result tools.ToolExecutionResult) ImageReadValue {
	t.Helper()
	var value ImageReadValue
	if err := json.Unmarshal(result.Value, &value); err != nil {
		t.Fatalf("%s: %v", result.Value, err)
	}
	return value
}

func TestSniffImageMediaType(t *testing.T) {
	cases := []struct {
		name string
		data []byte
		want attachment.ImageMediaType
	}{
		{"png", PNG1x1, attachment.MediaPNG},
		{"jpeg", []byte("\xff\xd8\xff\xe0rest"), attachment.MediaJPEG},
		{"gif87a", []byte("GIF87a...."), attachment.MediaGIF},
		{"gif89a", []byte("GIF89a...."), attachment.MediaGIF},
		{"webp", []byte("RIFFxxxxWEBP"), attachment.MediaWebP},
		{"other", []byte("plain text"), ""},
		{"truncated png", PNG1x1[:6], ""},
		{"truncated jpeg", []byte("\xff\xd8"), ""},
		{"riff not webp", []byte("RIFFxxxxWAVE"), ""},
		{"empty", nil, ""},
	}
	for _, c := range cases {
		if got := SniffImageMediaType(c.data); got != c.want {
			t.Fatalf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestImageMediaTypeForPath(t *testing.T) {
	cases := map[string]attachment.ImageMediaType{
		"a.png":                 attachment.MediaPNG,
		"a.PNG":                 attachment.MediaPNG,
		"a.JPG":                 attachment.MediaJPEG,
		"b.jpeg":                attachment.MediaJPEG,
		"c.webp":                attachment.MediaWebP,
		"d.gif":                 attachment.MediaGIF,
		"e.bmp":                 "",
		"no-extension":          "",
		"dir.v2/archive":        "",
		"a.png.txt":             "",
		"/abs/path/image.JPEG":  attachment.MediaJPEG,
		"trailing-dot.":         "",
		".png":                  "",
		"..":                    "",
		"a.":                    "",
		"a.png/":                attachment.MediaPNG,
		"a.png//":               attachment.MediaPNG,
		"a.png/.":               "",
		"windows\\style\\x.gif": attachment.MediaGIF,
	}
	for path, want := range cases {
		if got := ImageMediaTypeForPath(path); got != want {
			t.Fatalf("%s: %q, want %q", path, got, want)
		}
	}
}

func TestFormatImageReadOutput(t *testing.T) {
	plain := ImageReadImage{MediaType: "image/png", Bytes: 120, Width: 2, Height: 3}
	want := "<path>/a.png</path>\n<type>image</type>\n<content>\nimage/png image, 2x3 px, 120 bytes\n</content>"
	if got := FormatImageReadOutput("/a.png", plain); got != want {
		t.Fatalf("%q", got)
	}
	scaled := plain
	scaled.OriginalDimensions = &ImageDimensions{Width: 4, Height: 6}
	if got := FormatImageReadOutput("/a.png", scaled); !strings.Contains(got, "(downscaled from 4x6 px; multiply coordinates by 2.00 to locate features in the original file)") {
		t.Fatalf("%q", got)
	}
	// Integer rounding makes the two axis ratios differ, so both are named.
	uneven := plain
	uneven.Width, uneven.Height = 3, 3
	uneven.OriginalDimensions = &ImageDimensions{Width: 4, Height: 5}
	if got := FormatImageReadOutput("/a.png", uneven); !strings.Contains(got, "(downscaled from 4x5 px; multiply x coordinates by 1.33 and y coordinates by 1.67 to locate features in the original file)") {
		t.Fatalf("%q", got)
	}
}

func TestJsToFixed2MatchesJSToFixed(t *testing.T) {
	cases := map[float64]string{2: "2.00", 1.5: "1.50", 1 / 3.0: "0.33", 2 / 3.0: "0.67", 1: "1.00", 0.005: "0.01", 0.004: "0.00", 12.345: "12.35", 1e6 + 0.5: "1000000.50"}
	for value, want := range cases {
		if got := jsToFixed2(value); got != want {
			t.Fatalf("%v: %q, want %q", value, got, want)
		}
	}
}

func TestReadImageCommitsAndRenders(t *testing.T) {
	r := setupImages(t)
	path := r.write(t, "red.png", PNG1x1)
	seeObserved := r.observed(t)
	agent := r.routedAgent(t, "visual", "vision-model")
	result := r.call(agent, "read_image", map[string]any{"file_path": "red.png"})
	if result.IsError {
		t.Fatal(text(result))
	}
	if len(result.Content) != 2 || result.Content[0].Type != "text" || result.Content[1].Type != "image" {
		t.Fatalf("%+v", result.Content)
	}
	value := decodeImageValue(t, result)
	image := value.Image
	if image.MediaType != "image/png" || image.Width != 1 || image.Height != 1 || image.Bytes != len(PNG1x1) {
		t.Fatalf("%+v", image)
	}
	if image.Name == nil || *image.Name != "red.png" {
		t.Fatalf("%+v", image.Name)
	}
	if !strings.HasPrefix(image.AttachmentID, "sha256:") || len(image.AttachmentID) != len("sha256:")+64 {
		t.Fatalf("%q", image.AttachmentID)
	}
	want := FormatImageReadOutput(value.Path, image)
	if text(result) != want {
		t.Fatalf("envelope %q, want %q", text(result), want)
	}
	if value.Path != path {
		t.Fatalf("path %q, want %q", value.Path, path)
	}
	// The committed object reads back verbatim through the store.
	stored, err := r.store.ReadImage(context.Background(), ImageRefFromValue(image))
	if err != nil {
		t.Fatal(err)
	}
	if string(stored.Data) != string(PNG1x1) {
		t.Fatalf("stored %d bytes, want the source bytes", len(stored.Data))
	}
	if recorded := seeObserved(); len(recorded) != 1 || recorded[0].path != path || recorded[0].observation.Kind != "present" {
		t.Fatalf("%+v", recorded)
	}
	// presentation meta carries the resolved path only.
	if string(result.Meta) != `{"path":`+quoteJSON(path)+`}` {
		t.Fatalf("%s", result.Meta)
	}
}

func quoteJSON(text string) string {
	data, err := json.Marshal(text)
	if err != nil {
		panic(err)
	}
	return string(data)
}

func TestReadImageFallsBackToAgentOptions(t *testing.T) {
	r := setupImages(t)
	r.write(t, "red.png", PNG1x1)
	result := r.call(r.optionAgent("visual", "vision-model"), "read_image", map[string]any{"file_path": "red.png"})
	if result.IsError {
		t.Fatal(text(result))
	}
}

func TestReadImageExtensionlessPaths(t *testing.T) {
	r := setupImages(t)
	png := r.write(t, "screenshot", PNG1x1)
	result := r.call(r.routedAgent(t, "visual", "vision-model"), "read_image", map[string]any{"file_path": "screenshot"})
	if result.IsError {
		t.Fatal(text(result))
	}
	if value := decodeImageValue(t, result); value.Image.MediaType != "image/png" || value.Path != png {
		t.Fatalf("%+v", value.Image)
	}
	// A dotfile has no extension either, so it sniffs too.
	r.write(t, ".hidden", PNG1x1)
	if result := r.call(r.routedAgent(t, "visual", "vision-model"), "read_image", map[string]any{"file_path": ".hidden"}); result.IsError {
		t.Fatal(text(result))
	}
	// Extension-less non-image bytes are refused after the read.
	r.write(t, "notes", []byte("just text"))
	result = r.call(r.routedAgent(t, "visual", "vision-model"), "read_image", map[string]any{"file_path": "notes"})
	if code(result) != "IMAGE_UNSUPPORTED_FORMAT" || !strings.Contains(text(result), "the file content is not a supported image format; read_image accepts PNG/JPEG/WebP/GIF") {
		t.Fatalf("%s %s", code(result), text(result))
	}
	// A trailing-dot path declares an empty extension and is refused before I/O.
	result = r.call(r.routedAgent(t, "visual", "vision-model"), "read_image", map[string]any{"file_path": "image."})
	if code(result) != "IMAGE_UNSUPPORTED_FORMAT" || !strings.Contains(text(result), "the . extension does not declare a supported image format") {
		t.Fatalf("%s %s", code(result), text(result))
	}
}

func TestReadImageRefusalsBeforeAnyIO(t *testing.T) {
	r := setupImages(t)
	agent := r.routedAgent(t, "visual", "vision-model")
	for _, c := range []struct{ args, code, want string }{
		{`{"file_path":"   "}`, "INVALID_ARGS", "file_path must be a non-empty string"},
		{`{"file_path":"a.txt"}`, "IMAGE_UNSUPPORTED_FORMAT", "the .txt extension does not declare a supported image format"},
		{`{"file_path":"a.bmp"}`, "IMAGE_UNSUPPORTED_FORMAT", "the .bmp extension does not declare a supported image format"},
	} {
		result := r.call(agent, "read_image", c.args)
		if code(result) != c.code || !strings.Contains(text(result), c.want) {
			t.Fatalf("%s: %s %s", c.args, code(result), text(result))
		}
	}
}

func TestReadImageRouteGate(t *testing.T) {
	r := setupImages(t)
	r.write(t, "red.png", PNG1x1)
	// No routed provider/model at all.
	result := r.call(r.agent(r.workspace), "read_image", map[string]any{"file_path": "red.png"})
	if info(result).Name != "ToolContextUnavailableError" || !strings.Contains(text(result), "the current model route could not be resolved") {
		t.Fatalf("%+v %s", info(result), text(result))
	}
	// A route that does not declare image input.
	result = r.call(r.routedAgent(t, "visual", "text-model"), "read_image", map[string]any{"file_path": "red.png"})
	if code(result) != "MODEL_DOES_NOT_SUPPORT_IMAGES" || !strings.Contains(text(result), `model "text-model" does not declare image input`) {
		t.Fatalf("%s %s", code(result), text(result))
	}
	// A route with no declared modalities at all refuses as well.
	result = r.call(r.routedAgent(t, "visual", "legacy-model"), "read_image", map[string]any{"file_path": "red.png"})
	if code(result) != "MODEL_DOES_NOT_SUPPORT_IMAGES" {
		t.Fatalf("%s %s", code(result), text(result))
	}
	// A request header route wins over stale agent options.
	stub := r.routedAgent(t, "visual", "vision-model")
	stub.Options().Provider, stub.Options().Model = "visual", "text-model"
	if result := r.call(stub, "read_image", map[string]any{"file_path": "red.png"}); result.IsError {
		t.Fatal(text(result))
	}
}

func TestReadImageWithoutLLMServiceIsUnavailable(t *testing.T) {
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := base(t, nil)
	mount(t, e.root, localProvider{root: workspace}, nil)
	mount(t, e.root, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": workspace})
	store, err := attachmentlocal.NewLocalAttachmentStore(attachmentlocal.Config{DshHome: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	mount(t, e.root, storeProvider{store}, nil)
	if err := os.WriteFile(filepath.Join(workspace, "red.png"), PNG1x1, 0o644); err != nil {
		t.Fatal(err)
	}
	e.toolfs(map[string]any{})
	agent := e.agent(workspace)
	agent.Options().Provider, agent.Options().Model = "visual", "vision-model"
	result := e.call(agent, "read_image", map[string]any{"file_path": "red.png"})
	if info(result).Name != "ToolContextUnavailableError" || !strings.Contains(text(result), "the current model route could not be resolved") {
		t.Fatalf("%+v %s", info(result), text(result))
	}
}

func TestReadImageRefusesMediaTypeOutsideTheDeployment(t *testing.T) {
	r := setupImages(t)
	r.wrapped.limits = r.store.ImageLimits()
	r.wrapped.limits.MediaTypes = []attachment.ImageMediaType{attachment.MediaPNG}
	r.write(t, "red.gif", GIF1x1)
	result := r.call(r.routedAgent(t, "visual", "vision-model"), "read_image", map[string]any{"file_path": "red.gif"})
	if code(result) != "IMAGE_UNSUPPORTED_FORMAT" || !strings.Contains(text(result), "image/gif images are not accepted by this deployment") {
		t.Fatalf("%s %s", code(result), text(result))
	}
	// An extension-less file waits for the bytes, then names the sniffed type.
	r.write(t, "animated", GIF1x1)
	result = r.call(r.routedAgent(t, "visual", "vision-model"), "read_image", map[string]any{"file_path": "animated"})
	if code(result) != "IMAGE_UNSUPPORTED_FORMAT" || !strings.Contains(text(result), "image/gif images are not accepted by this deployment") {
		t.Fatalf("%s %s", code(result), text(result))
	}
}

func TestReadImageSaveFailureMapping(t *testing.T) {
	r := setupImages(t)
	r.write(t, "red.png", PNG1x1)
	// A PNG rename and a mismatched decode: the message names the extension.
	r.write(t, "fake.png", GIF1x1)
	cases := []struct {
		name    string
		file    string
		err     func() error
		code    string
		contain string
	}{
		{"pixels", "red.png", func() error {
			return attachment.NewAttachmentError("too many pixels", "IMAGE_TOO_MANY_PIXELS", nil)
		}, "IMAGE_TOO_MANY_PIXELS", "the image exceeds the 64000000-pixel decoded-size limit; downscale the image and read the smaller copy"},
		{"dimension", "red.png", func() error {
			return attachment.NewAttachmentError("side", "IMAGE_DIMENSION_TOO_LARGE", nil)
		}, "IMAGE_DIMENSION_TOO_LARGE", "at least one image side exceeds the 65535px limit; downscale the image and read the smaller copy"},
		{"too large", "red.png", func() error {
			return attachment.NewAttachmentError("big", "IMAGES_TOO_LARGE", nil)
		}, "IMAGES_TOO_LARGE", "the image cannot be stored within the deployment's byte limits; downscale the image and read the smaller copy"},
		{"mismatch", "fake.png", func() error {
			return attachment.NewAttachmentError("mismatch", "IMAGE_TYPE_MISMATCH", nil)
		}, "IMAGE_TYPE_MISMATCH", "the .png extension declares image/png, but the bytes use a different image format; rename the file to match its actual format"},
		{"write failed 16-bit", "red.png", func() error {
			return attachment.NewAttachmentError("cannot convert 16-bit PNG", "ATTACHMENT_WRITE_FAILED", nil)
		}, "ATTACHMENT_WRITE_FAILED", "the 16-bit PNG could not be converted to the normalized 8-bit sRGB form"},
	}
	for _, c := range cases {
		failure := c.err()
		r.wrapped.save = func(attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error) {
			return attachment.ImageAttachmentRef{}, failure
		}
		result := r.call(r.routedAgent(t, "visual", "vision-model"), "read_image", map[string]any{"file_path": c.file})
		if code(result) != c.code || !strings.Contains(text(result), "cannot read ") || !strings.Contains(text(result), c.contain) {
			t.Fatalf("%s: %s %s", c.name, code(result), text(result))
		}
	}
	// A code without a remedy, and a non-AttachmentError, pass through unchanged.
	r.wrapped.save = func(attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error) {
		return attachment.ImageAttachmentRef{}, attachment.NewAttachmentError("disk full", "ATTACHMENT_WRITE_FAILED", nil)
	}
	if result := r.call(r.routedAgent(t, "visual", "vision-model"), "read_image", map[string]any{"file_path": "red.png"}); text(result) != "Error: disk full" {
		t.Fatalf("%q", text(result))
	}
	r.wrapped.save = func(attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error) {
		return attachment.ImageAttachmentRef{}, errors.New("boom")
	}
	if result := r.call(r.routedAgent(t, "visual", "vision-model"), "read_image", map[string]any{"file_path": "red.png"}); text(result) != "Error: boom" {
		t.Fatalf("%q", text(result))
	}
}

func TestReadImageNamesARealDeclaredActualMismatch(t *testing.T) {
	r := setupImages(t)
	// GIF bytes behind a .png extension: the real local store classifies the decode.
	r.write(t, "fake.png", GIF1x1)
	result := r.call(r.routedAgent(t, "visual", "vision-model"), "read_image", map[string]any{"file_path": "fake.png"})
	if code(result) != "IMAGE_TYPE_MISMATCH" {
		t.Fatalf("%s %s", code(result), text(result))
	}
	if !strings.Contains(text(result), "the .png extension declares image/png, but the bytes use a different image format") {
		t.Fatalf("%q", text(result))
	}
}

func TestReadImageKeepsReadTextOnly(t *testing.T) {
	r := setupImages(t)
	r.write(t, "red.png", PNG1x1)
	result := r.call(r.agent(r.workspace), "read", map[string]any{"file_path": "red.png"})
	if !result.IsError {
		t.Fatalf("read must refuse binary content: %s", text(result))
	}
}

func TestReadImageCapsTheReadAtTheByteLimit(t *testing.T) {
	r := setupImages(t)
	limits := r.store.ImageLimits()
	limits.MaxImageBytes = len(PNG1x1) - 1
	r.wrapped.limits = limits
	r.write(t, "red.png", PNG1x1)
	result := r.call(r.routedAgent(t, "visual", "vision-model"), "read_image", map[string]any{"file_path": "red.png"})
	if !result.IsError || code(result) != "FS_TOO_LARGE" {
		t.Fatalf("%s %s", code(result), text(result))
	}
}

func TestReadImageMissingPathAndDirectory(t *testing.T) {
	r := setupImages(t)
	agent := r.routedAgent(t, "visual", "vision-model")
	if result := r.call(agent, "read_image", map[string]any{"file_path": "missing.png"}); code(result) != "FS_NOT_FOUND" {
		t.Fatalf("%s %s", code(result), text(result))
	}
	if err := os.Mkdir(filepath.Join(r.workspace, "dir.png"), 0o755); err != nil {
		t.Fatal(err)
	}
	if result := r.call(agent, "read_image", map[string]any{"file_path": "dir.png"}); code(result) != "FS_NOT_REGULAR_FILE" {
		t.Fatalf("%s %s", code(result), text(result))
	}
}

func TestReadImageRegistrationAndPresentCall(t *testing.T) {
	r := setupImages(t)
	if r.definition("read_image") == nil {
		t.Fatal("read_image must register with an attachment store mounted")
	}
	definition := r.definition("read_image")
	// read_image declares parallel-safe and carries read-family presentation.
	if definition.IsConcurrencySafe == nil || !definition.IsConcurrencySafe(json.RawMessage(`{"file_path":"a.png"}`)) {
		t.Fatal("read_image must be parallel-safe")
	}
	view := definition.PresentCall(json.RawMessage(`{"file_path":"a.png"}`))
	if got := toJSON(t, view); got != `{"card":"generic","title":"Read image a.png","kind":"read","locations":[{"path":"a.png"}]}` {
		t.Fatalf("%s", got)
	}
}

// Ensure the harness wiring compiles against the agent interface the tools take.
var _ coreagent.Agent = (*agenttest.Stub)(nil)
