// Port of DSH packages/skill/skill-filesystem/src/index.ts.
//
// Local filesystem skill provider. This package is one implementation of the
// `ctx.skills` provider registry. It discovers directory-bundle and flat
// Markdown skills from project, custom, and user roots, parses YAML
// frontmatter, and loads bodies through `ctx.fs` when a filesystem service is
// present.

package skillfilesystem

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"
	"gopkg.in/yaml.v3"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/skill/skill"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

const (
	projectDshRank                   = 100
	projectAgentsRank                = 200
	customRank                       = 300
	userDshRank                      = 400
	userAgentsRank                   = 500
	defaultWatchStabilityThresholdMs = 200
	defaultWatchPollIntervalMs       = 100
	defaultWatchMaxProjects          = 128
)

// Name is the Cordis plugin identity.
const Name = "skill-filesystem"

// BundledSkillDirEnv names the bundled skill root used when default roots
// are included and no bundledSkillDir is configured.
const BundledSkillDirEnv = "DSH_BUNDLED_SKILL_DIR"

// Config is the local filesystem skill provider configuration.
type Config struct {
	// ProviderName is the unique provider name. Defaults to `filesystem`.
	ProviderName string `json:"providerName"`
	// IncludeDefaultRoots says whether project and user roots are included around custom roots.
	IncludeDefaultRoots bool `json:"includeDefaultRoots"`
	// DshHome is the harness config root ("" = home-paths default).
	DshHome string `json:"dshHome,omitempty"`
	// AgentsHome is the shared agent config root ("" = home-paths default).
	AgentsHome string `json:"agentsHome,omitempty"`
	// CustomSkillDirs are scanned after project roots and before user roots.
	CustomSkillDirs []string `json:"customSkillDirs"`
	// Watch says whether host-local skill roots are watched for catalog changes.
	Watch bool `json:"watch"`
	// WatchUsePolling uses polling instead of native filesystem events.
	WatchUsePolling bool `json:"watchUsePolling"`
	// WatchStabilityThresholdMs a changed skill entry must remain stable before it is observed.
	WatchStabilityThresholdMs float64 `json:"watchStabilityThresholdMs"`
	// WatchPollIntervalMs is the time between stability or polling probes.
	WatchPollIntervalMs float64 `json:"watchPollIntervalMs"`
	// WatchMaxProjects is the maximum distinct project roots whose skill directories remain watched.
	WatchMaxProjects float64 `json:"watchMaxProjects"`
	// WatchFollowSymlinks says whether watched symbolic links follow their target files.
	WatchFollowSymlinks bool `json:"watchFollowSymlinks"`
	// BundledSkillDir is the bundled skill root; nil defaults to
	// $DSH_BUNDLED_SKILL_DIR when default roots are included, otherwise none.
	BundledSkillDir *string `json:"bundledSkillDir,omitempty"`
}

// ConfigSchema is the DSH `Config` schema.
var ConfigSchema = schemastery.Object(
	schemastery.Field("providerName", schemastery.String().Min(1).Default("filesystem")),
	schemastery.Field("includeDefaultRoots", schemastery.Boolean().Default(true)),
	schemastery.Field("dshHome", schemastery.String()),
	schemastery.Field("agentsHome", schemastery.String()),
	schemastery.Field("customSkillDirs", schemastery.Array(schemastery.String()).Default([]any{})),
	schemastery.Field("watch", schemastery.Boolean().Default(true)),
	schemastery.Field("watchUsePolling", schemastery.Boolean().Default(false)),
	schemastery.Field("watchStabilityThresholdMs", schemastery.Number().Default(float64(defaultWatchStabilityThresholdMs))),
	schemastery.Field("watchPollIntervalMs", schemastery.Number().Default(float64(defaultWatchPollIntervalMs))),
	schemastery.Field("watchMaxProjects", schemastery.Number().Default(float64(defaultWatchMaxProjects))),
	schemastery.Field("watchFollowSymlinks", schemastery.Boolean().Default(true)),
	schemastery.Field("bundledSkillDir", schemastery.String()),
)

