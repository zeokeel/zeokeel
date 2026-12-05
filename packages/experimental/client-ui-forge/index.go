// Port of DSH packages/experimental/client-ui-forge/src/index.ts: the Host
// Remote of the forge panel — checkout, code host, sign-in, change request, and
// worktree state per Session.

package clientuiforge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
	forgesession "github.com/zeokeel/zeokeel/packages/experimental/forge-session"
	worktree "github.com/zeokeel/zeokeel/packages/experimental/worktree"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sandbox "github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service and Remote namespace (`ctx.forgePanel`).
const ServiceName = "forgePanel"

// Key is the `forgePanel` service.
var Key = cordis.NewServiceKey[*ForgePanelController](ServiceName)

// ConfigSchema is `ForgePanelController.Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("gitCommand", schemastery.String().Default("git")),
	schemastery.Field("gitTimeoutMs", schemastery.Number().Default(10_000)),
	schemastery.Field("graceMs", schemastery.Number().Default(1_000)),
	schemastery.Field("maxOutputBytes", schemastery.Number().Default(1_048_576)),
	schemastery.Field("readinessTimeoutMs", schemastery.Number().Default(15_000)),
	schemastery.Field("maxBranches", schemastery.Number().Default(50)),
	schemastery.Field("worktreePrefix", schemastery.String().Default("dsh-")),
	schemastery.Field("maxDiffBytes", schemastery.Number().Default(8_388_608)),
	schemastery.Field("maxUntrackedFiles", schemastery.Number().Default(100)),
	schemastery.Field("maxCachedDiffBytes", schemastery.Number().Default(16_777_216)),
	schemastery.Field("maxCommits", schemastery.Number().Default(250)),
	schemastery.Field("testPaths", schemastery.Array(schemastery.String()).Default([]any{})),
	schemastery.Field("interfacePaths", schemastery.Array(schemastery.String()).Default([]any{})),
	schemastery.Field("maxCachedReviewBytes", schemastery.Number().Default(16_777_216)),
	schemastery.Field("reviewRefreshMs", schemastery.Number().Default(60_000)),
	schemastery.Field("statusMaxAgeMs", schemastery.Number().Default(10_000)),
	schemastery.Field("lensTimeoutMs", schemastery.Number().Default(60_000)),
	schemastery.Field("maxLensReadBytes", schemastery.Number().Default(33_554_432)),
	schemastery.Field("maxCachedLensBytes", schemastery.Number().Default(4_194_304)),
	schemastery.Field("maxAnnotationsPerFile", schemastery.Number().Default(100)),
	schemastery.Field("reviewListIntervalMs", schemastery.Number().Default(120_000)),
	schemastery.Field("reviewCountIntervalMs", schemastery.Number().Default(300_000)),
	schemastery.Field("reviewMaxBackoffMs", schemastery.Number().Default(1_800_000)),
	schemastery.Field("reviewPageSize", schemastery.Number().Default(50)),
)

// ControllerConfig is the panel limits plus the branch and commit listing
// limits and the lens and annotation limits.
type ControllerConfig struct {
	PanelConfig
	MaxBranches           float64
	MaxCommits            float64
	LensTimeoutMs         float64
	MaxLensReadBytes      float64
	MaxCachedLensBytes    float64
	MaxAnnotationsPerFile float64
	MaxCachedDiffBytes    float64
	MaxCachedReviewBytes  float64
	TestPaths             []string
	InterfacePaths        []string
	ReviewRefreshMs       float64
	ReviewListIntervalMs  float64
	ReviewCountIntervalMs float64
	ReviewMaxBackoffMs    float64
	ReviewPageSize        float64
}

