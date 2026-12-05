// Port of DSH packages/document/office-kit/src/index.ts.
//
// Host Office provider: reusable LibreOffice Kit converters, Poppler PDF
// rasterization through short-lived subprocesses, shared admission, and
// private disk input/output.

package officekit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	workspacefiles "github.com/zeokeel/zeokeel/packages/api/workspace-files"
	"github.com/zeokeel/zeokeel/packages/core/session"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the DSH service name (`ctx.officeKit`), also the Remote
// namespace.
const ServiceName = "officeKit"

// Key is the `officeKit` service key.
var Key = cordis.NewServiceKey[*OfficeKit](ServiceName)

const maxSafeInteger = 1<<53 - 1

// Config is the provider concurrency and kit rendering/font configuration
// (json tags are the DSH config keys).
type Config struct {
	MaxConcurrentConversions int                `json:"maxConcurrentConversions"`
	MaxQueuedJobs            int                `json:"maxQueuedJobs"`
	MaxReaders               int                `json:"maxReaders"`
	MaxSourceBytes           int64              `json:"maxSourceBytes"`
	MaxBackgroundConversions int                `json:"maxBackgroundConversions"`
	MaxCachedEntries         int                `json:"maxCachedEntries"`
	MaxCachedBytes           int64              `json:"maxCachedBytes"`
	MaxSourceEntries         int                `json:"maxSourceEntries"`
	OutputDirectory          string             `json:"outputDirectory"`
	OutputRetentionMs        int64              `json:"outputRetentionMs"`
	MaxOutputStoreBytes      int64              `json:"maxOutputStoreBytes"`
	TimeoutMs                int64              `json:"timeoutMs"`
	MaxInputBytes            int64              `json:"maxInputBytes"`
	MaxOutputBytes           int64              `json:"maxOutputBytes"`
	MaxImageResolution       int                `json:"maxImageResolution"`
	MaxArchiveEntries        int64              `json:"maxArchiveEntries"`
	MaxUncompressedBytes     int64              `json:"maxUncompressedBytes"`
	FontDirectories          []string           `json:"fontDirectories,omitempty"`
	FontFallbacks            [][]string         `json:"fontFallbacks,omitempty"`
	MaxFontFiles             int64              `json:"maxFontFiles"`
	MaxFontFileBytes         int64              `json:"maxFontFileBytes"`
	MaxLoadedFontBytes       int64              `json:"maxLoadedFontBytes"`
	Renderers                RendererOrder      `json:"renderers"`
	Poppler                  PopplerExecutables `json:"poppler"`
}

// RendererOrder is the image backends tried in order for requests without
// `renderer`, per input type.
type RendererOrder struct {
	// Office is the order for every input except PDF; excludes poppler.
	Office []DocumentRenderer `json:"office"`
	// PDF is the order for PDF input.
	PDF []DocumentRenderer `json:"pdf"`
}

func natural(min, max float64, def any) *schemastery.Schema {
	return schemastery.Natural().Min(min).Max(max).Default(def)
}

func rendererSchema() *schemastery.Schema {
	return schemastery.Union("libreoffice", "poppler")
}

// ConfigSchema is the DSH `Config` schema; the `outputDirectory` default is
// `dshHomePath('office-kit', 'outputs')` at load time.
var ConfigSchema = schemastery.Object(
	schemastery.Field("maxConcurrentConversions", natural(1, maxSafeInteger, 2)),
	schemastery.Field("maxQueuedJobs", natural(1, maxSafeInteger, 8)),
	schemastery.Field("maxReaders", natural(1, maxSafeInteger, 32)),
	schemastery.Field("maxSourceBytes", natural(1, maxSafeInteger, 104857600)),
	schemastery.Field("maxBackgroundConversions", natural(0, maxSafeInteger, 1)),
	schemastery.Field("maxCachedEntries", natural(1, maxSafeInteger, 8)),
	schemastery.Field("maxCachedBytes", natural(1, maxSafeInteger, 134217728)),
	schemastery.Field("maxSourceEntries", natural(1, maxSafeInteger, 64)),
	schemastery.Field("outputDirectory", schemastery.String().Min(1).Default(homepaths.DshHomePath("office-kit", "outputs"))),
	schemastery.Field("outputRetentionMs", natural(1, 2_147_483_647, 24*60*60*1000)),
	schemastery.Field("maxOutputStoreBytes", natural(1, maxSafeInteger, 512*1024*1024)),
	schemastery.Field("timeoutMs", natural(1, 2_147_483_647, 60_000)),
	schemastery.Field("maxInputBytes", natural(1, maxSafeInteger-1, 50*1024*1024)),
	schemastery.Field("maxOutputBytes", natural(1, maxSafeInteger-1, 100*1024*1024)),
	schemastery.Field("maxImageResolution", natural(1, 2_147_483_647, 192)),
	schemastery.Field("maxArchiveEntries", natural(1, maxSafeInteger, 10_000)),
	schemastery.Field("maxUncompressedBytes", natural(1, maxSafeInteger, 250*1024*1024)),
	// DSH `.extra('default', undefined)`: the key never appears on the wire.
	schemastery.Field("fontDirectories", schemastery.Array(schemastery.String().Min(1)).DefaultUndefined()),
	schemastery.Field("fontFallbacks", schemastery.Array(schemastery.Array(schemastery.String().Pattern(`\S`)).Min(2)).DefaultUndefined()),
	schemastery.Field("maxFontFiles", natural(1, maxSafeInteger, 20_000)),
	schemastery.Field("maxFontFileBytes", natural(1, maxSafeInteger, 256*1024*1024)),
	schemastery.Field("maxLoadedFontBytes", natural(1, maxSafeInteger, 512*1024*1024)),
	schemastery.Field("renderers", schemastery.Object(
		schemastery.Field("office", schemastery.Array(rendererSchema()).Min(1).Default([]any{"libreoffice"})),
		schemastery.Field("pdf", schemastery.Array(rendererSchema()).Min(1).Default([]any{"poppler", "libreoffice"})),
	)),
	schemastery.Field("poppler", schemastery.Object(
		schemastery.Field("pdftoppm", schemastery.String().Min(1).Default("pdftoppm")),
		schemastery.Field("pdfinfo", schemastery.String().Min(1).Default("pdfinfo")),
	)),
)