type skillRoot struct {
	path        string
	source      skill.SkillSource
	rank        float64
	skipSystem  bool
	projectRoot string
	trustedHost bool
}

type skillRootEntry struct {
	name string
	kind string // directory | file | other
	path string
}

type skillText struct {
	path    string
	content string
}

type parsedSkill struct {
	skillText
	name        string
	description string
	whenToUse   string
	invocation  skill.SkillInvocationPolicy
	metadata    map[string]any
}

// LocalLocator is the provider-owned candidate locator.
type LocalLocator struct {
	Path      string
	Directory string
}

// MutationActor is the `fs/observed` actor shape this provider reads: DSH
// checks `actor.name` for the `edit` and `write` tools.
type MutationActor interface {
	ToolName() string
}

// Plugin is the Loader row `@deepseek-ai/dsh-skill-filesystem` (inject `skills`).
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject implements cordis.Plugin.
func (Plugin) Inject() []string { return []string{skill.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers the local filesystem skill provider on `ctx.skills`.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	return Apply(ctx, config)
}

// Apply is DSH `apply(ctx, config)` over a resolved config.
func Apply(ctx cordis.Context, config Config) error {
	registry, err := cordis.Require(ctx, skill.Key)
	if err != nil {
		return err
	}
	var provider *FileSystemSkillProvider
	if _, err := registry.RegisterProvider(ctx, func(control skill.SkillProviderControl) (skill.SkillProvider, error) {
		created, err := NewFileSystemSkillProvider(ctx, control, config)
		if err != nil {
			return nil, err
		}
		provider = created
		return created, nil
	}); err != nil {
		return err
	}
	if _, err := ctx.EffectLabeled("skill-filesystem watcher", func() cordis.Effect {
		return cordis.Effect{func() {
			if provider != nil {
				provider.Dispose()
			}
		}}
	}); err != nil {
		return err
	}
	_, err = dshfs.OnObserved(ctx, func(target dshfs.FsTarget, _ dshfs.FsObservation, actor any) {
		if mutationToolName(actor) == "" || provider == nil {
			return
		}
		provider.ObserveHostMutation(target.DisplayPath)
	})
	return err
}

// FileSystemSkillProvider maps local project/user skill roots into `ctx.skills`.
type FileSystemSkillProvider struct {
	ctx                 cordis.Context
	name                string
	includeDefaultRoots bool
	dshHome             string
	agentsHome          string
	customSkillDirs     []string
	watchManager        *skillWatchManager
	bundledSkillDir     string
	hasBundledSkillDir  bool

	disposeOnce sync.Once
	disposed    chan struct{}
	stopAbort   func() bool
}

// NewFileSystemSkillProvider builds the provider for one registration.
func NewFileSystemSkillProvider(ctx cordis.Context, control skill.SkillProviderControl, config Config) (*FileSystemSkillProvider, error) {
	watch, err := resolveWatchConfig(config)
	if err != nil {
		return nil, err
	}
	name := config.ProviderName
	if name == "" {
		name = "filesystem"
	}
	p := &FileSystemSkillProvider{
		ctx:                 ctx,
		name:                name,
		includeDefaultRoots: config.IncludeDefaultRoots,
		dshHome:             homepaths.ResolveDshHome(config.DshHome, nil),
		agentsHome:          homepaths.ResolveAgentsHome(config.AgentsHome, nil),
		disposed:            make(chan struct{}),
	}
	for _, root := range config.CustomSkillDirs {
		p.customSkillDirs = append(p.customSkillDirs, resolvePath(root))
	}
	invalidate := control.Invalidate
	if invalidate == nil {
		invalidate = func() {}
	}
	p.watchManager = newSkillWatchManager(ctx, invalidate, watch)
	if control.Signal != nil {
		p.stopAbort = context.AfterFunc(control.Signal, func() { p.Dispose() })
	}
	// The environment bundled root is a default root: an isolated provider
	// must see only its explicit roots, or every such provider would
	// re-discover the app's bundled skills under its own provider name.
	if config.BundledSkillDir != nil {
		p.bundledSkillDir, p.hasBundledSkillDir = resolvePath(*config.BundledSkillDir), true
	} else if config.IncludeDefaultRoots {
		if value, ok := os.LookupEnv(BundledSkillDirEnv); ok {
			p.bundledSkillDir, p.hasBundledSkillDir = resolvePath(value), true
		}
	}
	return p, nil
}

// Name implements skill.SkillProvider.
func (p *FileSystemSkillProvider) Name() string { return p.name }

func (p *FileSystemSkillProvider) isDisposed() bool {
	select {
	case <-p.disposed:
		return true
	default:
		return false
	}
}

// List discovers local skill summaries for a cwd-sensitive workspace. Failed
// roots are logged and omitted; root or watcher failures make the
// observation incomplete.
func (p *FileSystemSkillProvider) List(options skill.SkillLookupOptions) (skill.SkillProviderObservation, error) {
	roots := p.roots(options.Cwd)
	complete := true
	if err := p.watchManager.observeRoots(roots); err != nil {
		if p.isDisposed() {
			return skill.SkillProviderObservation{}, err
		}
		complete = false
	}
	candidates := []skill.SkillCandidate{}
	for _, root := range roots {
		if err := throwIfAborted(options.Signal); err != nil {
			return skill.SkillProviderObservation{}, err
		}
		discovered, err := discoverRoot(root, p.ctx, p.name)
		if abort := throwIfAborted(options.Signal); abort != nil {
			return skill.SkillProviderObservation{}, abort
		}
		if err != nil {
			complete = false
			p.ctx.Logger().Warn(fmt.Sprintf(`skill root "%s" skipped: %s. Other roots remain available; check this directory's permissions and symlinks. Discovery retries on the next lookup.`, root.path, errorMessage(err)), nil)
			continue
		}
		candidates = append(candidates, discovered...)
	}
	return skill.SkillProviderObservation{Candidates: candidates, Complete: complete}, nil
}

// Get loads a complete local skill body from the candidate's file locator;
// nil when the file disappeared.
func (p *FileSystemSkillProvider) Get(candidate skill.SkillCandidate, options skill.SkillLookupOptions) (*skill.SkillDefinition, error) {
	locator, _ := candidate.Locator.(LocalLocator)
	parsed, err := parseSkillFile(locator.Path, p.ctx, options.Signal, candidate.Source == "bundled")
	if err != nil || parsed == nil {
		return nil, err
	}
	return &skill.SkillDefinition{
		SkillSummary: skill.SkillSummary{
			Name:         parsed.name,
			Description:  parsed.description,
			WhenToUse:    parsed.whenToUse,
			Invocation:   parsed.invocation,
			Source:       candidate.Source,
			Provider:     p.name,
			ResourceBase: &skill.SkillResourceBase{Kind: "directory", Path: locator.Directory},
			Path:         parsed.path,
		},
		Metadata: parsed.metadata,
		Content:  parsed.content,
	}, nil
}

// ObserveHostMutation invalidates this provider synchronously after a
// first-party filesystem mutation of a host display path.
func (p *FileSystemSkillProvider) ObserveHostMutation(path string) {
	p.watchManager.observeHostMutation(path)
}

// Dispose closes every host watcher and contains late filesystem callbacks;
// it returns once every watcher reached quiescence. Repeated calls share the
// first disposal.
func (p *FileSystemSkillProvider) Dispose() {
	p.disposeOnce.Do(func() {
		close(p.disposed)
		p.watchManager.dispose()
	})
	<-p.disposed
	p.watchManager.waitDisposed()
}

func (p *FileSystemSkillProvider) roots(cwd string) []skillRoot {
	var roots []skillRoot
	if p.includeDefaultRoots && cwd != "" {
		projectRoot := findProjectRoot(resolvePath(cwd), optionalFileSystem(p.ctx))
		roots = append(roots,
			skillRoot{path: filepath.Join(projectRoot, ".dsh", "skills"), source: "project-dsh", rank: projectDshRank, projectRoot: projectRoot},
			skillRoot{path: filepath.Join(projectRoot, ".agents", "skills"), source: "project-agents", rank: projectAgentsRank, projectRoot: projectRoot},
		)
	}
	for _, path := range p.customSkillDirs {
		roots = append(roots, skillRoot{path: path, source: "custom", rank: customRank})
	}
	if p.includeDefaultRoots {
		roots = append(roots,
			skillRoot{path: filepath.Join(p.dshHome, "skills"), source: "user-dsh", rank: userDshRank, skipSystem: true},
			skillRoot{path: filepath.Join(p.agentsHome, "skills"), source: "user-agents", rank: userAgentsRank},
		)
	}
	if p.hasBundledSkillDir {
		roots = append(roots, skillRoot{path: p.bundledSkillDir, source: "bundled", rank: skill.BUNDLED_SKILL_RANK, trustedHost: true})
	}
	return roots
}

// --- discovery ---

func resolvePath(path string) string {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	return absolute
}

func mutationToolName(actor any) string {
	named, ok := actor.(MutationActor)
	if !ok {
		return ""
	}
	if value := named.ToolName(); value == "edit" || value == "write" {
		return value
	}
	return ""
}

func throwIfAborted(signal context.Context) error {
	if signal != nil && signal.Err() != nil {
		return context.Cause(signal)
	}
	return nil
}

func signalContext(signal context.Context) context.Context {
	if signal == nil {
		return context.Background()
	}
	return signal
}

func hasErrorCode(err error, code string) bool {
	if actual, ok := dsherror.CodeOf(err); ok && actual == code {
		return true
	}
	var coded interface{ ErrnoCode() string }
	return errors.As(err, &coded) && coded.ErrnoCode() == code
}

func isAbsentPathError(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) || hasErrorCode(err, "ENOENT") || hasErrorCode(err, "ENOTDIR")
}