// ResolveConfig validates the configuration and fills DSH's defaults.
func ResolveConfig(value cordis.Value) (ControllerConfig, error) {
	validated, err := ConfigSchema.Validate(value)
	if err != nil {
		return ControllerConfig{}, err
	}
	var config Config
	if err := schemastery.Decode(validated, &config); err != nil {
		return ControllerConfig{}, err
	}
	if strings.TrimSpace(config.GitCommand) == "" {
		return ControllerConfig{}, errors.New("forge-panel: gitCommand must not be empty")
	}
	for _, field := range []struct {
		key   string
		value float64
	}{
		{"gitTimeoutMs", config.GitTimeoutMs}, {"graceMs", config.GraceMs}, {"maxOutputBytes", config.MaxOutputBytes},
		{"readinessTimeoutMs", config.ReadinessTimeoutMs}, {"reviewRefreshMs", config.ReviewRefreshMs},
		{"statusMaxAgeMs", config.StatusMaxAgeMs}, {"lensTimeoutMs", config.LensTimeoutMs},
		{"reviewListIntervalMs", config.ReviewListIntervalMs}, {"reviewCountIntervalMs", config.ReviewCountIntervalMs},
		{"reviewMaxBackoffMs", config.ReviewMaxBackoffMs},
	} {
		if field.value != math.Trunc(field.value) || field.value <= 0 || field.value > timeout.MaxTimerDelayMs {
			return ControllerConfig{}, fmt.Errorf("forge-panel: %s must be a positive integer no greater than %d", field.key, timeout.MaxTimerDelayMs)
		}
	}
	for _, field := range []struct {
		key   string
		value float64
	}{
		{"maxBranches", config.MaxBranches}, {"maxDiffBytes", config.MaxDiffBytes}, {"maxUntrackedFiles", config.MaxUntrackedFiles},
		{"maxCachedDiffBytes", config.MaxCachedDiffBytes}, {"maxCommits", config.MaxCommits},
		{"maxCachedReviewBytes", config.MaxCachedReviewBytes}, {"maxLensReadBytes", config.MaxLensReadBytes},
		{"maxCachedLensBytes", config.MaxCachedLensBytes}, {"maxAnnotationsPerFile", config.MaxAnnotationsPerFile},
		{"reviewPageSize", config.ReviewPageSize},
	} {
		if field.value != math.Trunc(field.value) || field.value <= 0 {
			return ControllerConfig{}, fmt.Errorf("forge-panel: %s must be a positive integer", field.key)
		}
	}
	if config.ReviewMaxBackoffMs < math.Max(config.ReviewListIntervalMs, config.ReviewCountIntervalMs) {
		return ControllerConfig{}, errors.New("forge-panel: reviewMaxBackoffMs must be at least reviewListIntervalMs and reviewCountIntervalMs")
	}
	if BranchNameProblemOf(config.WorktreePrefix+"0") != "" {
		return ControllerConfig{}, errors.New("forge-panel: worktreePrefix must start a valid Git branch name")
	}
	for _, key := range []string{"testPaths", "interfacePaths"} {
		values := config.TestPaths
		if key == "interfacePaths" {
			values = config.InterfacePaths
		}
		for _, glob := range values {
			if strings.TrimSpace(glob) == "" {
				return ControllerConfig{}, fmt.Errorf("forge-panel: %s entries must not be empty", key)
			}
		}
	}
	return ControllerConfig{
		PanelConfig: PanelConfig{
			DiffConfig: DiffConfig{
				GitConfig: GitConfig{
					GitCommand: config.GitCommand, GitTimeoutMs: config.GitTimeoutMs, GraceMs: config.GraceMs,
					MaxOutputBytes: config.MaxOutputBytes,
				},
				MaxDiffBytes: config.MaxDiffBytes, MaxUntrackedFiles: config.MaxUntrackedFiles,
			},
			ReadinessTimeoutMs: config.ReadinessTimeoutMs, StatusMaxAgeMs: config.StatusMaxAgeMs,
			WorktreePrefix: config.WorktreePrefix,
		},
		MaxBranches: config.MaxBranches, MaxCommits: config.MaxCommits, LensTimeoutMs: config.LensTimeoutMs,
		MaxLensReadBytes: config.MaxLensReadBytes, MaxCachedLensBytes: config.MaxCachedLensBytes,
		MaxAnnotationsPerFile: config.MaxAnnotationsPerFile, MaxCachedDiffBytes: config.MaxCachedDiffBytes,
		MaxCachedReviewBytes: config.MaxCachedReviewBytes, TestPaths: config.TestPaths,
		InterfacePaths: config.InterfacePaths, ReviewRefreshMs: config.ReviewRefreshMs,
		ReviewListIntervalMs: config.ReviewListIntervalMs, ReviewCountIntervalMs: config.ReviewCountIntervalMs,
		ReviewMaxBackoffMs: config.ReviewMaxBackoffMs, ReviewPageSize: config.ReviewPageSize,
	}, nil
}

// Plugin is the Loader row `@deepseek-ai/dsh-experimental-client-ui-forge`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return PackageName }

