// Port of DSH packages/boot/plugin-market/src/index.ts.
//
// Host reader of configured plugin market indexes for the Discover page and
// the `plugin_market` tool.

package pluginmarket

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	pluginmanager "github.com/zeokeel/zeokeel/packages/boot/plugin-manager"
	connection "github.com/zeokeel/zeokeel/packages/client/connection"
	plugindetail "github.com/zeokeel/zeokeel/packages/util/plugin-detail"
	pmi "github.com/zeokeel/zeokeel/packages/util/plugin-market-index"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/loader"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service name (`ctx.pluginMarket`) and the Remote
// namespace.
const ServiceName = "pluginMarket"

// Key is the typed handle of the `pluginMarket` service.
var Key = cordis.NewServiceKey[*PluginMarket](ServiceName)

// Inject is DSH `static inject = ['pluginManager']`.
var Inject = []string{pluginmanager.ServiceName}

// DetailFilePath is the Fetch route serving images beside detail documents.
const DetailFilePath = "/api/plugin-market/detail-file"

// publicRegistries are the registries whose packages the public npm file
// CDNs serve.
var publicRegistries = map[string]bool{"registry.npmjs.org": true, "registry.npmmirror.com": true}

// maxLimit is the largest page `search` returns.
const maxLimit = 100

// maxCauses is the number of causes followed below a rejection; a deeper or
// cyclic chain is cut there.
const maxCauses = 4

// disposedReason is the cancellation reason of the service's disposal.
var disposedReason = errors.New("Plugin market disposed")

// timeoutReason is the reason a deadline aborts a read with (the message of
// DSH's `AbortSignal.timeout` reason).
var timeoutReason = errors.New("The operation was aborted due to timeout")

// Config is the plugin row's configuration schema.
var Config = schemastery.Object(
	schemastery.Field("indexes", schemastery.Array(
		schemastery.String().Pattern(`^(?:https?|git\+(?:https|ssh)):\/\/\S+$`, "u"),
	).Default([]any{}).Volatile()),
	schemastery.Field("fetchTimeoutMs", schemastery.Natural().Min(1).Max(timeout.MaxTimerDelayMs).Default(15000.0)),
	schemastery.Field("maxBytes", schemastery.Natural().Min(1).Default(float64(128*1024*1024))),
	schemastery.Field("cacheTtlMs", schemastery.Natural().Default(600000.0)),
	schemastery.Field("detailMaxBytes", schemastery.Natural().Min(1).Default(float64(1024*1024))),
	schemastery.Field("detailImageMaxBytes", schemastery.Natural().Min(1).Default(float64(5*1024*1024))),
	schemastery.Field("detailRepositoryMaxBytes", schemastery.Natural().Min(1).Default(float64(50*1024*1024))),
	schemastery.Field("detailCacheMaxBytes", schemastery.Natural().Min(1).Default(float64(500*1024*1024))),
	schemastery.Field("detailCacheDir", schemastery.String()),
	schemastery.Field("detailGitTimeoutMs", schemastery.Natural().Min(1).Max(timeout.MaxTimerDelayMs).Default(60000.0)),
	schemastery.Field("detailNpmFileSources", schemastery.Array(schemastery.Union(
		string(plugindetail.SourceJsdelivr), string(plugindetail.SourceUnpkg), string(plugindetail.SourceNpmmirror),
	)).Min(1).Default([]any{
		string(plugindetail.SourceJsdelivr), string(plugindetail.SourceUnpkg), string(plugindetail.SourceNpmmirror),
	})),
	schemastery.Field("detailGitlabHosts", schemastery.Array(schemastery.String()).Default([]any{"gitlab.com"})),
)

// Options are the decoded configuration (DSH `Config`).
type Options struct {
	// Indexes are the index URLs in display order; Settings and `setIndexes`
	// write this field without remounting the service.
	Indexes *cosmokit.Volatile `json:"indexes"`
	// FetchTimeoutMs is the deadline of an HTTP index or detail file request,
	// including its body.
	FetchTimeoutMs int64 `json:"fetchTimeoutMs"`
	// MaxBytes is the largest accepted index body in bytes.
	MaxBytes int64 `json:"maxBytes"`
	// CacheTtlMs is the lifetime of a successfully read index document, a
	// detail read result, and a repository's default-branch commit.
	CacheTtlMs int64 `json:"cacheTtlMs"`
	// DetailMaxBytes is the largest detail document in bytes.
	DetailMaxBytes int64 `json:"detailMaxBytes"`
	// DetailImageMaxBytes is the largest image beside a detail document.
	DetailImageMaxBytes int64 `json:"detailImageMaxBytes"`
	// DetailRepositoryMaxBytes is the largest amount one Git command adds to a
	// partial clone.
	DetailRepositoryMaxBytes int64 `json:"detailRepositoryMaxBytes"`
	// DetailCacheMaxBytes is the largest total size of the partial clones.
	DetailCacheMaxBytes int64 `json:"detailCacheMaxBytes"`
	// DetailCacheDir is the directory of the partial clones, relative to the
	// profile directory; "" means `.plugin-market/repositories`.
	DetailCacheDir string `json:"detailCacheDir"`
	// DetailGitTimeoutMs is the deadline of a Git index read and of each Git
	// command used to read an index or plugin details.
	DetailGitTimeoutMs int64 `json:"detailGitTimeoutMs"`
	// DetailNpmFileSources are the npm file CDNs read in order.
	DetailNpmFileSources []string `json:"detailNpmFileSources"`
	// DetailGitlabHosts are the hosts serving the GitLab repository files
	// API.
	DetailGitlabHosts []string `json:"detailGitlabHosts"`
}