// --- LibreOffice Kit seam (DSH `@deepseek-ai/libreoffice-kit`) ---

// ConverterOptions are the Kit converter limits and font settings the
// provider passes to every converter.
type ConverterOptions struct {
	TimeoutMs            int64      `json:"timeoutMs"`
	MaxInputBytes        int64      `json:"maxInputBytes"`
	MaxOutputBytes       int64      `json:"maxOutputBytes"`
	MaxImageResolution   int        `json:"maxImageResolution"`
	MaxArchiveEntries    int64      `json:"maxArchiveEntries"`
	MaxUncompressedBytes int64      `json:"maxUncompressedBytes"`
	MaxFontFiles         int64      `json:"maxFontFiles"`
	MaxFontFileBytes     int64      `json:"maxFontFileBytes"`
	MaxLoadedFontBytes   int64      `json:"maxLoadedFontBytes"`
	FontDirectories      []string   `json:"fontDirectories,omitempty"`
	FontFallbacks        [][]string `json:"fontFallbacks,omitempty"`
	// ResolveEnginePackage is anchored at the Kit entry.
	ResolveEnginePackage EnginePackageResolver `json:"-"`
}

// ConverterResult is what one Kit conversion reports.
type ConverterResult struct {
	PageCount    *int
	MissingFonts []string
}

// ConverterImagesRequest is one Kit `renderImages` call.
type ConverterImagesRequest struct {
	InputPath    string
	OutputDir    string
	Pages        []int
	Sheet        string
	Range        string
	DPI          int
	MaxPages     int
	MaxPixels    int64
	MaxDimension int
}

// ConverterImage is one image file Kit rendered.
type ConverterImage struct {
	Path       string
	Index      int
	ByteLength int64
	Width      int
	Height     int
	Page       int
	Sheet      string
	Range      string
}

// ConverterImagesResult is a Kit `renderImages` result.
type ConverterImagesResult struct {
	Images       []ConverterImage
	PageCount    int
	DPI          int
	MissingFonts []string
}

// Converter is one reusable Kit converter. Failures carrying `ErrorCode()`
// with a Kit conversion code (input-too-large, output-too-large,
// invalid-document, unsupported-format, invalid-output, timeout,
// unavailable) keep that classification.
type Converter interface {
	Render(signal context.Context, inputPath, outputPath string) (ConverterResult, error)
	Convert(signal context.Context, inputPath, outputPath, sheet string) (ConverterResult, error)
	Recalculate(signal context.Context, inputPath, outputPath string) (ConverterResult, error)
	RenderImages(signal context.Context, request ConverterImagesRequest) (ConverterImagesResult, error)
	Dispose() error
}

// RuntimeInfo is Kit runtime metadata (opaque JSON object).
type RuntimeInfo = map[string]any

// EditorDocument is a caller-owned interactive Kit document.
type EditorDocument interface{ Close() error }

// OfficeEditorRequest is a caller-owned request to open an interactive
// native document through the provider's Kit installation.
type OfficeEditorRequest struct {
	Data   []byte
	Format string
	Signal context.Context
	// RenderBackend is the native GPU drawing backend the editor must use
	// (`ganesh` or `graphite`); empty leaves the choice to Kit.
	RenderBackend string
	// OnProgress receives the native loading stages (`fonts`, `engine`,
	// `document`) reported before the open completes; nil ignores them.
	OnProgress func(stage string)
	// Options are per-document limit overrides applied on top of the
	// provider's configured Kit options.
	Options *ConverterOptions
}

// Kit is the loaded Kit module (`createConverter`, `discoverRuntime`, and the
// editor's `openDocument`).
type Kit interface {
	CreateConverter(options ConverterOptions) (Converter, error)
	// DiscoverRuntime returns nil info when Kit reports its runtime
	// unavailable through an error with code `unavailable`.
	DiscoverRuntime(options ConverterOptions) (RuntimeInfo, error)
	OpenDocument(request OfficeEditorRequest, options ConverterOptions) (EditorDocument, error)
}

// LoadedKit is an imported Kit with the engine resolver anchored at its entry.
type LoadedKit struct {
	Module               Kit
	ResolveEnginePackage EnginePackageResolver
}

// KitLookup locates and loads Kit; a returned error is an absent or
// unloadable Kit (`subject is not installed` / `could not be loaded`).
type KitLookup func() (LoadedKit, error)

// ErrKitNotInstalled is the default lookup failure: the Go Host links no
// LibreOffice Kit (PARITY.md).
var ErrKitNotInstalled = errors.New("Cannot find package '@deepseek-ai/libreoffice-kit'")

const kitInstallHint = "This deployment does not provide LibreOffice Kit; install or enable it as this deployment requires, then retry."

// --- consumer seams ---

// WorkspaceFiles is the `ctx.workspaceFiles` members this package calls
// (*workspacefiles.WorkspaceFiles implements it).
type WorkspaceFiles interface {
	ReadBytes(signal context.Context, scope *workspacefiles.WorkspaceFileScope, path string, options workspacefiles.WorkspaceByteReadOptions) (workspacefiles.WorkspaceFileBytes, error)
	Stat(signal context.Context, scope *workspacefiles.WorkspaceFileScope, path string) (workspacefiles.WorkspaceFileStat, error)
}

