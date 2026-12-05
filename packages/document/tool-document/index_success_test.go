// Go-only success-path tests: the three Office tools over the real local
// filesystem, the real local attachment store, a routed vision model, and the
// Office provider — first with a scripted deployment Kit CLI, then with the
// published Kit CLI and its real engine (skipped when this Host has none).
//
// DSH's equivalent cases (tests/tool-document.spec.ts with
// tests/fixtures/fake-kit.ts) substitute a fake `officeKit` service. The Go
// provider is concrete, so the Kit is substituted one layer lower, at the Kit
// CLI the provider drives (office-kit PARITY).

package tooldocument

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"iter"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	attachmentlocal "github.com/zeokeel/zeokeel/packages/attachment/attachment-local"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/document/office-kit"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// TestMain keeps a developer's own Office Kit installation out of these tests:
// the Office provider discovers its deployment Kit from this variable, and
// every case here sets the Kit it wants.
func TestMain(m *testing.M) {
	_ = os.Unsetenv(officekit.KitCLIEnvironment)
	os.Exit(m.Run())
}

// visionAdapter is the exact-route fake LLM adapter: it declares image input
// per model id and never streams.
type visionAdapter struct {
	modalities map[string][]llm.ModelModality
	// onResolve, when set, runs once per model resolution: a case uses it to
	// change the world after the tool authorized the read and before the
	// Office service reads the source (DSH's between-stat-and-read rewrite).
	onResolve func()
}

func (a *visionAdapter) Stream(*llm.GenerateOptions) llm.ChunkStream {
	return iter.Seq2[llm.StreamChunk, error](func(yield func(llm.StreamChunk, error) bool) {
		yield(llm.StreamChunk{}, errors.New("these tests never stream"))
	})
}

func (a *visionAdapter) ResolveModel(_ context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	info := llm.LlmResolvedModelInfo{LlmModelInfo: llm.LlmModelInfo{Provider: provider, ID: model, Name: model}}
	info.InputModalities = slices.Clone(a.modalities[model])
	if a.onResolve != nil {
		a.onResolve()
	}
	return info, nil
}

// imageStore mounts an attachment store as `ctx.attachments`.
type imageStore struct{ store attachment.AttachmentStore }

func (imageStore) Name() string { return "test-attachments" }

func (p imageStore) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(attachment.Key, p.store)
	return err
}

// officeHost is the declaration harness plus everything a successful Office
// call needs: the real attachment store, the routed model catalog, and the
// Office provider over the deployment Kit CLI named by the argument.
type officeHost struct {
	*harness
	store *attachmentlocal.LocalAttachmentStore
	// adapter is the routed model catalog the host registered.
	adapter *visionAdapter
}

func newOfficeHost(t *testing.T, kitCLI string) *officeHost {
	t.Helper()
	return newOfficeHostWith(t, officeHostOptions{KitCLI: kitCLI})
}

// officeHostOptions configures the provider and store one case needs.
type officeHostOptions struct {
	// KitCLI is the deployment Kit the provider discovers.
	KitCLI string
	// KitConfig overrides the Office provider config (the output directory
	// stays inside the workspace).
	KitConfig map[string]any
	// Store is the attachment store config (dshHome is replaced per case).
	Store attachmentlocal.Config
	// StoreFailure mounts an attachment store that cannot commit at all: the
	// store's home sits below a regular file, so saving an image fails with an
	// operating-system error instead of an attachment refusal.
	StoreFailure bool
	// ToolConfig is this row's config (activation skills and render bounds).
	ToolConfig cordis.Value
	// WrapFS wraps the local filesystem backend (a workspace on a remote host,
	// or denied content reads).
	WrapFS func(dshfs.FileSystem) dshfs.FileSystem
	// WrapStore wraps the mounted attachment store (a store that fails where a
	// case needs it to).
	WrapStore func(attachment.AttachmentStore) attachment.AttachmentStore
	// OnResolve runs on each model resolution (a between-stat-and-read change).
	OnResolve func()
}