// MarketPluginManager is the subset of `ctx.pluginManager` the market reads:
// the profile's bundles and version exemptions.
type MarketPluginManager interface {
	ListBundles() ([]pluginmanager.BundleInfo, error)
	ListVersionExemptions() (pluginmanager.VersionExemptions, error)
}

// settingsWriter is the subset of `ctx.settings` setIndexes writes through.
type settingsWriter interface {
	Update(ns string, patch any, expectedRevision *int) error
}

// fetchRegistry is the subset of `ctx.connection` the image route uses.
type fetchRegistry interface {
	RegisterFetch(owner cordis.Context, route connection.ConnectionFetchRoute) (func(), error)
}

// indexDocument is one fetched index document with its search state.
type indexDocument struct {
	index *pmi.MarketIndex
	// fetchedAt is in Unix milliseconds.
	fetchedAt int64
	search    *MarketSearch
}

type cachedIndex struct {
	document  *indexDocument
	expiresAt int64
}

// pendingIndex is one shared fetch in flight.
type pendingIndex struct {
	done     chan struct{}
	document *indexDocument
	err      error
}

// gitIndexReader reads a Git index file (RepositoryCache.ReadIndex).
type gitIndexReader func(ctx context.Context, repository, ref, path string, maxBytes int64) ([]byte, bool, error)

// PluginMarket fetches, validates, and caches configured market indexes, and
// annotates entries with the profile's installation facts.
type PluginMarket struct {
	ctx      cordis.Context
	config   Options
	entryID  string
	manager  MarketPluginManager
	lifetime context.Context
	abort    context.CancelCauseFunc

	repositories *RepositoryCache
	details      detailReads

	// Go-only seams: the HTTP transport of detail reads, the index request
	// (DSH `fetch(url, { redirect: 'error' })`, whose failures are rejections
	// as Node's fetch reports them), the clock, the deadline of one index
	// read, the Git index reader, the index parser, and the detail reader
	// (DSH's tests stub the global fetch, the timers, `AbortSignal.timeout`,
	// `RepositoryCache.prototype.readIndex`, the parse Worker, and
	// `DetailReader.prototype`).
	transport http.RoundTripper
	fetch     func(*http.Request) (*http.Response, error)
	now       func() int64
	deadline  func(parent context.Context, ms int64) (context.Context, context.CancelFunc)
	readIndex gitIndexReader
	parse     func(body []byte, url string) (IndexParseResult, error)

	mu      sync.Mutex
	cache   map[string]cachedIndex
	pending map[string]*pendingIndex
	errors  map[string]string
	fetches sync.WaitGroup
}

// detailReads is the DetailReader surface the service uses.
type detailReads interface {
	Read(location DetailLocation, languages []string, refresh bool) (PluginDetail, error)
	Image(id, authored string) (*DetailImage, error)
}

// marketOptions are the Go-only seams of newPluginMarket.
type marketOptions struct {
	transport http.RoundTripper
}

func defaultDeadline(parent context.Context, ms int64) (context.Context, context.CancelFunc) {
	return context.WithTimeoutCause(parent, time.Duration(ms)*time.Millisecond, timeoutReason)
}

// newPluginMarket builds the service of one plugin row: profile is the
// `profileContext` service when the row runs in a profile, entryID the row's
// Loader id ("" without one).
func newPluginMarket(ctx cordis.Context, config Options, manager MarketPluginManager, profile *appboot.ProfileContext,
	entryID string, options marketOptions) (*PluginMarket, error) {
	cacheDir := config.DetailCacheDir
	if profile != nil {
		relative := config.DetailCacheDir
		if relative == "" {
			relative = filepath.Join(".plugin-market", "repositories")
		}
		if filepath.IsAbs(relative) {
			cacheDir = filepath.Clean(relative)
		} else {
			cacheDir = filepath.Join(profile.Dir, relative)
		}
	}
	if cacheDir == "" || !filepath.IsAbs(cacheDir) {
		return nil, errors.New("plugin-market: detailCacheDir must be an absolute path when the service runs without a dsh profile")
	}
	lifetime, abort := context.WithCancelCause(context.Background())
	m := &PluginMarket{
		ctx: ctx, config: config, entryID: entryID, manager: manager, lifetime: lifetime, abort: abort,
		transport: options.transport, now: func() int64 { return time.Now().UnixMilli() }, deadline: defaultDeadline,
		parse: func(body []byte, url string) (IndexParseResult, error) { return ParseIndexBody(body, url), nil },
		cache: map[string]cachedIndex{}, pending: map[string]*pendingIndex{}, errors: map[string]string{},
	}
	m.repositories = NewRepositoryCache(RepositoryCacheOptions{
		Dir: cacheDir, MaxRepositoryBytes: config.DetailRepositoryMaxBytes, MaxCacheBytes: config.DetailCacheMaxBytes,
		// The URL forms repositories are read from, and ssh, which
		// `url.<base>.insteadOf` or the retry after a refused http(s) fetch
		// uses.
		Timeout: time.Duration(config.DetailGitTimeoutMs) * time.Millisecond, TTL: time.Duration(config.CacheTtlMs) * time.Millisecond,
		Transports: []string{"https", "http", "ssh"}, Lifetime: lifetime,
		// Bounds how far a fetch overshoots detailRepositoryMaxBytes; directory
		// walks cost little at this rate.
		SizePoll: 200 * time.Millisecond, Transport: options.transport,
	})
	m.readIndex = m.repositories.ReadIndex
	m.fetch = m.httpFetch
	m.details = NewDetailReader(DetailLimits{
		MaxDocumentBytes: config.DetailMaxBytes, MaxImageBytes: config.DetailImageMaxBytes,
		TTL: time.Duration(config.CacheTtlMs) * time.Millisecond,
	}, m.detailRepositoryOptions())
	return m, nil
}