// Inject is DSH `static inject`.
func (*Plugin) Inject() []string {
	return []string{forge.ServiceName, forgesession.ServiceName, sessionprojection.ServiceName,
		workingdirectory.ServiceName, dshfs.ServiceName, subprocess.ServiceName, sandbox.ServiceName,
		sandboxpolicy.ServiceName, coreagent.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// ForgePanelController serves the forge panel.
type ForgePanelController struct {
	ctx    cordis.Context
	config ControllerConfig

	mu              sync.Mutex
	panels          map[*session.Session]*SessionPanel
	keptPanels      map[*session.Session]*KeptPanel
	worktreeStates  *sessionprojection.ProjectionHandle[ForgeWorktreeState]
	creations       *WorktreeCreations
	patches         *PatchCache
	layers          *FileLayers
	reviews         *ReviewCache[forge.ForgeReviewData]
	viewed          *ReviewCache[forge.ForgeViewedFiles]
	lenses          *LensRegistry
	lensResults     *LensCache
	reviewRevisions map[forge.ChangeRequestKey]int
	states          *ChangeRequestStates
	viewerLists     *ViewerLists
	staged          map[session.SessionID]string
	reviewFollowers map[*reviewFollower]bool
}

type reviewFollower struct {
	key  forge.ChangeRequestKey
	emit func()
}

// Activate provides `forgePanel` and registers its Remote methods.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := ResolveConfig(value)
	if err != nil {
		return err
	}
	controller := &ForgePanelController{
		ctx: ctx, config: config, panels: map[*session.Session]*SessionPanel{},
		keptPanels: map[*session.Session]*KeptPanel{},
		patches:    NewPatchCache(int(config.MaxCachedDiffBytes)),
		layers:     NewFileLayers(config.TestPaths, config.InterfacePaths),
		reviews:    NewReviewCache[forge.ForgeReviewData](int(config.MaxCachedReviewBytes), int64(config.ReviewRefreshMs)),
		viewed:     NewReviewCache[forge.ForgeViewedFiles](int(config.MaxCachedReviewBytes), int64(config.ReviewRefreshMs)),
		lenses:     NewLensRegistry(), lensResults: NewLensCache(int(config.MaxCachedLensBytes)),
		reviewRevisions: map[forge.ChangeRequestKey]int{}, staged: map[session.SessionID]string{},
		reviewFollowers: map[*reviewFollower]bool{},
	}
	states, err := sessionprojection.Register(ctx, ForgeWorktreeProjection())
	if err != nil {
		return err
	}
	controller.worktreeStates = states
	creations, err := NewWorktreeCreations(ctx, states, config.WorktreePrefix, func(target *session.Session) {
		controller.mu.Lock()
		panel := controller.panels[target]
		controller.mu.Unlock()
		if panel != nil {
			panel.UpdateWorktree()
		}
	})
	if err != nil {
		return err
	}
	controller.creations = creations
	forgeService, ok := cordis.Get(ctx, forge.Key)
	if !ok {
		return errors.New("forge-panel: the forge service is not available")
	}
	if _, ok := cordis.Get(ctx, forgesession.Key); !ok {
		return errors.New("forge-panel: the forgeSession service is not available")
	}
	controller.viewerLists = NewViewerLists(ViewerListSources{
		Sources: func() []forge.ForgeViewerSource { return forgeService.ViewerSources() },
		List: func(forgeName string, query forge.ForgeViewerQuery, signal context.Context) (forge.ForgeViewerList, *forge.ForgeFailure, error) {
			result, err := forgeService.ListForViewer(signal, forgeName, query)
			return result.Value, result.Failure, err
		},
		Count: func(forgeName, host string, signal context.Context) (map[forge.ForgeViewerFilter]int, *forge.ForgeFailure, error) {
			result, err := forgeService.CountForViewer(signal, forgeName, host)
			return result.Value, result.Failure, err
		},
		SignIn: func(forgeName, host string, signal context.Context) (*string, error) {
			readiness, err := forgeService.Readiness(signal, forgeName, host)
			if err != nil {
				return nil, err
			}
			if readiness.SignIn == nil {
				return nil, nil
			}
			return &readiness.SignIn.Command, nil
		},
		Report: func(err error) { controller.warn("forge-panel: reading a review list failed: " + messageOf(err)) },
	}, ViewerListTiming{
		ListIntervalMs: config.ReviewListIntervalMs, CountIntervalMs: config.ReviewCountIntervalMs,
		MaxBackoffMs: config.ReviewMaxBackoffMs, PageSize: int(config.ReviewPageSize),
	})
	if _, err := coreagent.OnInboxInserted(ctx, func(payload coreagent.InboxInsertedPayload) error {
		controller.bindStaged(payload.Agent.Session())
		controller.holdTurn(payload.Agent, payload.Message)
		return nil
	}); err != nil {
		return err
	}
	if _, err := ctx.On(forge.EventProvidersChanged, func([]cordis.Value) cordis.EventResult {
		controller.viewerLists.SourcesChanged()
		return cordis.Continue()
	}); err != nil {
		return err
	}
	if _, err := session.OnEvent(ctx, func(target *session.Session, event session.SessionEvent) {
		controller.mu.Lock()
		panel := controller.panels[target]
		controller.mu.Unlock()
		if panel != nil {
			panel.Observe(event)
		}
	}); err != nil {
		return err
	}
	if _, err := session.OnDisposed(ctx, func(target *session.Session) {
		controller.mu.Lock()
		delete(controller.staged, target.ID())
		controller.mu.Unlock()
	}); err != nil {
		return err
	}
	if _, err := ctx.On(forge.EventReviewChanged, func(args []cordis.Value) cordis.EventResult {
		if len(args) >= 2 {
			if ref, ok := args[0].(forge.ChangeRequestRef); ok {
				if change, ok := args[1].(forge.ForgeReviewChange); ok {
					controller.reviewChanged(ref, change)
				}
			}
		}
		return cordis.Continue()
	}); err != nil {
		return err
	}
	if _, err := ctx.On("internal/service", func(args []cordis.Value) cordis.EventResult {
		if len(args) >= 1 {
			if name, ok := args[0].(string); ok && name == "worktrees" {
				controller.mu.Lock()
				panels := make([]*SessionPanel, 0, len(controller.panels))
				for _, panel := range controller.panels {
					panels = append(panels, panel)
				}
				controller.mu.Unlock()
				for _, panel := range panels {
					panel.UpdateWorktree()
				}
			}
		}
		return cordis.Continue()
	}); err != nil {
		return err
	}
	if _, err := cordis.Provide(ctx, Key, controller); err != nil {
		return err
	}
	return controller.registerRemotes(ctx)
}

func (c *ForgePanelController) warn(message string) {
	c.ctx.Logger().Warn(message, nil)
}

// sessionService reads the forge services the controller needs.
func (c *ForgePanelController) forgeService() *forge.ForgeService {
	service, _ := cordis.Get(c.ctx, forge.Key)
	return service
}

func (c *ForgePanelController) forgeSessions() *forgesession.ForgeSessionService {
	service, _ := cordis.Get(c.ctx, forgesession.Key)
	return service
}

func (c *ForgePanelController) workingDirectory() *workingdirectory.WorkingDirectoryService {
	service, _ := cordis.Get(c.ctx, workingdirectory.Key)
	return service
}

// PanelOf returns the panel of a Session, creating it on first use.
func (c *ForgePanelController) PanelOf(target *session.Session) (*SessionPanel, error) {
	c.mu.Lock()
	panel, ok := c.panels[target]
	c.mu.Unlock()
	if ok {
		return panel, nil
	}
	c.mu.Lock()
	kept := c.keptPanels[target]
	revision := func(ref forge.ChangeRequestRef) int {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.reviewRevisions[forge.ChangeRequestKeyOf(ref)]
	}
	var created *SessionPanel
	idle := func() {
		c.mu.Lock()
		if c.panels[target] != created {
			c.mu.Unlock()
			return
		}
		delete(c.panels, target)
		c.keptPanels[target] = created.Keep()
		c.mu.Unlock()
		created.Dispose()
	}
	created, err := NewSessionPanel(c.ctx, c.config.PanelConfig, target, c.worktreeStates, c.creations, revision, kept, idle)
	if err != nil {
		c.mu.Unlock()
		return nil, err
	}
	c.panels[target] = created
	c.mu.Unlock()
	return created, nil
}

// FollowingPanels runs body for each followed panel of a Session id.
func (c *ForgePanelController) followingPanels(id session.SessionID, body func(*SessionPanel) error) error {
	c.mu.Lock()
	panels := []*SessionPanel{}
	for target, panel := range c.panels {
		if target.ID() == id {
			panels = append(panels, panel)
		}
	}
	c.mu.Unlock()
	for _, panel := range panels {
		if err := body(panel); err != nil {
			return err
		}
	}
	return nil
}

// holdTurn holds the turn of a message entering a Session's inbox.
func (c *ForgePanelController) holdTurn(agent coreagent.Agent, message llm.Message) {
	queued := false
	for _, held := range agent.Inbox().NextTurn() {
		if held.ID == message.ID {
			queued = true
			break
		}
	}
	if !queued {
		return
	}
	target := agent.Session()
	state := c.worktreeStates.StateOf(target)
	if state.Request != nil && state.Created == nil && !state.Locked {
		c.creations.HoldCreation(agent)
		return
	}
	directories := c.workingDirectory()
	if state.Created != nil && directories != nil && within(state.Created.Path, directories.Get(target)) {
		c.creations.HoldRestoration(agent, func(signal context.Context) (*ForgeMissingWorktree, error) {
			return c.missingFor(target, signal)
		})
	}
}

// missingFor checks whether the worktree the Session works in is gone.
func (c *ForgePanelController) missingFor(target *session.Session, signal context.Context) (*ForgeMissingWorktree, error) {
	directories := c.workingDirectory()
	directory := ""
	if directories != nil {
		directory = directories.Get(target)
	}
	c.mu.Lock()
	panel := c.panels[target]
	c.mu.Unlock()
	var missing *ForgeMissingWorktree
	var err error
	if panel == nil {
		missing, err = MissingWorktree(c.ctx, c.config.GitConfig, target, c.worktreeStates.StateOf(target), directory, signal)
	} else {
		missing, err = panel.CheckMissing(signal)
	}
	if err != nil {
		return nil, err
	}
	if directories != nil && directories.Get(target) != directory {
		return nil, nil
	}
	return missing, nil
}

// bindStaged binds the change request a review conversation staged.
func (c *ForgePanelController) bindStaged(target *session.Session) {
	c.mu.Lock()
	url, ok := c.staged[target.ID()]
	if ok {
		delete(c.staged, target.ID())
	}
	c.mu.Unlock()
	if !ok {
		return
	}
	if service := c.forgeService(); service != nil {
		if _, recognized := service.ChangeRequestFromURL(url); !recognized {
			return
		}
	}
	_ = c.forgeSessions().Track(target, url)
}

// reviewChanged brings what is kept for a change request up to date.
func (c *ForgePanelController) reviewChanged(ref forge.ChangeRequestRef, change forge.ForgeReviewChange) {
	key := forge.ChangeRequestKeyOf(ref)
	switch change.Kind {
	case "viewed":
		c.viewed.Amend(key, change.HeadSha, func(marks forge.ForgeViewedFiles) forge.ForgeViewedFiles {
			if _, held := marks.Files[change.Path]; !held {
				return marks
			}
			files := map[string]forge.ForgeViewedState{}
			for path, state := range marks.Files {
				files[path] = state
			}
			if change.Viewed {
				files[change.Path] = forge.ViewedViewed
			} else {
				files[change.Path] = forge.ViewedUnviewed
			}
			marks.Files = files
			return marks
		})
	case "write", "submit":
		c.reviews.Drop(key)
	}
	c.mu.Lock()
	c.reviewRevisions[key]++
	panels := make([]*SessionPanel, 0, len(c.panels))
	for _, panel := range c.panels {
		panels = append(panels, panel)
	}
	followers := make([]*reviewFollower, 0, len(c.reviewFollowers))
	for follower := range c.reviewFollowers {
		if follower.key == key {
			followers = append(followers, follower)
		}
	}
	c.mu.Unlock()
	for _, panel := range panels {
		panel.ReviewChanged()
	}
	for _, follower := range followers {
		follower.emit()
	}
}

// remoteError builds one of DSH's Remote failures.
func remoteError(code, message string) error {
	return gateway.NewRemoteError(code, message, map[string]any{})
}

// errUnrecognizedURL is DSH's `forgePanel/unrecognized-url`.
func errUnrecognizedURL() error {
	return remoteError("forgePanel/unrecognized-url", "No code host provider recognizes the change request URL")
}

// changeRequestTarget is a change request a read or action addresses, with its
// latest polling result.
type changeRequestTarget struct {
	ref    forge.ChangeRequestRef
	update *forge.ChangeRequestUpdate
}

// served resolves the change request a review page URL names.
func (c *ForgePanelController) served(url string) (changeRequestTarget, error) {
	service := c.forgeService()
	ref, ok := service.ChangeRequestFromURL(url)
	if !ok {
		return changeRequestTarget{}, remoteError("forgePanel/unrecognized-url", "No provider serves this change request URL")
	}
	return changeRequestTarget{ref: ref, update: service.Latest(ref)}, nil
}

// bound is a visible binding of the Session that a provider serves.
func (c *ForgePanelController) bound(target *session.Session, url string) (changeRequestTarget, error) {
	for _, entry := range c.forgeSessions().ChangeRequests(target) {
		if entry.URL != url || entry.Ref == nil {
			continue
		}
		return changeRequestTarget{ref: *entry.Ref, update: entry.Update}, nil
	}
	return changeRequestTarget{}, remoteError("forgePanel/not-bound", "The change request is not bound to this Session or no provider serves it")
}

// readError maps a provider failure of a diff or file read.
func readError(failure forge.ForgeFailure) error {
	switch failure.Code {
	case forge.FailureTooLarge:
		return remoteError("forgePanel/diff-too-large", failure.Message)
	case forge.FailureStale:
		return remoteError("forgePanel/stale-head", failure.Message)
	default:
		return remoteError("forgePanel/diff-failed", failure.Message)
	}
}

// reviewError maps a provider failure of a review read.
func reviewError(failure forge.ForgeFailure) error {
	switch failure.Code {
	case forge.FailureStale:
		return remoteError("forgePanel/stale-head", failure.Message)
	case forge.FailureUnsupported:
		return remoteError("forgePanel/review-unsupported", failure.Message)
	default:
		return remoteError("forgePanel/review-failed", failure.Message)
	}
}

// actionError maps a failed change request action.
func actionError(failure *forge.ForgeActionFailure) error {
	code := "forgePanel/action-failed"
	switch failure.Code {
	case forge.ActionStale:
		code = "forgePanel/stale-head"
	case forge.ActionUnknown:
		code = "forgePanel/action-unknown"
	}
	return remoteError(code, failure.Message)
}

// diffing settles a diff read into DSH's Remote errors.
func diffing[T any](reading func() (T, error)) (T, error) {
	result, err := reading()
	if err == nil {
		return result, nil
	}
	var (
		filterConfig *FilterConfigError
		tooLarge     *DiffTooLarge
		noForkPoint  *NoForkPoint
		baseMissing  *BaseMissing
		headMissing  *HeadMissing
		commitsGone  *CommitsMissing
		notLinear    *CommitsNotLinear
	)
	switch {
	case errors.As(err, &filterConfig):
		return result, remoteError("forgePanel/filter-config-failed", filterConfig.Message)
	case errors.As(err, &tooLarge):
		return result, remoteError("forgePanel/diff-too-large", tooLarge.Message)
	case errors.As(err, &noForkPoint):
		return result, remoteError("forgePanel/no-fork-point", noForkPoint.Message)
	case errors.As(err, &baseMissing):
		return result, remoteError("forgePanel/base-missing", baseMissing.Message)
	case errors.As(err, &headMissing):
		return result, remoteError("forgePanel/head-missing", headMissing.Message)
	case errors.As(err, &commitsGone):
		return result, remoteError("forgePanel/commits-missing", commitsGone.Message)
	case errors.As(err, &notLinear):
		return result, remoteError("forgePanel/commits-not-linear", notLinear.Message)
	}
	return result, err
}

// isCommit reports whether a value names a full commit object name.
func isCommit(value string) bool {
	return commitName.MatchString(strings.ToLower(value))
}

// validComment reports whether a line comment may be written.
func validComment(comment forge.ForgeLineComment) bool {
	return comment.Path != "" && strings.TrimSpace(comment.Body) != "" && comment.StartLine >= 1 && comment.EndLine >= comment.StartLine
}

// validReviewWrite reports whether a review write names its target.
func validReviewWrite(write forge.ForgeReviewWrite) bool {
	switch write.Kind {
	case forge.ReviewWriteReply:
		return write.Thread != "" && strings.TrimSpace(write.Body) != ""
	case forge.ReviewWriteResolve:
		return write.Thread != ""
	case "edit-comment":
		return write.Comment != "" && strings.TrimSpace(write.Body) != ""
	case "delete-comment":
		return write.Comment != ""
	case forge.ReviewWriteAddPending:
		return write.Line != nil && validComment(*write.Line)
	case forge.ReviewWriteSubmitPending:
		return write.Review != "" && (write.Event != forge.ReviewEventRequestChanges || strings.TrimSpace(write.Body) != "")
	case forge.ReviewWriteDiscardPending:
		return write.Review != ""
	default:
		return false
	}
}

var _ = json.Marshal
var _ = sort.Strings
var _ = strconv.Itoa
var _ = worktree.Key