var (
	workspaceFilesKey = cordis.NewServiceKey[WorkspaceFiles](workspacefiles.ServiceName)
	fsKey             = cordis.NewServiceKey[workspacefiles.FileSystem](workspacefiles.FsServiceName)
)

type slot struct {
	busy      bool
	converter Converter
}

// OfficeKit is `ctx.officeKit`: a provider lifetime owns all converters,
// Poppler processes, queued calls, and temporary files.
type OfficeKit struct {
	ctx    cordis.Context
	config Config
	// Generation changes whenever engine, font, or conversion configuration
	// is replaced.
	Generation OfficeKitGeneration
	// OutputDirectory is the absolute Host directory holding converted and
	// recalculated files.
	OutputDirectory string

	lifetime       context.Context
	abortLifetime  context.CancelFunc
	remoteRequests sync.WaitGroup
	queue          *ConversionQueue
	outputs        *OutputStore
	options        ConverterOptions
	lookupKit      KitLookup

	mu             sync.Mutex
	slots          []*slot
	loadedKit      *LoadedKit
	reportedFailed map[string]bool
}

// NewOfficeKit validates config and builds the provider owned by ctx; it
// does not register the service or Remote methods (Plugin does).
func NewOfficeKit(ctx cordis.Context, config Config, lookup KitLookup) (*OfficeKit, error) {
	for _, path := range config.FontDirectories {
		if !filepath.IsAbs(path) {
			return nil, errors.New("fontDirectories must contain absolute paths.")
		}
	}
	if config.MaxSourceBytes < config.MaxInputBytes {
		return nil, errors.New("maxSourceBytes must be at least maxInputBytes.")
	}
	if !filepath.IsAbs(config.OutputDirectory) {
		return nil, errors.New("outputDirectory must be an absolute path.")
	}
	for _, entry := range []struct {
		name  string
		order []DocumentRenderer
	}{{"office", config.Renderers.Office}, {"pdf", config.Renderers.PDF}} {
		seen := map[DocumentRenderer]bool{}
		for _, renderer := range entry.order {
			if seen[renderer] {
				return nil, fmt.Errorf("renderers.%s must not repeat a renderer.", entry.name)
			}
			seen[renderer] = true
		}
	}
	if slices.Contains(config.Renderers.Office, RendererPoppler) {
		return nil, errors.New("renderers.office must not include poppler, which renders only pdf.")
	}
	if lookup == nil {
		lookup = func() (LoadedKit, error) { return LoadedKit{}, ErrKitNotInstalled }
	}
	lifetime, abort := context.WithCancel(context.Background())
	k := &OfficeKit{
		ctx: ctx, config: config, Generation: OfficeKitGeneration(randomUUID()), OutputDirectory: config.OutputDirectory,
		lifetime: lifetime, abortLifetime: abort, lookupKit: lookup, reportedFailed: map[string]bool{},
		options: ConverterOptions{
			TimeoutMs: config.TimeoutMs, MaxInputBytes: config.MaxInputBytes, MaxOutputBytes: config.MaxOutputBytes,
			MaxImageResolution: config.MaxImageResolution, MaxArchiveEntries: config.MaxArchiveEntries,
			MaxUncompressedBytes: config.MaxUncompressedBytes, MaxFontFiles: config.MaxFontFiles,
			MaxFontFileBytes: config.MaxFontFileBytes, MaxLoadedFontBytes: config.MaxLoadedFontBytes,
			FontDirectories: config.FontDirectories, FontFallbacks: config.FontFallbacks,
		},
	}
	k.queue = NewConversionQueue(config, k.Generation, k.runOperation)
	k.outputs = NewOutputStore(OutputStoreOptions{Root: config.OutputDirectory, RetentionMs: config.OutputRetentionMs,
		MaxBytes: config.MaxOutputStoreBytes}, func(message string) { ctx.Logger().Warn(message, nil) })
	return k, nil
}

// Name implements the service's name.
func (*OfficeKit) Name() string { return ServiceName }