func isAbsentSkillPathError(err error) bool {
	return isAbsentPathError(err) || hasErrorCode(err, "FS_NOT_FOUND") || hasErrorCode(err, "FS_NOT_DIRECTORY")
}

var (
	collatorMu sync.Mutex
	collator   = collate.New(language.Und)
)

// localeCompare is `String.prototype.localeCompare` (ICU root collation).
func localeCompare(a, b string) int {
	collatorMu.Lock()
	defer collatorMu.Unlock()
	return collator.CompareString(a, b)
}

func discoverRoot(root skillRoot, ctx cordis.Context, provider string) ([]skill.SkillCandidate, error) {
	var skills []skill.SkillCandidate
	entries, err := listSkillRootEntries(root, ctx)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(entries, func(a, b skillRootEntry) int { return localeCompare(a.name, b.name) })
	for _, entry := range entries {
		if root.skipSystem && entry.name == ".system" {
			continue
		}
		var locator LocalLocator
		switch {
		case entry.kind == "directory":
			locator = LocalLocator{Path: filepath.Join(entry.path, "SKILL.md"), Directory: entry.path}
		case entry.kind == "file" && strings.HasSuffix(entry.name, ".md"):
			locator = LocalLocator{Path: entry.path, Directory: root.path}
		default:
			continue
		}
		parsed, err := parseSkillFile(locator.Path, ctx, nil, root.trustedHost)
		if err != nil {
			return nil, err
		}
		if parsed == nil {
			continue
		}
		skills = append(skills, skill.SkillCandidate{
			SkillSummary: skill.SkillSummary{
				Name:         parsed.name,
				Description:  parsed.description,
				WhenToUse:    parsed.whenToUse,
				Invocation:   parsed.invocation,
				Provider:     provider,
				Source:       root.source,
				ResourceBase: &skill.SkillResourceBase{Kind: "directory", Path: locator.Directory},
				Path:         parsed.path,
			},
			Rank:     root.rank,
			Locator:  locator,
			Metadata: parsed.metadata,
		})
	}
	return skills, nil
}