// mount provides the service, its Remote methods, the image route, the
// volatile-update listener, and disposal.
func (m *PluginMarket) mount(ctx cordis.Context) error {
	if _, err := ctx.Provide(Key, m); err != nil {
		return err
	}
	if _, err := gateway.Register(ctx, methods...); err != nil {
		return err
	}
	if _, err := ctx.Inject([]string{connection.ServiceName}, func(scope cordis.Context) error {
		raw, ok := scope.GetNamed(connection.ServiceName)
		if !ok {
			return nil
		}
		registry, ok := raw.(fetchRegistry)
		if !ok {
			return fmt.Errorf("plugin-market: %s does not register Fetch routes", connection.ServiceName)
		}
		_, err := scope.EffectLabeled("plugin-market: "+DetailFilePath, func() cordis.Effect {
			dispose, err := registry.RegisterFetch(scope, connection.ConnectionFetchRoute{
				Path: DetailFilePath, Methods: []string{http.MethodGet}, RequestBody: connection.BodyBuffered,
				Fetch: m.serveDetailFile,
			})
			if err != nil || dispose == nil {
				return cordis.Effect{}
			}
			return cordis.Effect{cordis.CleanupOf(dispose)}
		})
		return err
	}); err != nil {
		return err
	}
	if _, err := ctx.On("loader/volatile-update", func([]cordis.Value) cordis.EventResult {
		configured := map[string]bool{}
		for _, source := range m.sources() {
			if source.err == "" {
				configured[source.url] = true
			}
		}
		m.mu.Lock()
		for url := range m.cache {
			if !configured[url] {
				delete(m.cache, url)
				delete(m.errors, url)
			}
		}
		for url := range m.errors {
			if !configured[url] {
				delete(m.cache, url)
				delete(m.errors, url)
			}
		}
		m.mu.Unlock()
		ctx.Emit(ChangedEvent)
		return cordis.Continue()
	}); err != nil {
		return err
	}
	_, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(m.dispose)}
	})
	return err
}

// setIndexesArgs are the `pluginMarket/setIndexes` parameters.
type setIndexesArgs struct {
	URLs []string `remote:"urls"`
}

// searchArgs are the `pluginMarket/search` parameters.
type searchArgs struct {
	URL   string      `remote:"url"`
	Query MarketQuery `remote:"query"`
}

// readEntryDetailArgs are the `pluginMarket/readEntryDetail` parameters.
type readEntryDetailArgs struct {
	URL      string                  `remote:"url"`
	Name     string                  `remote:"name"`
	Version  string                  `remote:"version"`
	Language string                  `remote:"language"`
	Options  *ReadEntryDetailOptions `remote:"options,optional"`
}

// pluginMarketOf resolves the market owning one `pluginMarket` invocation. The
// Gateway already refused the call when the service is absent.
func pluginMarketOf(inv *gateway.Invocation) *PluginMarket {
	return gateway.MustReceiver[*PluginMarket](inv)
}

// service is the option every `pluginMarket` method carries: the Cordis key
// checked (and resolved) at call time.
var service = gateway.WithService(ServiceName)

// methods are the market's Remote methods (`pluginMarket/listIndexes`,
// `setIndexes`, `search`, and `readEntryDetail`), as DSH's typert descriptor
// declares them, declared at package load (packages/api/gateway/static.go).
var methods = []gateway.Method{
	gateway.Unary(ServiceName, "listIndexes", func(inv *gateway.Invocation, _ struct{}) ([]MarketIndexSummary, error) {
		return pluginMarketOf(inv).ListIndexes(), nil
	}, service),
	gateway.Unary(ServiceName, "readEntryDetail", func(inv *gateway.Invocation, args readEntryDetailArgs) (PluginDetail, error) {
		return pluginMarketOf(inv).ReadEntryDetail(args.URL, args.Name, args.Version, args.Language, args.Options)
	}, service),
	gateway.Unary(ServiceName, "search", func(inv *gateway.Invocation, args searchArgs) (*MarketSearchResult, error) {
		return pluginMarketOf(inv).Search(args.URL, args.Query)
	}, service),
	gateway.Unary(ServiceName, "setIndexes", func(inv *gateway.Invocation, args setIndexesArgs) (gateway.Void, error) {
		return gateway.Void{}, pluginMarketOf(inv).SetIndexes(args.URLs)
	}, service),
}

func init() { gateway.Declare(PackageName, methods...) }

// dispose aborts reads in flight and waits for them and the clone cache.
func (m *PluginMarket) dispose() {
	m.abort(disposedReason)
	m.fetches.Wait()
	m.repositories.Settled()
}

// indexList is the configured `indexes` as written.
func (m *PluginMarket) indexList() []string {
	if m.config.Indexes == nil {
		return nil
	}
	return stringsOf(m.config.Indexes.Get())
}

func stringsOf(value any) []string {
	switch list := value.(type) {
	case []string:
		return append([]string(nil), list...)
	case []any:
		out := make([]string, 0, len(list))
		for _, item := range list {
			if text, ok := item.(string); ok {
				out = append(out, text)
			}
		}
		return out
	}
	return nil
}