// Dispose stops remote work, the queue, the output store, and every
// converter (DSH: the constructor's disposal effect).
func (k *OfficeKit) Dispose() error {
	k.abortLifetime()
	k.queue.Dispose()
	k.outputs.Dispose()
	k.remoteRequests.Wait()
	k.mu.Lock()
	slots := slices.Clone(k.slots)
	k.mu.Unlock()
	var failures []error
	for _, s := range slots {
		if s.converter != nil {
			if err := s.converter.Dispose(); err != nil {
				failures = append(failures, err)
			}
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("LibreOffice converter disposal failed.: %w", errors.Join(failures...))
	}
	return nil
}

// Convert converts Office bytes to PDF without modifying the source or
// writing Session events.
func (k *OfficeKit) Convert(signal context.Context, request OfficeKitRequest) (OfficeKitResult, error) {
	result, err := k.queue.Read(QueueRequest{Extension: request.Extension, Priority: request.Priority, Source: request.Source,
		Operation: OfficeOperation{Kind: OperationPDF}}, signal)
	if err != nil {
		return OfficeKitResult{}, err
	}
	return OfficeKitResult{PDF: result.PDF, MissingFonts: result.MissingFonts, CacheKey: result.CacheKey, Generation: result.Generation}, nil
}

// RenderImages renders selected pages, slides, or worksheet areas of one
// document as PNG images at foreground priority. The backend is chosen
// before admission: request.Renderer exclusively, otherwise the first
// available entry of the configured order, where the last entry is used
// without an availability check.
func (k *OfficeKit) RenderImages(signal context.Context, request OfficeImagesRequest) (OfficeImagesResult, error) {
	renderer, err := k.resolveRenderer(signal, request.Extension, request.Renderer)
	if err != nil {
		return OfficeImagesResult{}, err
	}
	result, err := k.queue.Read(QueueRequest{Extension: request.Extension, Priority: PriorityForeground, Source: request.Source,
		Operation: OfficeOperation{Kind: OperationImages, Renderer: renderer, Pages: slices.Clone(request.Pages), Sheet: request.Sheet,
			Range: request.Range, DPI: request.DPI, MaxImages: request.MaxImages, MaxPixels: request.MaxPixels,
			MaxDimension: request.MaxDimension, MaxBytes: request.MaxBytes}}, signal)
	if err != nil {
		return OfficeImagesResult{}, err
	}
	pageCount := 0
	if result.PageCount != nil {
		pageCount = *result.PageCount
	}
	return OfficeImagesResult{Images: result.Images, PageCount: pageCount, DPI: result.DPI, MissingFonts: result.MissingFonts, Renderer: renderer}, nil
}

func (k *OfficeKit) resolveRenderer(signal context.Context, extension string, requested DocumentRenderer) (DocumentRenderer, error) {
	if err := signalErr(signal); err != nil {
		return "", err
	}
	if requested != "" {
		if requested == RendererPoppler && extension != "pdf" {
			return "", NewOfficeKitError(CodeUnsupportedFormat, "The poppler renderer accepts only pdf input.", nil)
		}
		if unavailable, err := k.unavailableRenderer(signal, requested); err != nil {
			return "", err
		} else if unavailable != nil {
			return "", unavailable
		}
		return requested, nil
	}
	candidates := k.config.Renderers.Office
	if extension == "pdf" {
		candidates = k.config.Renderers.PDF
	}
	for _, candidate := range candidates[:len(candidates)-1] {
		unavailable, err := k.unavailableRenderer(signal, candidate)
		if err != nil {
			return "", err
		}
		if unavailable == nil {
			return candidate, nil
		}
	}
	return candidates[len(candidates)-1], nil
}

// unavailableRenderer checks whether renderer can start on this Host: nil
// when it can, otherwise the `unavailable` failure; err is cancellation or an
// unexpected lookup failure.
func (k *OfficeKit) unavailableRenderer(signal context.Context, renderer DocumentRenderer) (unavailable error, err error) {
	switch renderer {
	case RendererLibreOffice:
		_, failure := k.loadKit()
		if aborted := signalErr(signal); aborted != nil {
			return nil, aborted
		}
		return failure, nil
	case RendererPoppler:
		_, failure := LocatePoppler(k.ctx, k.config.Poppler, signal)
		if aborted := signalErr(signal); aborted != nil {
			return nil, aborted
		}
		var officeErr *OfficeKitError
		if failure != nil && !errors.As(failure, &officeErr) {
			return nil, failure
		}
		return failure, nil
	}
	return nil, fmt.Errorf("Unexpected Office renderer: %q", string(renderer))
}

// ConvertTo converts one document to another format at foreground priority
// and saves the result in the provider's output store.
func (k *OfficeKit) ConvertTo(signal context.Context, request OfficeConversionRequest) (OfficeFileResult, error) {
	result, err := k.queue.Read(QueueRequest{Extension: request.Extension, Priority: PriorityForeground, Source: request.Source,
		Operation: OfficeOperation{Kind: OperationConvert, Format: request.Format, Sheet: request.Sheet}}, signal)
	if err != nil {
		return OfficeFileResult{}, err
	}
	return k.saveFile(signal, request.Output, result)
}

// Recalculate recalculates every formula of one workbook at foreground
// priority and saves it in the provider's output store.
func (k *OfficeKit) Recalculate(signal context.Context, request OfficeRecalculationRequest) (OfficeFileResult, error) {
	result, err := k.queue.Read(QueueRequest{Extension: request.Extension, Priority: PriorityForeground, Source: request.Source,
		Operation: OfficeOperation{Kind: OperationRecalculate, Format: request.Format}}, signal)
	if err != nil {
		return OfficeFileResult{}, err
	}
	return k.saveFile(signal, request.Output, result)
}

func (k *OfficeKit) saveFile(signal context.Context, output OfficeOutputTarget, result QueueResult) (OfficeFileResult, error) {
	if err := signalErr(signal); err != nil {
		return OfficeFileResult{}, err
	}
	path, err := k.outputs.Save(output.Owner, output.Name, result.Data)
	if err != nil {
		return OfficeFileResult{}, err
	}
	missing := result.MissingFonts
	if missing == nil {
		missing = []string{}
	}
	return OfficeFileResult{Path: path, Bytes: int64(len(result.Data)), PageCount: result.PageCount, MissingFonts: missing}, nil
}

// DiscoverRuntime inspects installed Kit runtime metadata without starting
// an engine: nil when the provider is disposed, Kit is missing or
// unloadable, or Kit reports its runtime unavailable.
func (k *OfficeKit) DiscoverRuntime() (RuntimeInfo, error) {
	if k.lifetime.Err() != nil {
		return nil, nil
	}
	kit, err := k.loadKit()
	if err != nil {
		return nil, nil
	}
	info, err := kit.Module.DiscoverRuntime(ConverterOptions{ResolveEnginePackage: kit.ResolveEnginePackage})
	if err != nil {
		if code, ok := kitCode(err); ok && code == string(CodeUnavailable) {
			k.unavailableKit("LibreOffice Kit reported its runtime unavailable.", err)
			return nil, nil
		}
		return nil, err
	}
	return info, nil
}

// OpenDocument opens an interactive native Office document through the
// provider's Kit installation without using the conversion queue or cache.
func (k *OfficeKit) OpenDocument(request OfficeEditorRequest) (EditorDocument, error) {
	check := func() error {
		if k.lifetime.Err() != nil {
			return NewOfficeKitError(CodeUnavailable, "Office kit has been disposed.", nil)
		}
		return signalErr(request.Signal)
	}
	if err := check(); err != nil {
		return nil, err
	}
	kit, err := k.loadKit()
	if err != nil {
		return nil, err
	}
	if err := check(); err != nil {
		return nil, err
	}
	// DSH `options: { ...this.options, ...request.options }`: the provider's
	// font and archive settings apply unless the caller overrides a field. A
	// zero value or nil slice is an absent override (DSH: the property is
	// missing from the spread).
	options := k.options
	if request.Options != nil {
		override := *request.Options
		if override.TimeoutMs > 0 {
			options.TimeoutMs = override.TimeoutMs
		}
		if override.MaxInputBytes > 0 {
			options.MaxInputBytes = override.MaxInputBytes
		}
		if override.MaxOutputBytes > 0 {
			options.MaxOutputBytes = override.MaxOutputBytes
		}
		if override.MaxImageResolution > 0 {
			options.MaxImageResolution = override.MaxImageResolution
		}
		if override.MaxArchiveEntries > 0 {
			options.MaxArchiveEntries = override.MaxArchiveEntries
		}
		if override.MaxUncompressedBytes > 0 {
			options.MaxUncompressedBytes = override.MaxUncompressedBytes
		}
		if override.MaxFontFiles > 0 {
			options.MaxFontFiles = override.MaxFontFiles
		}
		if override.MaxFontFileBytes > 0 {
			options.MaxFontFileBytes = override.MaxFontFileBytes
		}
		if override.MaxLoadedFontBytes > 0 {
			options.MaxLoadedFontBytes = override.MaxLoadedFontBytes
		}
		if override.FontDirectories != nil {
			options.FontDirectories = override.FontDirectories
		}
		if override.FontFallbacks != nil {
			options.FontFallbacks = override.FontFallbacks
		}
	}
	options.ResolveEnginePackage = kit.ResolveEnginePackage
	return kit.Module.OpenDocument(request, options)
}

type renderArgs struct {
	Scope    *workspacefiles.WorkspaceFileScope `remote:"workspaceFileScope,lookup"`
	Path     string                             `remote:"path"`
	Priority OfficeKitPriority                  `remote:"priority"`
}

// UnmarshalJSON refuses anything but `foreground` and `background`.
func (p *OfficeKitPriority) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if value != string(PriorityForeground) && value != string(PriorityBackground) {
		return fmt.Errorf("invalid priority %q", value)
	}
	*p = OfficeKitPriority(value)
	return nil
}