func optionalFileSystem(ctx cordis.Context) dshfs.FileSystem {
	fs, ok := cordis.Get(ctx, dshfs.Key)
	if !ok {
		return nil
	}
	return fs
}

func listSkillRootEntries(root skillRoot, ctx cordis.Context) ([]skillRootEntry, error) {
	if fs := optionalFileSystem(ctx); fs != nil && !root.trustedHost {
		return listSkillRootEntriesFromFileSystem(root, fs)
	}
	return listSkillRootEntriesFromNode(root, ctx)
}

func listSkillRootEntriesFromFileSystem(root skillRoot, fs dshfs.FileSystem) ([]skillRootEntry, error) {
	background := context.Background()
	target, err := fs.Resolve(background, root.path, dshfs.ResolveOptions{})
	var entries []dshfs.FsDirEntry
	if err == nil {
		entries, err = fs.ListDir(background, target)
	}
	if err != nil {
		if isAbsentSkillPathError(err) {
			return nil, nil
		}
		return nil, err
	}
	result := make([]skillRootEntry, 0, len(entries))
	for _, entry := range entries {
		result = append(result, skillRootEntry{name: entry.Name, kind: entry.Type, path: entry.Target.DisplayPath})
	}
	return result, nil
}

func listSkillRootEntriesFromNode(root skillRoot, ctx cordis.Context) ([]skillRootEntry, error) {
	entries, err := os.ReadDir(root.path)
	if err != nil {
		if isAbsentSkillPathError(err) {
			return nil, nil
		}
		return nil, err
	}
	result := make([]skillRootEntry, 0, len(entries))
	for _, entry := range entries {
		path := filepath.Join(root.path, entry.Name())
		kind := nodeEntryKind(path, entry, ctx)
		if kind == "" {
			kind = "other"
		}
		result = append(result, skillRootEntry{name: entry.Name(), kind: kind, path: path})
	}
	return result, nil
}

