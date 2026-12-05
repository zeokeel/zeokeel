// Port of DSH packages/context/file-reference-local/src/index.ts.
//
// Local-filesystem implementation of `ctx.fileReferences`.

package filereferencelocal

import (
	"context"
	"errors"
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	filereference "github.com/zeokeel/zeokeel/packages/context/file-reference"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

const maxSafeInteger = 1<<53 - 1

// PromptSectionName is the system-prompt section this service contributes
// to every agent.
const PromptSectionName = "context:file-reference"

// promptRetirement is the literal retirement notice of the section.
const promptRetirement = "The instructions for context:file-reference no longer apply."

// Config is the local file-reference discovery configuration (DSH `Config`).
type Config struct {
	// MaxResults is the maximum ranked candidates returned for one query.
	MaxResults *float64 `json:"maxResults"`
	// MaxEntries is the maximum indexed files and directories per agent workspace.
	MaxEntries *float64 `json:"maxEntries"`
	// ExcludedDirectories are directory basenames never traversed or offered.
	ExcludedDirectories []string `json:"excludedDirectories"`
}

func defaultExclusions() []any {
	out := make([]any, len(DEFAULT_FILE_SEARCH_EXCLUDED_DIRECTORIES))
	for i, name := range DEFAULT_FILE_SEARCH_EXCLUDED_DIRECTORIES {
		out[i] = name
	}
	return out
}

// ConfigSchema is DSH `LocalFileReferenceService.Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("maxResults", schemastery.Number().Step(1).Min(1).Default(DEFAULT_FILE_SEARCH_MAX_RESULTS)),
	schemastery.Field("maxEntries", schemastery.Number().Step(1).Min(1).Default(DEFAULT_FILE_SEARCH_MAX_ENTRIES)),
	schemastery.Field("excludedDirectories", schemastery.Array(schemastery.String()).Default(defaultExclusions())),
)

type cachedSearch struct {
	cwd    string
	search *WorkspaceFileSearch
}

// LocalFileReferenceService is the local-filesystem owner of the
// file-reference discovery service (`ctx.fileReferences`).
type LocalFileReferenceService struct {
	ctx    cordis.Context
	config FileSearchConfig

	mu             sync.Mutex
	searches       map[coreagent.Agent]*cachedSearch
	promptFibers   map[coreagent.Agent]*cordis.Fiber
	promptDisposal sync.WaitGroup
	// readDir replaces os.ReadDir for new searches (Go-only test hook).
	readDir ReadDirFunc
}

var _ filereference.FileReferenceService = (*LocalFileReferenceService)(nil)

func positiveSafeInteger(value *float64, fallback int) (int, bool) {
	if value == nil {
		return fallback, true
	}
	v := *value
	if v != v || v <= 0 || v > maxSafeInteger || v != float64(int64(v)) {
		return 0, false
	}
	return int(v), true
}

// resolveConfig is the DSH constructor's defaulting plus validateConfig.
func resolveConfig(config Config) (FileSearchConfig, error) {
	maxResults, ok := positiveSafeInteger(config.MaxResults, DEFAULT_FILE_SEARCH_MAX_RESULTS)
	if !ok {
		return FileSearchConfig{}, errors.New("file-reference-local: maxResults must be a positive safe integer")
	}
	maxEntries, ok := positiveSafeInteger(config.MaxEntries, DEFAULT_FILE_SEARCH_MAX_ENTRIES)
	if !ok {
		return FileSearchConfig{}, errors.New("file-reference-local: maxEntries must be a positive safe integer")
	}
	excluded := config.ExcludedDirectories
	if excluded == nil {
		excluded = DEFAULT_FILE_SEARCH_EXCLUDED_DIRECTORIES
	}
	if invalidExclusion(excluded) {
		return FileSearchConfig{}, errors.New("file-reference-local: excludedDirectories entries must be non-empty directory basenames")
	}
	return FileSearchConfig{MaxResults: maxResults, MaxEntries: maxEntries, ExcludedDirectories: excluded}, nil
}