// Render reads and converts one Office file using the Session's ordinary
// filesystem authorization (Remote `officeKit/render`).
func (k *OfficeKit) Render(signal context.Context, scope *workspacefiles.WorkspaceFileScope, path string, priority OfficeKitPriority) (RenderedDocumentBytes, error) {
	upstream, cancel := context.WithCancelCause(signal)
	stop := context.AfterFunc(k.lifetime, func() { cancel(errors.New("Office kit has been disposed.")) })
	defer stop()
	defer cancel(nil)
	k.remoteRequests.Add(1)
	defer k.remoteRequests.Done()
	return k.renderFile(upstream, scope, path, priority)
}

// GetGeneration reads the current rendering generation before reusing a
// Client PDF (Remote `officeKit/generation`).
func (k *OfficeKit) GetGeneration(signal context.Context) (OfficeKitGeneration, error) {
	if err := signalErr(signal); err != nil {
		return "", err
	}
	return k.Generation, nil
}

func (k *OfficeKit) renderFile(signal context.Context, scope *workspacefiles.WorkspaceFileScope, path string, priority OfficeKitPriority) (RenderedDocumentBytes, error) {
	result, err := k.renderFileInner(signal, scope, path, priority)
	if err == nil {
		return result, nil
	}
	if signal.Err() != nil {
		failure := gateway.NewRemoteError("gateway/cancelled", "The document preview was cancelled.", map[string]any{})
		failure.Cause = err
		return RenderedDocumentBytes{}, failure
	}
	var officeErr *OfficeKitError
	if errors.As(err, &officeErr) {
		failure := gateway.NewRemoteError("document-render/failed", "Office conversion failed.", map[string]any{"reason": string(officeErr.Code)})
		failure.Cause = err
		return RenderedDocumentBytes{}, failure
	}
	return RenderedDocumentBytes{}, err
}

func errorCode(err error) string {
	var coded interface{ ErrorCode() string }
	if errors.As(err, &coded) {
		return coded.ErrorCode()
	}
	return ""
}