func nodeEntryKind(fullPath string, entry os.DirEntry, ctx cordis.Context) string {
	mode := entry.Type()
	switch {
	case mode.IsDir():
		return "directory"
	case mode.IsRegular():
		return "file"
	case mode&fs.ModeSymlink == 0:
		return ""
	}
	info, err := os.Stat(fullPath)
	if err != nil {
		ctx.Logger().Warn(fmt.Sprintf("skill entry %s ignored: failed to follow symbolic link: %s", fullPath, errorMessage(err)), nil)
		return ""
	}
	if info.IsDir() {
		return "directory"
	}
	if info.Mode().IsRegular() {
		return "file"
	}
	return ""
}

func parseSkillFile(path string, ctx cordis.Context, signal context.Context, trustedHost bool) (*parsedSkill, error) {
	raw, err := readSkillText(ctx, path, signal, trustedHost)
	if abort := throwIfAborted(signal); abort != nil {
		return nil, abort
	}
	if err != nil || raw == nil {
		return nil, err
	}
	logger := ctx.Logger()
	data, body, found, err := parseFrontmatter(raw.content)
	if err != nil {
		logger.Warn(fmt.Sprintf("skill file %s ignored: invalid YAML frontmatter: %s", path, errorMessage(err)), nil)
		return nil, nil
	}
	if !found {
		logger.Warn(fmt.Sprintf("skill file %s ignored: missing YAML frontmatter", path), nil)
		return nil, nil
	}
	name := stringField(data, "name")
	description := stringField(data, "description")
	if name == "" || description == "" {
		logger.Warn(fmt.Sprintf("skill file %s ignored: frontmatter requires name and description", path), nil)
		return nil, nil
	}
	if !skill.IsSkillName(name) {
		logger.Warn(fmt.Sprintf(`skill file %s ignored: invalid skill name "%s"`, path, name), nil)
		return nil, nil
	}
	invocation, err := parseInvocationPolicy(data)
	if err != nil {
		logger.Warn(fmt.Sprintf("skill file %s ignored: invalid invocation frontmatter: %s", path, errorMessage(err)), nil)
		return nil, nil
	}
	parsed := &parsedSkill{
		skillText:   skillText{path: raw.path, content: strings.TrimSpace(body)},
		name:        name,
		description: description,
		whenToUse:   stringField(data, "whenToUse"),
		invocation:  invocation,
	}
	if metadata, ok := data["metadata"].(map[string]any); ok {
		parsed.metadata = metadata
	}
	return parsed, nil
}