// ListIndexes lists the configured index sources without fetching them:
// every source in order, with the title of its last successful read and,
// when the last read failed, its error.
func (m *PluginMarket) ListIndexes() []MarketIndexSummary {
	sources := m.sources()
	m.mu.Lock()
	defer m.mu.Unlock()
	summaries := make([]MarketIndexSummary, 0, len(sources))
	for _, source := range sources {
		summary := MarketIndexSummary{URL: source.url}
		if cached, ok := m.cache[source.url]; ok {
			title := cached.document.index.Title
			summary.Title = &title
			summary.Description = cached.document.index.Description
		}
		summary.Error = source.err
		if summary.Error == "" {
			summary.Error = m.errors[source.url]
		}
		summaries = append(summaries, summary)
	}
	return summaries
}

// SetIndexes replaces the configured index sources through Settings, without
// remounting this service. `plugin-market/changed` announces the committed
// list. A URL already configured is kept as written, so a client can add or
// remove sources beside one that ListIndexes reports as unusable. It fails
// with `plugin-market/invalid-index-url` for an invalid new URL or a repeated
// URL, and `plugin-market/settings-unavailable` without Settings or a profile
// entry.
func (m *PluginMarket) SetIndexes(urls []string) error {
	configured := map[string]bool{}
	for _, url := range m.indexList() {
		configured[url] = true
	}
	normalized := make([]string, len(urls))
	for i, url := range urls {
		if configured[url] {
			normalized[i] = url
			continue
		}
		value, err := NormalizeIndexURL(url)
		if err != nil {
			return err
		}
		normalized[i] = value
	}
	// A kept URL compares by its canonical form when it has one, so a new
	// spelling of it counts as a repeat.
	keys := make([]string, len(normalized))
	for i, url := range normalized {
		keys[i] = url
		if parsed, ok := pmi.ParseWHATWGURL(url); ok {
			keys[i] = parsed.Href()
		}
	}
	for position, url := range normalized {
		if slices.Index(keys, keys[position]) != position {
			return gateway.NewRemoteError(CodeInvalidIndexURL, "Index source listed twice: "+url,
				map[string]any{"url": url, "reason": "duplicate"})
		}
	}
	var settings settingsWriter
	if raw, ok := m.ctx.GetNamed("settings"); ok {
		settings, _ = raw.(settingsWriter)
	}
	if settings == nil || m.entryID == "" {
		return gateway.NewRemoteError(CodeSettingsUnavailable, "Index sources require the settings service and a profile entry", map[string]any{})
	}
	indexes := make([]any, len(normalized))
	for i, url := range normalized {
		indexes[i] = url
	}
	return settings.Update(m.entryID, map[string]any{"indexes": indexes}, nil)
}