func (k *OfficeKit) renderFileInner(signal context.Context, scope *workspacefiles.WorkspaceFileScope, path string, priority OfficeKitPriority) (RenderedDocumentBytes, error) {
	if err := signalErr(signal); err != nil {
		return RenderedDocumentBytes{}, err
	}
	extension := strings.ToLower(strings.TrimPrefix(filepath.Ext(path), "."))
	switch extension {
	case "doc", "docx", "xls", "xlsx", "ppt", "pptx":
	default:
		return RenderedDocumentBytes{}, NewOfficeKitError(CodeUnsupportedFormat, "The path must end in doc, docx, xls, xlsx, ppt, or pptx.", nil)
	}
	files, filesOK := cordis.Get(k.ctx, workspaceFilesKey)
	fsys, fsOK := cordis.Get(k.ctx, fsKey)
	if !filesOK || !fsOK || files == nil || fsys == nil {
		return RenderedDocumentBytes{}, NewOfficeKitError(CodeUnavailable, "Office file rendering requires workspaceFiles and fs.", nil)
	}
	zero, one := 0.0, 1.0
	authorized, err := files.ReadBytes(signal, scope, path, workspacefiles.WorkspaceByteReadOptions{Range: &workspacefiles.WorkspaceByteRange{Offset: &zero, Length: &one}})
	if err != nil {
		return RenderedDocumentBytes{}, err
	}
	source, err := files.Stat(signal, scope, path)
	if err != nil {
		return RenderedDocumentBytes{}, err
	}
	assertUnchanged := func(absolutePath, version string) error {
		if absolutePath != source.AbsolutePath || version != source.Version {
			return NewOfficeKitError(CodeSourceChanged, "The source changed.", nil)
		}
		return nil
	}
	if err := assertUnchanged(authorized.AbsolutePath, authorized.Version); err != nil {
		return RenderedDocumentBytes{}, err
	}
	if err := signalErr(signal); err != nil {
		return RenderedDocumentBytes{}, err
	}
	key, _ := json.Marshal([]string{scope.SessionID, scope.WorkspaceRoot, source.AbsolutePath})
	result, err := k.Convert(signal, OfficeKitRequest{Extension: extension, Priority: priority, Source: OfficeKitSource{
		Key: OfficeSourceKey(key), Version: source.Version, Bytes: source.Bytes,
		Read: func(upstream context.Context, maxBytes int64) (SourceRead, error) {
			target, err := fsys.Resolve(upstream, source.AbsolutePath, dshfs.ResolveOptions{})
			if err != nil {
				return SourceRead{}, err
			}
			info, err := fsys.Stat(upstream, target)
			if err != nil {
				return SourceRead{}, err
			}
			if info == nil || info.Type != "file" {
				return SourceRead{}, NewOfficeKitError(CodeSourceChanged, "The source changed.", nil)
			}
			if err := assertUnchanged(fsys.ProcessPath(target), string(info.Version)); err != nil {
				return SourceRead{}, err
			}
			data, err := fsys.ReadBytes(upstream, target, maxBytes)
			if err != nil {
				if errorCode(err) == "FS_TOO_LARGE" {
					current, statErr := files.Stat(upstream, scope, path)
					if statErr != nil {
						return SourceRead{}, statErr
					}
					if err := assertUnchanged(current.AbsolutePath, current.Version); err != nil {
						return SourceRead{}, err
					}
					return SourceRead{}, NewOfficeKitError(CodeInputTooLarge, "The source exceeds the reserved byte capacity.", err)
				}
				return SourceRead{}, err
			}
			if err := signalErr(upstream); err != nil {
				return SourceRead{}, err
			}
			after, err := files.Stat(upstream, scope, path)
			if err != nil {
				return SourceRead{}, err
			}
			if err := assertUnchanged(after.AbsolutePath, after.Version); err != nil {
				return SourceRead{}, err
			}
			return SourceRead{Bytes: data, Version: source.Version}, nil
		},
	}})
	if err != nil {
		return RenderedDocumentBytes{}, err
	}
	if err := signalErr(signal); err != nil {
		return RenderedDocumentBytes{}, err
	}
	size := int64(len(result.PDF))
	missing := result.MissingFonts
	if missing == nil {
		missing = []string{}
	}
	return RenderedDocumentBytes{
		WorkspaceFileBytes: workspacefiles.WorkspaceFileBytes{
			WorkspaceFileStat: workspacefiles.WorkspaceFileStat{AbsolutePath: source.AbsolutePath, Version: source.Version, Bytes: &size},
			Offset:            0, Data: gateway.Bytes(result.PDF), EOF: true,
		},
		MissingFonts: missing, Generation: result.Generation,
	}, nil
}

// loadKit locates and imports Kit. A successful import is reused for the
// provider lifetime; a missing or unloadable Kit fails `unavailable` without
// being retained.
func (k *OfficeKit) loadKit() (LoadedKit, error) {
	k.mu.Lock()
	if k.loadedKit != nil {
		kit := *k.loadedKit
		k.mu.Unlock()
		return kit, nil
	}
	k.mu.Unlock()
	kit, err := k.lookupKit()
	if err != nil {
		if errors.Is(err, ErrKitNotInstalled) {
			return LoadedKit{}, k.unavailableKit("LibreOffice Kit is not installed.", err)
		}
		return LoadedKit{}, k.unavailableKit("LibreOffice Kit could not be loaded.", err)
	}
	k.mu.Lock()
	if k.loadedKit == nil {
		k.loadedKit = &kit
	}
	kit = *k.loadedKit
	k.mu.Unlock()
	return kit, nil
}

// unavailableKit classifies a Kit failure as `unavailable`, logging each
// distinct message and cause once per provider lifetime.
func (k *OfficeKit) unavailableKit(message string, cause error) *OfficeKitError {
	failure := NewOfficeKitError(CodeUnavailable, message+" "+kitInstallHint, cause)
	key := message + "\n" + cause.Error()
	k.mu.Lock()
	reported := k.reportedFailed[key]
	k.reportedFailed[key] = true
	k.mu.Unlock()
	if !reported {
		k.ctx.Logger().Warn("OfficeKitError: "+failure.Message, nil)
	}
	return failure
}

func kitCode(err error) (string, bool) {
	code := errorCode(err)
	return code, code != ""
}