func readSkillText(ctx cordis.Context, path string, signal context.Context, trustedHost bool) (*skillText, error) {
	if err := throwIfAborted(signal); err != nil {
		return nil, err
	}
	if fs := optionalFileSystem(ctx); fs != nil && !trustedHost {
		return readSkillTextFromFileSystem(ctx, fs, path, signal)
	}
	resolved, err := filepath.EvalSymlinks(path)
	var content []byte
	if err == nil {
		content, err = os.ReadFile(resolved)
	}
	if err != nil {
		if abort := throwIfAborted(signal); abort != nil {
			return nil, abort
		}
		if isAbsentSkillPathError(err) {
			return nil, nil
		}
		return nil, skill.NewSkillError(fmt.Sprintf("failed to read skill file %s: %s", path, errorMessage(err)), skill.SKILL_READ_FAILED, err)
	}
	return &skillText{path: resolved, content: strings.ToValidUTF8(string(content), "�")}, nil
}

func readSkillTextFromFileSystem(ctx cordis.Context, fs dshfs.FileSystem, path string, signal context.Context) (*skillText, error) {
	// A missing or temporarily inaccessible skill file is not fatal to discovery.
	if err := throwIfAborted(signal); err != nil {
		return nil, err
	}
	c := signalContext(signal)
	target, err := fs.Resolve(c, path, dshfs.ResolveOptions{})
	if err != nil {
		if isAbsentSkillPathError(err) {
			return nil, nil
		}
		return nil, err
	}
	if err := throwIfAborted(signal); err != nil {
		return nil, err
	}
	info, err := fs.Stat(c, target)
	if err != nil {
		if abort := throwIfAborted(signal); abort != nil {
			return nil, abort
		}
		if isAbsentSkillPathError(err) {
			return nil, nil
		}
		return nil, err
	}
	if info == nil || info.Type != "file" {
		return nil, nil
	}
	content, err := fs.ReadText(c, target)
	if err != nil {
		if abort := throwIfAborted(signal); abort != nil {
			return nil, abort
		}
		if isAbsentSkillPathError(err) {
			return nil, nil
		}
		if !hasErrorCode(err, "FS_NOT_TEXT") {
			return nil, err
		}
		ctx.Logger().Warn(fmt.Sprintf("skill file %s ignored: failed to read text file at %s: %s", path, target.DisplayPath, errorMessage(err)), nil)
		return nil, nil
	}
	return &skillText{path: fs.ProcessPath(target), content: content}, nil
}

// --- frontmatter ---

func parseFrontmatter(raw string) (data map[string]any, body string, found bool, err error) {
	firstLineEnd := strings.IndexByte(raw, '\n')
	if firstLineEnd < 0 {
		return nil, "", false, nil
	}
	if strings.TrimSuffix(raw[:firstLineEnd], "\r") != "---" {
		return nil, "", false, nil
	}
	start := firstLineEnd + 1
	closingStart, bodyStart, ok := findClosingFrontmatter(raw, start)
	if !ok {
		return nil, "", false, nil
	}
	var parsed any
	if err := yaml.Unmarshal([]byte(raw[start:closingStart]), &parsed); err != nil {
		return nil, "", false, &namedError{name: "YAMLParseError", message: err.Error()}
	}
	object, ok := normalizeYAML(parsed).(map[string]any)
	if !ok {
		return nil, "", false, nil
	}
	return object, raw[bodyStart:], true, nil
}

func findClosingFrontmatter(raw string, start int) (int, int, bool) {
	lineStart := start
	for lineStart <= len(raw) {
		nextNewline := strings.IndexByte(raw[lineStart:], '\n')
		lineEnd := len(raw)
		if nextNewline >= 0 {
			nextNewline += lineStart
			lineEnd = nextNewline
		}
		if strings.TrimSuffix(raw[lineStart:lineEnd], "\r") == "---" {
			if nextNewline < 0 {
				return lineStart, len(raw), true
			}
			return lineStart, nextNewline + 1, true
		}
		if nextNewline < 0 {
			return 0, 0, false
		}
		lineStart = nextNewline + 1
	}
	return 0, 0, false
}