// Search returns one page of the plugins of a configured index that match a
// query. Concurrent reads of a URL share one fetch; a successful document is
// reused for `cacheTtlMs` unless `refresh` is set. Matching and ordering read
// only the document; installation status and compatibility are computed for
// the returned page on every call.
func (m *PluginMarket) Search(url string, query MarketQuery) (*MarketSearchResult, error) {
	if query.Offset != math.Trunc(query.Offset) || math.Abs(query.Offset) > 9007199254740991 || query.Offset < 0 {
		return nil, gateway.NewRemoteError(CodeInvalidQuery, "offset must be a non-negative integer", map[string]any{"field": "offset", "reason": "range"})
	}
	if query.Limit != math.Trunc(query.Limit) || query.Limit < 1 || query.Limit > maxLimit {
		return nil, gateway.NewRemoteError(CodeInvalidQuery, "limit must be an integer from 1 to "+strconv.Itoa(maxLimit),
			map[string]any{"field": "limit", "reason": "range"})
	}
	document, err := m.document(url, query.Refresh, query.FetchedAt)
	if err != nil {
		return nil, err
	}
	matching := document.search.Select(MarketSelection{Text: query.Text, Category: query.Category, Labels: query.Labels, Sort: query.Sort})
	offset, limit := int(query.Offset), int(query.Limit)
	start := min(offset, len(matching))
	page := matching[start:min(start+limit, len(matching))]
	listing, err := m.annotator()
	if err != nil {
		return nil, err
	}
	entries := make([]MarketListingEntry, 0, len(page))
	for _, plugin := range page {
		entry, err := listing(plugin)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	next := offset + len(page)
	var nextOffset *int
	if next < len(matching) {
		nextOffset = &next
	}
	index := document.index
	return &MarketSearchResult{
		URL: url, Title: index.Title, Description: index.Description, Metadata: index.Metadata, FetchedAt: document.fetchedAt,
		Entries: entries, Total: len(matching), NextOffset: nextOffset,
	}, nil
}

// Entry reads one plugin of a configured index, using the cached document as
// Search does: the plugin with its default version, installation status, and
// annotated versions; nil when the index does not list it.
func (m *PluginMarket) Entry(url, name string) (*MarketListingEntry, error) {
	document, err := m.document(url, false, nil)
	if err != nil {
		return nil, err
	}
	for _, plugin := range document.index.Plugins {
		if plugin.Name != name {
			continue
		}
		listing, err := m.annotator()
		if err != nil {
			return nil, err
		}
		entry, err := listing(plugin)
		if err != nil {
			return nil, err
		}
		return &entry, nil
	}
	return nil, nil
}

// ReadEntryDetail reads the long description of one listed version of a
// plugin market entry, from the version's source: the npm file CDNs for a
// public npm version, or its pinned Git commit. The Markdown file the
// package's locale `meta.detail` names in language comes first, then the
// package's README, then the README of the entry's `repository`, or for an
// npm version without one, of its `package.json` `repository`, at the default
// branch. An npm version from another registry has no readable package files,
// so only the entry's `repository` is read.
func (m *PluginMarket) ReadEntryDetail(url, name, version, language string, options *ReadEntryDetailOptions) (PluginDetail, error) {
	languages, err := m.languages(language)
	if err != nil {
		return PluginDetail{}, err
	}
	document, err := m.document(url, false, nil)
	if err != nil {
		return PluginDetail{}, err
	}
	var plugin *pmi.MarketPlugin
	for i := range document.index.Plugins {
		if document.index.Plugins[i].Name == name {
			plugin = &document.index.Plugins[i]
			break
		}
	}
	var listed *pmi.MarketVersion
	if plugin != nil {
		for i := range plugin.Versions {
			if plugin.Versions[i].Version == version {
				listed = &plugin.Versions[i]
				break
			}
		}
	}
	if plugin == nil || listed == nil {
		return PluginDetail{}, gateway.NewRemoteError(CodeUnknownPlugin, fmt.Sprintf("%s lists no %s@%s", url, name, version),
			map[string]any{"name": name, "version": version})
	}
	var repository *RepositoryLocation
	if declared := plugin.Repository; declared != nil {
		if found, ok := RepositoryOf(declared.URL); ok {
			repository = &RepositoryLocation{RepositoryRef: found, Directory: declared.Directory}
		}
	}
	source := listed.Source
	var preferred []string
	refresh := false
	if options != nil {
		preferred, refresh = options.NpmFileSources, options.Refresh
	}
	var location DetailLocation
	switch {
	case source.Type == "git":
		ref, ok := RepositoryOf(source.URL)
		if !ok {
			// ParseMarketIndex admits only https Git URLs with an owner and a
			// project.
			return noDetail, nil
		}
		dir := source.Path
		// A repository that names the source directory itself adds nothing to
		// the source.
		if repository != nil && repository.URL == ref.URL && repository.Directory == dir {
			repository = nil
		}
		location = DetailLocation{Files: RepositoryFiles(ref, source.Commit, m.detailRepositoryOptions()), Dir: dir, Repository: repository}
	case source.Registry == "" || publicRegistries[registryHost(source.Registry)]:
		location = m.npmLocation(name, version, repository, preferred)
	default:
		location = DetailLocation{Repository: repository}
	}
	return m.readDetail(location, languages, refresh)
}

// registryHost is `new URL(registry).host`.
func registryHost(registry string) string {
	parsed, ok := pmi.ParseWHATWGURL(registry)
	if !ok {
		return ""
	}
	return parsed.Host()
}

func (m *PluginMarket) languages(language string) ([]string, error) {
	languages, err := plugindetail.LanguageChain(language)
	if err != nil {
		remote := gateway.NewRemoteError(CodeInvalidQuery, err.Error(), map[string]any{"field": "language", "reason": "format"})
		remote.Cause = err
		return nil, remote
	}
	return languages, nil
}

func (m *PluginMarket) remoteFileOptions() plugindetail.RemoteFileOptions {
	return plugindetail.RemoteFileOptions{
		Timeout: time.Duration(m.config.FetchTimeoutMs) * time.Millisecond, Lifetime: m.lifetime, Transport: m.transport,
	}
}

func (m *PluginMarket) detailRepositoryOptions() RepositoryFileOptions {
	hosts := make([]string, len(m.config.DetailGitlabHosts))
	for i, host := range m.config.DetailGitlabHosts {
		hosts[i] = strings.ToLower(host)
	}
	return RepositoryFileOptions{RemoteFileOptions: m.remoteFileOptions(), GitlabHosts: hosts, Cache: m.repositories}
}

// npmLocation is the detail location of a published npm version on the
// configured CDNs, the preferred ones first; repository nil reads the
// package's own `repository`.
func (m *PluginMarket) npmLocation(name, version string, repository *RepositoryLocation, preferred []string) DetailLocation {
	configured := make([]plugindetail.NpmFileSource, len(m.config.DetailNpmFileSources))
	for i, source := range m.config.DetailNpmFileSources {
		configured[i] = plugindetail.NpmFileSource(source)
	}
	sources := plugindetail.NpmFileSourceOrder(configured, preferred)
	return DetailLocation{
		Repository: repository, FromManifest: repository == nil,
		Files: plugindetail.NpmFiles(name, version, sources, m.remoteFileOptions()),
	}
}

func (m *PluginMarket) readDetail(location DetailLocation, languages []string, refresh bool) (PluginDetail, error) {
	detail, err := m.details.Read(location, languages, refresh)
	if err != nil {
		failure, ok := plugindetail.AsDetailFailure(err)
		if !ok {
			return PluginDetail{}, err
		}
		remote := gateway.NewRemoteError(CodeDetailUnavailable, failure.Message, map[string]any{"reason": string(failure.Reason)})
		remote.Cause = err
		return PluginDetail{}, remote
	}
	return detail, nil
}

// serveDetailFile answers `GET /api/plugin-market/detail-file?document=<id>&
// path=<destination>` with one image beside a read detail document.
func (m *PluginMarket) serveDetailFile(request *http.Request) (*connection.Response, error) {
	params := request.URL.Query()
	// Images stay cached as long as their document's result.
	cache := "private, max-age=" + strconv.FormatInt(m.config.CacheTtlMs/1000, 10)
	if !params.Has("document") || !params.Has("path") {
		return detailImageResponse(nil, plugindetail.ReasonInvalid, cache), nil
	}
	image, err := m.details.Image(params.Get("document"), params.Get("path"))
	if err != nil {
		failure, ok := plugindetail.AsDetailFailure(err)
		if !ok {
			return nil, err
		}
		return detailImageResponse(nil, failure.Reason, cache), nil
	}
	return detailImageResponse(image, "", cache), nil
}

// detailImageResponse converts the shared image response into the
// Connection response shape.
func detailImageResponse(image *plugindetail.DetailImage, failure plugindetail.DetailFailureReason, cache string) *connection.Response {
	written := plugindetail.DetailImageResponse(image, failure, cache)
	header := http.Header{}
	for name, values := range written.Header {
		header[name] = values
	}
	return &connection.Response{Status: written.Status, Header: header, Body: strings.NewReader(string(written.Body))}
}

func (m *PluginMarket) document(url string, refresh bool, fetchedAt *float64) (*indexDocument, error) {
	var source *indexSource
	for _, candidate := range m.sources() {
		if candidate.url == url {
			source = &candidate
			break
		}
	}
	if source == nil {
		return nil, gateway.NewRemoteError(CodeUnknownIndex, "Not a configured index source: "+url, map[string]any{"url": url})
	}
	if source.err != "" {
		return nil, gateway.NewRemoteError(CodeInvalidIndexURL, source.err, map[string]any{"url": url, "reason": "configured"})
	}
	m.mu.Lock()
	cached, ok := m.cache[url]
	m.mu.Unlock()
	usable := ok && (cached.expiresAt > m.now() || (fetchedAt != nil && float64(cached.document.fetchedAt) == *fetchedAt))
	if !refresh && usable {
		return cached.document, nil
	}
	return m.fetchShared(url)
}

// annotator annotates plugins with the profile's bundles and exemptions as
// they are now.
func (m *PluginMarket) annotator() (func(plugin pmi.MarketPlugin) (MarketListingEntry, error), error) {
	bundles, err := m.manager.ListBundles()
	if err != nil {
		return nil, err
	}
	exemptions, err := m.manager.ListVersionExemptions()
	if err != nil {
		return nil, err
	}
	runtimeVersion := appboot.DshRuntimeVersion
	return func(plugin pmi.MarketPlugin) (MarketListingEntry, error) {
		return listingOf(plugin, bundles, exemptions.Exemptions, runtimeVersion)
	}, nil
}

// indexSource is one configured source as written, with the refusal that
// makes it unusable ("" for a usable one).
type indexSource struct {
	url string
	err string
}

// sources are the configured sources as written, each with the refusal that
// makes it unusable. Settings and profile files can write a noncanonical
// address, so every use validates it. An unusable source is listed with its
// error and never fetched, and a repeated URL counts once.
func (m *PluginMarket) sources() []indexSource {
	seen := map[string]bool{}
	var sources []indexSource
	for _, url := range m.indexList() {
		if seen[url] {
			continue
		}
		seen[url] = true
		normalized, err := NormalizeIndexURL(url)
		switch {
		case err != nil:
			sources = append(sources, indexSource{url: url, err: err.Error()})
		case normalized == url:
			sources = append(sources, indexSource{url: url})
		default:
			sources = append(sources, indexSource{url: url, err: "Index URL is not in canonical form; use " + normalized})
		}
	}
	return sources
}

func (m *PluginMarket) configured(url string) bool {
	for _, source := range m.sources() {
		if source.url == url && source.err == "" {
			return true
		}
	}
	return false
}

func (m *PluginMarket) fetchShared(url string) (*indexDocument, error) {
	m.mu.Lock()
	pending := m.pending[url]
	if pending == nil {
		pending = &pendingIndex{done: make(chan struct{})}
		m.pending[url] = pending
		m.fetches.Add(1)
		go func() {
			defer m.fetches.Done()
			index, err := m.fetchIndex(url)
			configured := m.configured(url)
			m.mu.Lock()
			if err == nil {
				// Distinct per URL even when two fetches finish within one
				// millisecond.
				var previous int64
				if cached, ok := m.cache[url]; ok {
					previous = cached.document.fetchedAt
				}
				document := &indexDocument{index: index, fetchedAt: max(m.now(), previous+1), search: NewMarketSearch(index)}
				if configured {
					m.cache[url] = cachedIndex{document: document, expiresAt: m.now() + m.config.CacheTtlMs}
					delete(m.errors, url)
				}
				pending.document = document
			} else {
				if configured {
					m.errors[url] = err.Error()
				}
				pending.err = err
			}
			delete(m.pending, url)
			m.mu.Unlock()
			close(pending.done)
		}()
	}
	m.mu.Unlock()
	<-pending.done
	return pending.document, pending.err
}

func (m *PluginMarket) fetchIndex(url string) (*pmi.MarketIndex, error) {
	git := strings.HasPrefix(url, "git+")
	timeoutMs := m.config.FetchTimeoutMs
	if git {
		timeoutMs = m.config.DetailGitTimeoutMs
	}
	signal, cancel := m.deadline(m.lifetime, timeoutMs)
	defer cancel()
	failed := func(reason string, cause error) error {
		remote := gateway.NewRemoteError(CodeFetchFailed, "Could not fetch "+url+": "+reason, map[string]any{"url": url, "reason": reason})
		remote.Cause = cause
		return remote
	}
	var body []byte
	var err error
	if git {
		body, err = m.readGitIndex(signal, url, failed)
	} else {
		body, err = m.fetchIndexBody(signal, url, failed)
	}
	if err != nil {
		return nil, err
	}
	if m.lifetime.Err() != nil {
		cause := context.Cause(m.lifetime)
		return nil, failed(cause.Error(), cause)
	}
	result, err := m.parse(body, url)
	if err != nil {
		return nil, failed(err.Error(), err)
	}
	if result.OK {
		return result.Index, nil
	}
	return nil, gateway.NewRemoteError(CodeInvalidIndex, url+": "+result.Message,
		map[string]any{"url": url, "path": result.Path, "reason": result.Reason})
}

func (m *PluginMarket) readGitIndex(signal context.Context, url string, failed func(string, error) error) ([]byte, error) {
	source, err := pmi.ParseGitMarketIndexSource(url)
	if err != nil {
		return nil, failed("Git could not read the index file on the Host", err)
	}
	bytes, ok, err := m.readIndex(signal, source.Repository, source.Ref, source.Path, m.config.MaxBytes)
	if err != nil {
		if signal.Err() != nil {
			return nil, failed(context.Cause(signal).Error(), nil)
		}
		if failure, isFailure := err.(*plugindetail.DetailFailure); isFailure {
			switch failure.Reason {
			case plugindetail.ReasonDenied:
				return nil, failed("Git could not read the repository. Check Host Git authentication, repository permissions, and the branch or commit", nil)
			case plugindetail.ReasonGitUnavailable:
				return nil, failed("Git is unavailable on the Host", nil)
			case plugindetail.ReasonNetwork:
				return nil, failed("Git could not connect to the repository", nil)
			case plugindetail.ReasonTooLarge:
				return nil, failed("The Git index file or repository exceeds its size limit", nil)
			}
		} else if tooLarge, isTooLarge := err.(*fileTooLarge); isTooLarge && tooLarge.Reason == plugindetail.ReasonTooLarge {
			return nil, failed("The Git index file or repository exceeds its size limit", nil)
		}
		return nil, failed("Git could not read the index file on the Host", nil)
	}
	if !ok {
		return nil, failed("No regular index file at "+source.Path, nil)
	}
	return bytes, nil
}

// errUnexpectedRedirect is the cause of a refused redirect (`redirect:
// 'error'`).
var errUnexpectedRedirect = errors.New("unexpected redirect")

// httpFetch is Node's fetch with `redirect: 'error'`: a request that
// produces no response fails with `fetch failed` and the reason as its cause.
func (m *PluginMarket) httpFetch(request *http.Request) (*http.Response, error) {
	transport := m.transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	client := &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return errUnexpectedRedirect },
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, fetchError(err)
	}
	return response, nil
}