func (k *OfficeKit) runOperation(data []byte, request QueueRequest, signal context.Context) (OfficeOperationOutput, error) {
	if err := signalErr(signal); err != nil {
		return OfficeOperationOutput{}, err
	}
	operation := request.Operation
	if operation.Kind == OperationImages && operation.Renderer == RendererPoppler {
		return k.runPoppler(data, operation, signal)
	}
	k.mu.Lock()
	var s *slot
	for _, candidate := range k.slots {
		if !candidate.busy {
			s = candidate
			break
		}
	}
	if s == nil {
		s = &slot{}
		k.slots = append(k.slots, s)
	}
	s.busy = true
	k.mu.Unlock()
	var directory string
	defer func() {
		if directory != "" {
			_ = os.RemoveAll(directory)
		}
		k.mu.Lock()
		s.busy = false
		k.mu.Unlock()
	}()
	output, err := func() (OfficeOperationOutput, error) {
		if s.converter == nil {
			kit, err := k.loadKit()
			if err != nil {
				return OfficeOperationOutput{}, err
			}
			options := k.options
			options.ResolveEnginePackage = kit.ResolveEnginePackage
			converter, err := kit.Module.CreateConverter(options)
			if err != nil {
				return OfficeOperationOutput{}, err
			}
			s.converter = converter
		}
		if err := signalErr(signal); err != nil {
			return OfficeOperationOutput{}, err
		}
		var err error
		directory, err = os.MkdirTemp("", "dsh-office-kit-")
		if err != nil {
			return OfficeOperationOutput{}, err
		}
		inputPath := filepath.Join(directory, "source."+request.Extension)
		file, err := os.OpenFile(inputPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return OfficeOperationOutput{}, err
		}
		_, err = file.Write(data)
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return OfficeOperationOutput{}, err
		}
		if err := signalErr(signal); err != nil {
			return OfficeOperationOutput{}, err
		}
		output, err := k.runEngine(s.converter, inputPath, directory, operation, signal)
		if err != nil {
			return OfficeOperationOutput{}, err
		}
		if err := signalErr(signal); err != nil {
			return OfficeOperationOutput{}, err
		}
		return output, nil
	}()
	if err == nil {
		return output, nil
	}
	if aborted := signalErr(signal); aborted != nil {
		return OfficeOperationOutput{}, aborted
	}
	var officeErr *OfficeKitError
	if errors.As(err, &officeErr) {
		return OfficeOperationOutput{}, err
	}
	var invalid *InvalidRequestError
	if errors.As(err, &invalid) {
		return OfficeOperationOutput{}, NewOfficeKitError(CodeInvalidRequest, err.Error(), err)
	}
	switch code := errorCode(err); code {
	case "input-too-large", "output-too-large", "invalid-document", "unsupported-format", "invalid-output", "timeout", "unavailable":
		return OfficeOperationOutput{}, NewOfficeKitError(OfficeKitErrorCode(code), err.Error(), err)
	}
	return OfficeOperationOutput{}, NewOfficeKitError(CodeFailed, "LibreOffice conversion failed.", err)
}

// InvalidRequestError is a Kit argument failure (DSH: a TypeError or
// RangeError thrown by Kit), classified `invalid-request`.
type InvalidRequestError struct{ Message string }

func (e *InvalidRequestError) Error() string { return e.Message }

// runPoppler renders PDF pages with Poppler subprocesses, without a
// converter slot.
func (k *OfficeKit) runPoppler(data []byte, operation OfficeOperation, signal context.Context) (OfficeOperationOutput, error) {
	output, err := func() (OfficeOperationOutput, error) {
		tools, err := LocatePoppler(k.ctx, k.config.Poppler, signal)
		if err != nil {
			return OfficeOperationOutput{}, err
		}
		return RenderPdf(tools, data, operation, k.config.TimeoutMs, signal)
	}()
	if err == nil {
		return output, nil
	}
	if aborted := signalErr(signal); aborted != nil {
		return OfficeOperationOutput{}, aborted
	}
	var officeErr *OfficeKitError
	if errors.As(err, &officeErr) {
		return OfficeOperationOutput{}, err
	}
	return OfficeOperationOutput{}, NewOfficeKitError(CodeFailed, "Poppler rendering failed.", err)
}

// runEngine runs one engine operation in a private scratch directory and
// reads its complete, bounded output.
func (k *OfficeKit) runEngine(converter Converter, inputPath, directory string, operation OfficeOperation, signal context.Context) (OfficeOperationOutput, error) {
	switch operation.Kind {
	case OperationPDF:
		outputPath := filepath.Join(directory, "converted.pdf")
		result, err := converter.Render(signal, inputPath, outputPath)
		if err != nil {
			return OfficeOperationOutput{}, err
		}
		pdf, err := k.readFile(outputPath, "pdf", signal)
		if err != nil {
			return OfficeOperationOutput{}, err
		}
		return OfficeOperationOutput{Kind: OutputPDF, PDF: pdf, MissingFonts: result.MissingFonts}, nil
	case OperationConvert, OperationRecalculate:
		outputPath := filepath.Join(directory, "output."+operation.Format)
		var result ConverterResult
		var err error
		if operation.Kind == OperationConvert {
			result, err = converter.Convert(signal, inputPath, outputPath, operation.Sheet)
		} else {
			result, err = converter.Recalculate(signal, inputPath, outputPath)
		}
		if err != nil {
			return OfficeOperationOutput{}, err
		}
		data, err := k.readFile(outputPath, operation.Format, signal)
		if err != nil {
			return OfficeOperationOutput{}, err
		}
		return OfficeOperationOutput{Kind: OutputFile, Data: data, PageCount: result.PageCount, MissingFonts: result.MissingFonts}, nil
	case OperationImages:
		return k.renderPng(converter, inputPath, directory, operation, signal)
	}
	return OfficeOperationOutput{}, fmt.Errorf("Unexpected Office operation: %q", operation.Kind)
}