// NewLocalFileReferenceService validates config and wires the service into
// ctx (DSH constructor): prompt guidance for every current and later agent,
// cache invalidation on tool results, and disposal with the plugin.
func NewLocalFileReferenceService(ctx cordis.Context, config Config) (*LocalFileReferenceService, error) {
	resolved, err := resolveConfig(config)
	if err != nil {
		return nil, err
	}
	agents, err := cordis.Require(ctx, coreagent.Key)
	if err != nil {
		return nil, err
	}
	s := &LocalFileReferenceService{
		ctx: ctx, config: resolved,
		searches:     map[coreagent.Agent]*cachedSearch{},
		promptFibers: map[coreagent.Agent]*cordis.Fiber{},
	}
	for _, agent := range agents.List() {
		if err := s.installPrompt(agent); err != nil {
			return nil, err
		}
	}
	if _, err := coreagent.OnCreated(ctx, func(_ context.Context, payload coreagent.CreatedPayload) error {
		return s.installPrompt(payload.Agent)
	}); err != nil {
		return nil, err
	}
	if _, err := coreagent.OnDisposed(ctx, func(payload coreagent.DisposedPayload) error {
		s.mu.Lock()
		cached := s.searches[payload.Agent]
		delete(s.searches, payload.Agent)
		s.mu.Unlock()
		if cached != nil {
			cached.search.Dispose()
		}
		s.disposePrompt(payload.Agent)
		return nil
	}); err != nil {
		return nil, err
	}
	if _, err := session.OnEvent(ctx, func(sess *session.Session, event session.SessionEvent) {
		if event.Type != "tool/result" {
			return
		}
		agent, ok := agents.Get(sess.ID())
		if !ok {
			return
		}
		s.mu.Lock()
		cached := s.searches[agent]
		s.mu.Unlock()
		if cached != nil {
			cached.search.Invalidate()
		}
	}); err != nil {
		return nil, err
	}
	if _, err := ctx.EffectLabeled("file-reference-local: search cache", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(s.dispose)}
	}); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *LocalFileReferenceService) installPrompt(agent coreagent.Agent) error {
	s.mu.Lock()
	if _, ok := s.promptFibers[agent]; ok {
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()
	retirement := promptRetirement
	fiber, err := agent.Ctx().Inject([]string{systemprompt.ServiceName}, func(scope cordis.Context) error {
		prompt, err := cordis.Require(scope, systemprompt.Key)
		if err != nil {
			return err
		}
		_, err = prompt.Section(scope, systemprompt.PromptSection{
			Name:       PromptSectionName,
			Order:      prompt.GetSectionOrder("FILE_REFERENCE"),
			Text:       filereference.FileReferencePrompt,
			Retirement: &retirement,
		})
		return err
	})
	if err != nil {
		return err
	}
	s.mu.Lock()
	if _, ok := s.promptFibers[agent]; ok {
		s.mu.Unlock()
		_ = fiber.Dispose()
		return nil
	}
	s.promptFibers[agent] = fiber
	s.mu.Unlock()
	return nil
}

// disposePrompt disposes one agent's prompt fiber in the background; a
// failure is logged, and service disposal joins the pending disposals.
func (s *LocalFileReferenceService) disposePrompt(agent coreagent.Agent) {
	s.mu.Lock()
	fiber, ok := s.promptFibers[agent]
	delete(s.promptFibers, agent)
	if ok {
		s.promptDisposal.Add(1)
	}
	s.mu.Unlock()
	if !ok {
		return
	}
	go func() {
		defer s.promptDisposal.Done()
		if err := fiber.Dispose(); err != nil {
			s.ctx.Logger().Warn(fmt.Sprintf("file-reference-local: prompt cleanup failed: %s", err.Error()), nil)
		}
	}()
}

func (s *LocalFileReferenceService) dispose() {
	s.mu.Lock()
	searches := s.searches
	s.searches = map[coreagent.Agent]*cachedSearch{}
	fibers := s.promptFibers
	s.promptFibers = map[coreagent.Agent]*cordis.Fiber{}
	s.mu.Unlock()
	for _, cached := range searches {
		cached.search.Dispose()
	}
	for _, fiber := range fibers {
		_ = fiber.Dispose()
	}
	s.promptDisposal.Wait()
}

// List implements filereference.FileReferenceService: candidates from the
// agent's current working directory, rebuilding the cached index when the
// directory moved.
func (s *LocalFileReferenceService) List(signal context.Context, agent coreagent.Agent, query string) ([]filereference.FileReferenceCandidate, error) {
	if signal == nil {
		signal = context.Background()
	}
	directories, err := cordis.Require(s.ctx, workingdirectory.Key)
	if err != nil {
		return nil, err
	}
	cwd, err := directories.Ensure(signal, agent)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	cached := s.searches[agent]
	if cached == nil || cached.cwd != cwd {
		if cached != nil {
			cached.search.Dispose()
		}
		search, err := newWorkspaceFileSearch(cwd, s.config, s.readDir)
		if err != nil {
			s.mu.Unlock()
			return nil, err
		}
		cached = &cachedSearch{cwd: cwd, search: search}
		s.searches[agent] = cached
	}
	s.mu.Unlock()
	return cached.search.List(signal, query)
}

// Plugin mounts LocalFileReferenceService as `ctx.fileReferences` (DSH
// default export).
type Plugin struct {
	// Service is the mounted service after Activate (Go-only test access).
	Service *LocalFileReferenceService
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "LocalFileReferenceService" }

// Inject is DSH `static inject = ['agents', 'workingDirectory']`.
func (*Plugin) Inject() []string {
	return []string{coreagent.ServiceName, workingdirectory.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	if value == nil {
		value = map[string]any{}
	}
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	service, err := NewLocalFileReferenceService(ctx, config)
	if err != nil {
		return err
	}
	if _, err := ctx.Provide(filereference.Key, filereference.FileReferenceService(service)); err != nil {
		return err
	}
	p.Service = service
	return nil
}