func (m *PluginMarket) fetchIndexBody(signal context.Context, url string, failed func(string, error) error) ([]byte, error) {
	request, err := http.NewRequestWithContext(signal, http.MethodGet, url, nil)
	if err != nil {
		return nil, failed(causeChainOf(err, 0), err)
	}
	request.Header.Set("Accept", "application/json")
	response, err := m.fetch(request)
	if err != nil {
		if signal.Err() != nil {
			cause := context.Cause(signal)
			return nil, failed(causeChainOf(cause, 0), cause)
		}
		return nil, failed(causeChainOf(err, 0), err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return nil, failed("HTTP "+strconv.Itoa(response.StatusCode), nil)
	}
	return m.readBody(signal, response, failed)
}

// readBody reads the whole body, refusing it as soon as it exceeds maxBytes.
func (m *PluginMarket) readBody(signal context.Context, response *http.Response, failed func(string, error) error) ([]byte, error) {
	limit := m.config.MaxBytes
	tooLarge := "body exceeds " + strconv.FormatInt(limit, 10) + " bytes"
	if declared, err := strconv.ParseFloat(response.Header.Get("Content-Length"), 64); err == nil && declared > float64(limit) {
		return nil, failed(tooLarge, nil)
	}
	var body []byte
	chunk := make([]byte, 32*1024)
	for {
		n, err := response.Body.Read(chunk)
		if n > 0 {
			if int64(len(body)+n) > limit {
				return nil, failed(tooLarge, nil)
			}
			body = append(body, chunk[:n]...)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			if signal.Err() != nil {
				cause := context.Cause(signal)
				return nil, failed(cause.Error(), cause)
			}
			return nil, failed(err.Error(), err)
		}
	}
	if body == nil {
		body = []byte{}
	}
	return body, nil
}

// fetchFailed is a request that produced no response, as Node's fetch
// reports it: `fetch failed` with the reason as its cause.
type fetchFailed struct{ cause error }

func (e *fetchFailed) Error() string { return "fetch failed" }
func (e *fetchFailed) Unwrap() error { return e.cause }

// fetchError is the request failure of err without Go's request prefix.
func fetchError(err error) error {
	var urlErr interface {
		Unwrap() error
		Timeout() bool
	}
	if errors.As(err, &urlErr) {
		return &fetchFailed{cause: urlErr.Unwrap()}
	}
	return err
}

// causeChainOf is a rejection with its cause chain: a fetch failure is a
// bare `fetch failed` whose reason is its cause. A Go error that already
// spells its cause after `: ` is not repeated.
func causeChainOf(err error, depth int) string {
	cause := errors.Unwrap(err)
	if cause != nil && depth < maxCauses {
		own := err.Error()
		own = strings.TrimSuffix(own, ": "+cause.Error())
		return own + ": " + causeChainOf(cause, depth+1)
	}
	return err.Error()
}

func listingOf(plugin pmi.MarketPlugin, bundles []pluginmanager.BundleInfo, exemptions map[string][]string, runtimeVersion string) (MarketListingEntry, error) {
	var bundle *pluginmanager.BundleInfo
	for i := range bundles {
		if bundles[i].Name == plugin.Name {
			bundle = &bundles[i]
			break
		}
	}
	// A Git copy updates only to another commit of the repository directory
	// it came from.
	origin := ""
	if bundle != nil && bundle.Update == "git" && bundle.Source != "" {
		origin = pluginmanager.PinnedGitOrigin(bundle.Source)
	}
	installedVersion := ""
	if bundle != nil {
		installedVersion = bundle.Version
	}
	versions := make([]MarketListingVersion, 0, len(plugin.Versions))
	for _, version := range plugin.Versions {
		install := pmi.MarketInstallTargetOf(plugin.Name, version)
		update := false
		if origin != "" && installedVersion != "" {
			newer, err := pmi.SemverGt(version.Version, installedVersion)
			if err != nil {
				return MarketListingEntry{}, err
			}
			update = newer && pluginmanager.PinnedGitOrigin(install.Spec) == origin
		}
		compatibility, err := compatibilityOf(plugin.Name, version, exemptions, runtimeVersion)
		if err != nil {
			return MarketListingEntry{}, err
		}
		versions = append(versions, MarketListingVersion{MarketVersion: version, Install: install, Compatibility: compatibility, Update: update})
	}
	stable := false
	for _, version := range plugin.Versions {
		if !pmi.SemverPrerelease(version.Version) {
			stable = true
		}
	}
	defaultVersion := ""
	for _, version := range versions {
		if version.Compatibility.Compatible && (!stable || !pmi.SemverPrerelease(version.Version)) {
			defaultVersion = version.Version
			break
		}
	}
	// ParseMarketIndex guarantees a non-empty version list.
	measured := defaultVersion
	if measured == "" && len(versions) > 0 {
		measured = versions[0].Version
	}
	installation, err := installationOf(bundle, measured)
	if err != nil {
		return MarketListingEntry{}, err
	}
	return MarketListingEntry{
		Name: plugin.Name, Title: plugin.Title, Description: plugin.Description, Icon: plugin.Icon, Author: plugin.Author,
		Homepage: plugin.Homepage, Repository: plugin.Repository, Metadata: plugin.Metadata,
		Versions: versions, DefaultVersion: defaultVersion, Installation: installation,
	}, nil
}

func installationOf(bundle *pluginmanager.BundleInfo, version string) (MarketInstallation, error) {
	// An on-demand catalog entry is listed before the profile installs it.
	if bundle == nil || (!bundle.Installed && bundle.Availability != "installation") {
		return MarketInstallation{Status: StatusNotInstalled}, nil
	}
	if !bundle.Installed {
		return MarketInstallation{Status: StatusProvided, InstalledVersion: bundle.Version}, nil
	}
	if bundle.Version == "" {
		return MarketInstallation{Status: StatusDifferentVersion}, nil
	}
	installedVersion := bundle.Version
	if installedVersion == version {
		return MarketInstallation{Status: StatusInstalled, InstalledVersion: installedVersion}, nil
	}
	newer := false
	if pmi.SemverValid(installedVersion) {
		gt, err := pmi.SemverGt(version, installedVersion)
		if err != nil {
			return MarketInstallation{}, err
		}
		newer = gt
	}
	status := StatusDifferentVersion
	if newer {
		status = StatusUpdateAvailable
	}
	return MarketInstallation{Status: status, InstalledVersion: installedVersion}, nil
}

func compatibilityOf(name string, version pmi.MarketVersion, exemptions map[string][]string, runtimeVersion string) (MarketCompatibility, error) {
	manifest := map[string]any{"name": name, "version": version.Version}
	if version.Engines.Dsh != "" {
		manifest["engines"] = map[string]any{"dsh": version.Engines.Dsh}
	}
	issue, err := appboot.EvaluatePluginCompatibility(manifest, exemptions, runtimeVersion)
	if err != nil {
		return MarketCompatibility{}, err
	}
	if issue == nil {
		return MarketCompatibility{Compatible: true}, nil
	}
	return MarketCompatibility{RuntimeVersion: issue.RuntimeVersion, Requirements: issue.Requirements, Exempted: issue.Exempted}, nil
}

// Plugin is the `@deepseek-ai/dsh-plugin-market` Loader row.
type Plugin struct {
	entry *loader.Entry
	// transport is the Go-only HTTP seam of tests.
	transport http.RoundTripper
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return PackageName }

// Inject implements cordis.PluginInjector.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// BindEntry implements loader.EntryAware: setIndexes writes through Settings
// under this row's id (DSH `ctx.fiber.entry?.options.id`).
func (p *Plugin) BindEntry(entry *loader.Entry) { p.entry = entry }

// Activate implements cordis.Plugin.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var options Options
	if err := schemastery.Decode(value, &options); err != nil {
		return err
	}
	raw, ok := ctx.GetNamed(pluginmanager.ServiceName)
	if !ok {
		return fmt.Errorf("plugin-market: the %s service is not available", pluginmanager.ServiceName)
	}
	manager, ok := raw.(MarketPluginManager)
	if !ok {
		return fmt.Errorf("plugin-market: %s does not list bundles", pluginmanager.ServiceName)
	}
	profile, _ := ctx.Get(appboot.ProfileContextKey)
	entryID := ""
	if p.entry != nil {
		entryID = p.entry.LocalID()
	}
	market, err := newPluginMarket(ctx, options, manager, profile, entryID, marketOptions{transport: p.transport})
	if err != nil {
		return err
	}
	return market.mount(ctx)
}