func (k *OfficeKit) readFile(path, format string, signal context.Context) ([]byte, error) {
	var data []byte
	var err error
	if format == "pdf" {
		data, err = ReadPdf(path, k.config.MaxOutputBytes, signal)
	} else {
		data, err = ReadOutput(path, k.config.MaxOutputBytes, signal)
	}
	if err != nil {
		var officeErr *OfficeKitError
		if errors.As(err, &officeErr) {
			return nil, err
		}
		return nil, NewOfficeKitError(CodeInvalidOutput, "The converter output could not be read.", err)
	}
	return data, nil
}

func (k *OfficeKit) renderPng(converter Converter, inputPath, directory string, operation OfficeOperation, signal context.Context) (OfficeOperationOutput, error) {
	outputDir := filepath.Join(directory, "images")
	result, err := converter.RenderImages(signal, ConverterImagesRequest{
		InputPath: inputPath, OutputDir: outputDir, Pages: operation.Pages, Sheet: operation.Sheet, Range: operation.Range,
		DPI: operation.DPI, MaxPages: operation.MaxImages, MaxPixels: operation.MaxPixels, MaxDimension: operation.MaxDimension,
	})
	if err != nil {
		return OfficeOperationOutput{}, err
	}
	var declared int64
	for _, image := range result.Images {
		declared += image.ByteLength
	}
	if declared > operation.MaxBytes {
		return OfficeOperationOutput{}, NewOfficeKitError(CodeOutputTooLarge, fmt.Sprintf("The rendered images total %d bytes, above the %d-byte limit.", declared, operation.MaxBytes), nil)
	}
	ordered := slices.Clone(result.Images)
	slices.SortStableFunc(ordered, func(a, b ConverterImage) int { return a.Index - b.Index })
	images := []OfficeImage{}
	remaining := operation.MaxBytes
	for _, image := range ordered {
		within, err := filepath.Rel(outputDir, image.Path)
		if err != nil || within == "." || within == ".." || strings.HasPrefix(within, ".."+string(filepath.Separator)) || filepath.IsAbs(within) {
			return OfficeOperationOutput{}, NewOfficeKitError(CodeInvalidOutput, "The converter reported an image outside its output directory.", nil)
		}
		png, err := ReadPng(image.Path, remaining, signal)
		if err != nil {
			var officeErr *OfficeKitError
			if errors.As(err, &officeErr) {
				return OfficeOperationOutput{}, err
			}
			return OfficeOperationOutput{}, NewOfficeKitError(CodeInvalidOutput, "The rendered image could not be read.", err)
		}
		remaining -= int64(len(png))
		images = append(images, OfficeImage{PNG: png, Width: image.Width, Height: image.Height, Page: image.Page, Sheet: image.Sheet, Range: image.Range})
	}
	pageCount := result.PageCount
	return OfficeOperationOutput{Kind: OutputImages, Images: images, PageCount: &pageCount, DPI: result.DPI, MissingFonts: result.MissingFonts}, nil
}

// Plugin is the Loader row `@deepseek-ai/dsh-office-kit` (DSH default export
// OfficeKit, a TypertRemoteService).
type Plugin struct {
	// Kit loads LibreOffice Kit; nil discovers the deployment's Kit CLI from
	// `ZEOKEEL_OFFICE_KIT` (LoadKitCLIFromEnvironment), and an unset variable
	// reports Kit as not installed.
	Kit KitLookup
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return PackageName }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate validates the config, provides `officeKit`, releases a disposed
// Session's outputs, and registers the Remote methods.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	resolved, err := ConfigSchema.Validate(value)
	if err != nil {
		return err
	}
	var config Config
	if err := schemastery.Decode(resolved, &config); err != nil {
		return err
	}
	lookup := p.Kit
	if lookup == nil {
		lookup = LoadKitCLIFromEnvironment
	}
	kit, err := NewOfficeKit(ctx, config, lookup)
	if err != nil {
		return err
	}
	if _, err := ctx.EffectLabeled("office-kit: dispose", func() cordis.Effect {
		return cordis.Effect{func() {
			if err := kit.Dispose(); err != nil {
				ctx.Logger().Warn(err.Error(), nil)
			}
		}}
	}); err != nil {
		_ = kit.Dispose()
		return err
	}
	// The output store records this release, and its disposal waits for the
	// release to settle.
	if _, err := session.OnDisposed(ctx, func(s *session.Session) { go kit.outputs.Release(string(s.ID())) }); err != nil {
		return err
	}
	if _, err := ctx.Provide(Key, kit); err != nil {
		return err
	}
	_, err = gateway.Register(ctx, officeKitMethods...)
	return err
}

// officeKitOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func officeKitOf(inv *gateway.Invocation) *OfficeKit {
	return gateway.MustReceiver[*OfficeKit](inv)
}

// options is the option list every `officeKit` method carries: the Cordis key
// checked (and resolved) at call time, plus the trailing `signal`.
var options = []gateway.Option{gateway.WithService(ServiceName), gateway.WithCancellation()}

// officeKitMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
var officeKitMethods = []gateway.Method{
	gateway.Unary(ServiceName, "render", func(inv *gateway.Invocation, a renderArgs) (RenderedDocumentBytes, error) {
		return officeKitOf(inv).Render(inv.Signal, a.Scope, a.Path, a.Priority)
	}, options...),
	gateway.Unary(ServiceName, "generation", func(inv *gateway.Invocation, _ struct{}) (OfficeKitGeneration, error) {
		return officeKitOf(inv).GetGeneration(inv.Signal)
	}, options...),
}

func init() { gateway.Declare(PackageName, officeKitMethods...) }