// newOfficeHostWith composes the Office host with explicit limits.
func newOfficeHostWith(t *testing.T, options officeHostOptions) *officeHost {
	t.Helper()
	t.Setenv(officekit.KitCLIEnvironment, options.KitCLI)
	h := newHostWith(t, options.WrapFS)
	storeConfig := options.Store
	storeConfig.DshHome = t.TempDir()
	if options.StoreFailure {
		// A store whose home is a regular file: preparing an image succeeds in
		// memory, committing it fails with the operating system's own error.
		blocked := filepath.Join(t.TempDir(), "home")
		if err := os.WriteFile(blocked, []byte("not a directory"), 0o644); err != nil {
			t.Fatal(err)
		}
		storeConfig.DshHome = blocked
	}
	store, err := attachmentlocal.NewLocalAttachmentStore(storeConfig)
	if err != nil {
		t.Fatal(err)
	}
	var mounted attachment.AttachmentStore = store
	if options.WrapStore != nil {
		mounted = options.WrapStore(mounted)
	}
	mustPlugin(t, h.root, imageStore{store: mounted}, nil)
	runtime := llm.NewLlmRuntime(h.root)
	if _, err := h.root.Provide(llm.Key, runtime); err != nil {
		t.Fatal(err)
	}
	adapter := &visionAdapter{modalities: map[string][]llm.ModelModality{
		"vision-model": {llm.ModalityText, llm.ModalityImage},
		"text-model":   {llm.ModalityText},
	}, onResolve: options.OnResolve}
	if _, err := runtime.RegisterAdapter(h.root, []string{"fixture"}, adapter); err != nil {
		t.Fatal(err)
	}
	// The output store must sit inside the workspace, or converted files are
	// refused as living on a remote host.
	config := map[string]any{"outputDirectory": filepath.Join(h.workspace, "office-outputs")}
	for key, value := range options.KitConfig {
		config[key] = value
	}
	mustPlugin(t, h.root, &officekit.Plugin{}, config)
	h.mountRow(options.ToolConfig)
	return &officeHost{harness: h, store: store, adapter: adapter}
}

// agent registers one Agent routed to the vision model.
func (h *officeHost) agent(t *testing.T, model string) *agenttest.Stub {
	t.Helper()
	agents, ok := h.root.Get(agent.Key)
	if !ok {
		t.Fatal("no agents service")
	}
	stub := agenttest.New(h.root, "office-agent", "")
	stub.Options().Provider = "fixture"
	stub.Options().Model = model
	if _, err := agents.Register(h.root, stub); err != nil {
		t.Fatal(err)
	}
	return stub
}