// normalizeYAML turns yaml.v3's non-string-keyed maps into JS-object shaped
// maps (keys stringified), recursively.
func normalizeYAML(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		for key, item := range typed {
			typed[key] = normalizeYAML(item)
		}
		return typed
	case map[any]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			out[fmt.Sprint(key)] = normalizeYAML(item)
		}
		return out
	case []any:
		for i, item := range typed {
			typed[i] = normalizeYAML(item)
		}
		return typed
	}
	return value
}

func stringField(data map[string]any, key string) string {
	value, _ := data[key].(string)
	return value
}

func parseInvocationPolicy(data map[string]any) (skill.SkillInvocationPolicy, error) {
	for _, legacy := range [][2]string{
		{"disableModelInvocation", "disable-model-invocation"},
		{"modelInvocable", "disable-model-invocation"},
		{"userInvocable", "user-invocable"},
	} {
		if _, ok := data[legacy[0]]; ok {
			return skill.SkillInvocationPolicy{}, &namedError{name: "Error", message: fmt.Sprintf(`frontmatter field "%s" is unsupported; use "%s"`, legacy[0], legacy[1])}
		}
	}
	disableModelInvocation, err := frontmatterBoolean(data, "disable-model-invocation")
	if err != nil {
		return skill.SkillInvocationPolicy{}, err
	}
	userInvocable, err := frontmatterBoolean(data, "user-invocable")
	if err != nil {
		return skill.SkillInvocationPolicy{}, err
	}
	return skill.SkillInvocationPolicy{
		ModelInvocable: disableModelInvocation == nil || !*disableModelInvocation,
		UserInvocable:  userInvocable == nil || *userInvocable,
	}, nil
}

func frontmatterBoolean(data map[string]any, key string) (*bool, error) {
	value, ok := data[key]
	if !ok {
		return nil, nil
	}
	yes, no := true, false
	switch typed := value.(type) {
	case bool:
		return &typed, nil
	case int:
		if typed == 1 {
			return &yes, nil
		}
		if typed == 0 {
			return &no, nil
		}
	case float64:
		if typed == 1 {
			return &yes, nil
		}
		if typed == 0 {
			return &no, nil
		}
	case string:
		switch strings.ToLower(typed) {
		case "1", "true", "yes", "on":
			return &yes, nil
		case "0", "false", "no", "off":
			return &no, nil
		}
	}
	return nil, &namedError{name: "TypeError", message: fmt.Sprintf(`frontmatter field "%s" must be a boolean`, key)}
}

// --- project root ---

func findProjectRoot(cwd string, fs dshfs.FileSystem) string {
	current := cwd
	for {
		if pathExists(filepath.Join(current, ".git"), fs) {
			return current
		}
		parent := filepath.Dir(current)
		if parent == current {
			return cwd
		}
		current = parent
	}
}

func pathExists(path string, fs dshfs.FileSystem) bool {
	if fs != nil {
		background := context.Background()
		// A backend may reject or hide this candidate, and transient stat
		// failures make only this git-root candidate unusable.
		target, err := fs.Resolve(background, path, dshfs.ResolveOptions{})
		if err != nil {
			return false
		}
		info, err := fs.Stat(background, target)
		return err == nil && info != nil
	}
	_, err := os.Stat(path)
	return err == nil
}

// --- errors ---

type namedError struct {
	name    string
	message string
}

func (e *namedError) Error() string     { return e.message }
func (e *namedError) ErrorName() string { return e.name }

// errorMessage renders an error the way JS String(error) does (`<name>: <message>`).
func errorMessage(err error) string {
	name := "Error"
	var named interface{ ErrorName() string }
	if errors.As(err, &named) && named.ErrorName() != "" {
		name = named.ErrorName()
	}
	return name + ": " + err.Error()
}