// write puts one file in the workspace.
func (h *officeHost) write(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(h.workspace, name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// execute runs one tool call and returns its typed value and model-facing
// content, exactly as the pipeline projects them.
func (h *officeHost) execute(t *testing.T, name string, args map[string]any, stub *agenttest.Stub) (any, []llm.ContentBlock, error) {
	t.Helper()
	definition, err := h.service.Get(name, nil)
	if err != nil || definition == nil {
		t.Fatalf("%s: %v", name, err)
	}
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	returned, err := definition.Execute(raw, &tools.ToolExecution{Name: name, Signal: context.Background(), Agent: stub})
	if err != nil {
		return nil, nil, err
	}
	encoded, err := json.Marshal(returned)
	if err != nil {
		t.Fatal(err)
	}
	content, err := definition.Output.Render(raw, encoded)
	if err != nil {
		t.Fatalf("%s render: %v", name, err)
	}
	return returned, content, nil
}

// fakeKitCLI writes an executable POSIX shell script standing in for the
// deployment's Kit CLI: it renders two PNG pages and converts to the requested
// output, and records its argv for the protocol assertions.
func fakeKitCLI(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("environment: the fake Kit CLI is a POSIX shell script")
	}
	directory := t.TempDir()
	first := writePNG(t, directory, "first.png", 40, 30)
	second := writePNG(t, directory, "second.png", 20, 10)
	argv := filepath.Join(directory, "argv")
	t.Setenv("FAKE_KIT_ARGV", argv)
	t.Setenv("FAKE_KIT_FIRST", first)
	t.Setenv("FAKE_KIT_SECOND", second)
	script := `#!/bin/sh
printf '%s\n' "$@" > "$FAKE_KIT_ARGV"
kit_command="$1"; shift
input=""; output=""; outdir=""
while [ $# -gt 0 ]; do
  case "$1" in
    --input) input="$2"; shift 2 ;;
    --output) output="$2"; shift 2 ;;
    --output-dir) outdir="$2"; shift 2 ;;
    *) shift ;;
  esac
done
case "$kit_command" in
  render)
    mkdir -p "$outdir"
    cp "$FAKE_KIT_FIRST" "$outdir/page-0001.png"
    cp "$FAKE_KIT_SECOND" "$outdir/page-0002.png"
    printf '{"schemaVersion":1,"dpi":144,"pageCount":2,"missingFonts":["Missing Serif"],"images":[{"index":1,"page":1,"path":"%s/page-0001.png","width":40,"height":30,"byteLength":%s},{"index":2,"page":2,"path":"%s/page-0002.png","width":20,"height":10,"byteLength":%s}]}\n' "$outdir" "$(wc -c < "$FAKE_KIT_FIRST")" "$outdir" "$(wc -c < "$FAKE_KIT_SECOND")"
    ;;
  convert|recalculate)
    printf 'converted' > "$output"
    echo '{"backend":"native","missingFonts":[]}'
    ;;
  *)
    exit 2
    ;;
esac
`
	path := filepath.Join(directory, "dsoffice")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// writePNG encodes one real PNG and returns its path.
func writePNG(t *testing.T, directory, name string, width, height int) string {
	t.Helper()
	canvas := image.NewRGBA(image.Rect(0, 0, width, height))
	canvas.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, canvas); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, name)
	if err := os.WriteFile(path, buffer.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestReportsTheDeploymentWithoutAKit: with the Office provider mounted but no
// Kit on this deployment, every call reports DSH's unavailable failure and its
// no-substitution instruction.
func TestReportsTheDeploymentWithoutAKit(t *testing.T) {
	host := newOfficeHost(t, "")
	host.write(t, "deck.pptx", []byte("PK\x03\x04office"))
	stub := host.agent(t, "vision-model")
	_, _, err := host.execute(t, ToolRender, map[string]any{"input": "deck.pptx"}, stub)
	if err == nil {
		t.Fatal("the call succeeded without a Kit")
	}
	want := `cannot render "` + filepath.Join(host.workspace, "deck.pptx") + `": LibreOffice Kit is not installed. ` +
		"This deployment does not provide LibreOffice Kit; install or enable it as this deployment requires, then retry." +
		" Tell the user this operation is unavailable, or retry later if the cause may be temporary; do not substitute system soffice, npx, or another converter."
	if err.Error() != want {
		t.Fatalf("message = %q", err.Error())
	}
	if code := codeOfTool(err); code != CodeUnavailable {
		t.Fatalf("code = %q", code)
	}
}

// TestRendersDocumentPagesForTheModel is the successful `document_render`
// path: the provider renders through the deployment Kit, stores every image in
// the attachment store, and projects the model-facing content.
func TestRendersDocumentPagesForTheModel(t *testing.T) {
	host := newOfficeHost(t, fakeKitCLI(t))
	input := host.write(t, "deck.pptx", []byte("PK\x03\x04office"))
	stub := host.agent(t, "vision-model")
	returned, content, err := host.execute(t, ToolRender, map[string]any{"input": "deck.pptx", "dpi": 144}, stub)
	if err != nil {
		t.Fatal(err)
	}
	value, ok := returned.(OfficeRenderValue)
	if !ok {
		t.Fatalf("%T", returned)
	}
	if value.Operation != OperationRender || value.Path != input || value.PageCount != 2 || value.DPI != 144 || value.Renderer != "libreoffice" {
		t.Fatalf("%+v", value)
	}
	if len(value.MissingFonts) != 1 || value.MissingFonts[0] != "Missing Serif" {
		t.Fatalf("missing fonts: %v", value.MissingFonts)
	}
	if len(value.Images) != 2 {
		t.Fatalf("%+v", value.Images)
	}
	for index, want := range []struct{ page, width, height int }{{1, 40, 30}, {2, 20, 10}} {
		image := value.Images[index]
		if image.Page == nil || *image.Page != want.page || image.Width != want.width || image.Height != want.height {
			t.Fatalf("image %d: %+v", index, image)
		}
		if image.MediaType != attachment.MediaPNG || image.Bytes == 0 || !strings.HasPrefix(image.AttachmentID, "sha256:") {
			t.Fatalf("image %d: %+v", index, image)
		}
		if image.OriginalDimensions != nil {
			t.Fatalf("image %d was normalized: %+v", index, image.OriginalDimensions)
		}
	}
	if value.Images[0].AttachmentID == value.Images[1].AttachmentID {
		t.Fatal("both pages share one attachment")
	}
	// The summary, then one label and one image per page.
	if len(content) != 5 {
		t.Fatalf("content = %+v", content)
	}
	summary := "Rendered 2 images of " + input + " (2 in the document) at 144 DPI with libreoffice.\nFonts not installed and substituted: Missing Serif."
	if content[0].Type != "text" || content[0].Text != summary {
		t.Fatalf("summary = %q", content[0].Text)
	}
	if content[1].Text != "Page 1: 40x30 px" || content[3].Text != "Page 2: 20x10 px" {
		t.Fatalf("labels = %q, %q", content[1].Text, content[3].Text)
	}
	if content[2].Type != "image" || content[2].Image == nil || string(content[2].Image.AttachmentID) != value.Images[0].AttachmentID {
		t.Fatalf("first image block = %+v", content[2])
	}
	// The provider passed the tool's rendering bounds to the Kit.
	argv := readArgv(t)
	if argv[0] != "render" {
		t.Fatalf("argv = %v", argv)
	}
	for _, flag := range []string{"--dpi", "--max-pages", "--max-pixels", "--max-dimension", "--timeout-ms"} {
		index := slices.Index(argv, flag)
		if index < 0 || index+1 >= len(argv) || argv[index+1] == "" {
			t.Fatalf("%s missing from %v", flag, argv)
		}
	}
	if index := slices.Index(argv, "--dpi"); argv[index+1] != "144" {
		t.Fatalf("dpi = %q", argv[index+1])
	}
}

// TestRefusesRenderForATextOnlyRoute is the neighbouring failure: the same call
// on a route without image input is refused before the engine runs.
func TestRefusesRenderForATextOnlyRoute(t *testing.T) {
	host := newOfficeHost(t, fakeKitCLI(t))
	host.write(t, "deck.pptx", []byte("PK\x03\x04office"))
	stub := host.agent(t, "text-model")
	_, _, err := host.execute(t, ToolRender, map[string]any{"input": "deck.pptx"}, stub)
	if err == nil || !strings.Contains(err.Error(), `model "text-model" does not accept images`) {
		t.Fatalf("err = %v", err)
	}
	if codeOfTool(err) != CodeModelDoesNotSupportImage {
		t.Fatalf("code = %q", codeOfTool(err))
	}
}

// TestConvertsAndRecalculatesThroughTheTool: the successful `document_convert`
// and `document_recalculate` paths store the converted file and project it.
func TestConvertsAndRecalculatesThroughTheTool(t *testing.T) {
	host := newOfficeHost(t, fakeKitCLI(t))
	input := host.write(t, "report.docx", []byte("PK\x03\x04office"))
	stub := host.agent(t, "vision-model")
	returned, content, err := host.execute(t, ToolConvert, map[string]any{"input": "report.docx", "format": "txt"}, stub)
	if err != nil {
		t.Fatal(err)
	}
	value, ok := returned.(OfficeFileValue)
	if !ok {
		t.Fatalf("%T", returned)
	}
	if value.Operation != OperationConvert || value.Path != input || value.Format != "txt" || value.Bytes != int64(len("converted")) {
		t.Fatalf("%+v", value)
	}
	if !strings.HasPrefix(value.File, filepath.Join(host.workspace, "office-outputs")) || !strings.HasSuffix(value.File, "report.txt") {
		t.Fatalf("file = %q", value.File)
	}
	if data, err := os.ReadFile(value.File); err != nil || string(data) != "converted" {
		t.Fatalf("%q %v", data, err)
	}
	if len(content) != 1 || content[0].Type != "text" ||
		!strings.HasPrefix(content[0].Text, "Converted "+input+" to txt (9 bytes): "+value.File+"\n") {
		t.Fatalf("content = %+v", content)
	}
	if value.MissingFonts == nil || len(value.MissingFonts) != 0 {
		t.Fatalf("missing fonts: %v", value.MissingFonts)
	}

	book := host.write(t, "book.xlsx", []byte("PK\x03\x04workbook"))
	returned, content, err = host.execute(t, ToolRecalculate, map[string]any{"input": "book.xlsx", "format": "xlsx"}, stub)
	if err != nil {
		t.Fatal(err)
	}
	recalculated, ok := returned.(OfficeFileValue)
	if !ok || recalculated.Operation != OperationRecalculate || recalculated.Path != book {
		t.Fatalf("%+v", returned)
	}
	if !strings.HasSuffix(recalculated.File, "book.xlsx") || len(content) != 1 ||
		!strings.HasPrefix(content[0].Text, "Recalculated "+book+" to xlsx") {
		t.Fatalf("%+v %+v", recalculated, content)
	}
	// The Kit received the two distinct commands with the requested output.
	args := readArgv(t)
	if args[0] != "recalculate" || !slices.Contains(args, "--output") {
		t.Fatalf("argv = %v", args)
	}
}

// TestTheRealKitRendersAndConvertsThroughTheTool drives the published Kit CLI
// and its real engine through `document_render` and `document_convert`.
func TestTheRealKitRendersAndConvertsThroughTheTool(t *testing.T) {
	if testing.Short() {
		t.Skip("environment: the real Kit CLI starts a LibreOffice engine")
	}
	host := newOfficeHost(t, realKitCLI(t))
	written := host.write(t, "sample.docx", minimalDocx(t))
	stub := host.agent(t, "vision-model")
	returned, content, err := host.execute(t, ToolRender, map[string]any{"input": "sample.docx", "dpi": 72}, stub)
	if err != nil {
		t.Fatal(err)
	}
	rendered, ok := returned.(OfficeRenderValue)
	if !ok || rendered.PageCount != 1 || len(rendered.Images) != 1 || rendered.Renderer != "libreoffice" {
		t.Fatalf("%+v", returned)
	}
	image := rendered.Images[0]
	if image.Page == nil || *image.Page != 1 || image.Width < 100 || image.Height < 100 || image.MediaType != attachment.MediaPNG {
		t.Fatalf("%+v", image)
	}
	if rendered.DPI != 72 || rendered.Path != written {
		t.Fatalf("%+v", rendered)
	}
	if len(content) != 3 || content[0].Type != "text" || !strings.HasPrefix(content[0].Text, "Rendered 1 image of ") {
		t.Fatalf("%+v", content)
	}
	if bytes.IndexByte([]byte(written), 0) >= 0 {
		t.Fatal("path")
	}

	returned, content, err = host.execute(t, ToolConvert, map[string]any{"input": "sample.docx", "format": "pdf"}, stub)
	if err != nil {
		t.Fatal(err)
	}
	converted, ok := returned.(OfficeFileValue)
	if !ok || converted.Format != "pdf" || converted.Bytes < 1024 || converted.PageCount == nil || *converted.PageCount != 1 {
		t.Fatalf("%+v", returned)
	}
	if data, err := os.ReadFile(converted.File); err != nil || !bytes.HasPrefix(data, []byte("%PDF-")) {
		t.Fatalf("%d bytes %v", len(data), err)
	}
	if len(content) != 1 || !strings.Contains(content[0].Text, ", 1 page)") {
		t.Fatalf("%+v", content)
	}
}

// realKitCLI locates the published Kit in the repository's frontend
// installation, or the deployment's own knob.
func realKitCLI(t *testing.T) string {
	t.Helper()
	candidates := []string{
		filepath.Join("..", "..", "..", "frontend", "node_modules", "@deepseek-ai", "libreoffice-kit"),
	}
	if configured := strings.TrimSpace(os.Getenv(officekit.KitCLIEnvironment)); configured != "" {
		candidates = append([]string{configured}, candidates...)
	}
	for _, candidate := range candidates {
		absolute, err := filepath.Abs(candidate)
		if err != nil {
			continue
		}
		if info, err := os.Stat(absolute); err == nil && info.IsDir() {
			if _, err := officekit.ParseKitCLI(absolute); err == nil {
				return absolute
			}
		}
	}
	if os.Getenv("ZEOKEEL_REQUIRE_INTEROP") != "" {
		t.Fatal("no LibreOffice Kit installation for the real Kit CLI test")
	}
	t.Skip("environment: no LibreOffice Kit installation on this Host")
	return ""
}

// minimalDocx is a one-paragraph WordprocessingML document.
func minimalDocx(t *testing.T) []byte {
	t.Helper()
	return docxWithBody(t, `<w:p><w:r><w:t>Office Kit</w:t></w:r></w:p>`)
}

// pagedDocx is a WordprocessingML document of `pages` pages: every page but
// the first starts after an explicit page break, so the engine paginates it
// deterministically.
func pagedDocx(t *testing.T, pages int) []byte {
	t.Helper()
	body := ""
	for page := 1; page <= pages; page++ {
		if page > 1 {
			body += `<w:p><w:r><w:br w:type="page"/></w:r></w:p>`
		}
		body += `<w:p><w:r><w:t>Page ` + itoa(page) + `</w:t></w:r></w:p>`
	}
	return docxWithBody(t, body)
}

// docxWithBody packages one WordprocessingML body into a minimal docx.
func docxWithBody(t *testing.T, body string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	for name, content := range map[string]string{
		"[Content_Types].xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`,
		"_rels/.rels": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"word/document.xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` + body + `</w:body></w:document>`,
	} {
		entry, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

// readArgv reads the argv the scripted Kit recorded.
func readArgv(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(os.Getenv("FAKE_KIT_ARGV"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

// codeOfTool reads an Office tool failure's code.
func codeOfTool(err error) string {
	var toolError *OfficeToolError
	if errors.As(err, &toolError) {
		return toolError.ErrorCode()
	}
	return ""
}
