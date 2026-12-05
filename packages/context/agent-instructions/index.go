// Port of DSH packages/context/agent-instructions/src/index.ts: the
// workspace instruction loader plugin.
//
// Baseline instructions enter durable context before the first request;
// successful fs tool touches project nested, changed, and removed
// instructions into the inbox. Plugin lifecycle reads use the optional
// `ctx.fs` provider, so providerless products mount it as a no-op.

package agentinstructions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Inject is the services required by workspace instruction projection.
var Inject = []string{coreagent.ServiceName, workingdirectory.ServiceName}

func isAgentInstructionsMessage(message llm.Message) bool {
	return message.Source.Kind == Name
}

func filterInstructions(messages []llm.Message) []llm.Message {
	var out []llm.Message
	for _, message := range messages {
		if isAgentInstructionsMessage(message) {
			out = append(out, message)
		}
	}
	return out
}

// visibleBaselineSource is the latest baseline source among the authority
// messages, else on the Session surface.
func visibleBaselineSource(agent coreagent.Agent, authorityMessages []llm.Message) (parsedSource, bool) {
	for i := len(authorityMessages) - 1; i >= 0; i-- {
		if source, ok := sourceOf(authorityMessages[i].Source); ok && source.baseline {
			return source, true
		}
	}
	messages := surfaceUserMessages(agent.Session())
	for i := len(messages) - 1; i >= 0; i-- {
		if source, ok := sourceOf(messages[i].Source); ok && source.baseline {
			return source, true
		}
	}
	return parsedSource{}, false
}

var fileTouchToolNames = map[string]bool{"read": true, "write": true, "edit": true}

func filePathFromExecution(exec *tools.ToolExecution) (string, bool) {
	if !fileTouchToolNames[exec.Name] || len(exec.Arguments) == 0 {
		return "", false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(exec.Arguments, &fields); err != nil || fields == nil {
		return "", false
	}
	var filePath string
	if raw, ok := fields["file_path"]; !ok || json.Unmarshal(raw, &filePath) != nil {
		return "", false
	}
	filePath = jsTrim(filePath)
	return filePath, filePath != ""
}

// EnsureDirectory reads one agent's validated working directory (DSH
// `ctx.workingDirectory.ensure`).
type EnsureDirectory func(signal context.Context, agent coreagent.Agent) (string, error)

// Plugin is the `@deepseek-ai/dsh-agent-instructions` Loader row.
type Plugin struct {
	// Ensure overrides `ctx.workingDirectory.ensure` (a test seam standing
	// in for DSH's working-directory fixture); nil uses the service.
	Ensure EnsureDirectory
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.Plugin (DSH `inject`).
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

type baselinePreparation struct {
	identity       string
	excludedScopes map[string]bool
}

type projectionTouch struct {
	agent coreagent.Agent
	path  string
}

// sessionState is the per-Session plugin state (DSH WeakMaps keyed by
// Session); mu serializes composition for one Session.
type sessionState struct {
	mu          sync.Mutex
	preparation *baselinePreparation
	stepTouches []projectionTouch
}

type instance struct {
	ctx      cordis.Context
	resolved ResolvedConfig
	agents   *coreagent.AgentRegistry
	ensure   EnsureDirectory
	versions *InstructionVersionCache

	lifecycle context.Context
	abort     context.CancelCauseFunc
	pending   sync.WaitGroup

	mu               sync.Mutex
	sessions         map[*session.Session]*sessionState
	executionTouches map[tools.ToolExecutionToken][]projectionTouch
	tails            map[coreagent.Agent]chan struct{}
}

func (p *instance) session(s *session.Session) *sessionState {
	p.mu.Lock()
	defer p.mu.Unlock()
	state := p.sessions[s]
	if state == nil {
		state = &sessionState{}
		p.sessions[s] = state
	}
	return state
}

// Activate implements cordis.Plugin (DSH `apply`).
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[PluginConfig](Config, value)
	if err != nil {
		return err
	}
	agents, err := ctx.Require(coreagent.Key)
	if err != nil {
		return err
	}
	ensure := p.Ensure
	if ensure == nil {
		directories, err := ctx.Require(workingdirectory.Key)
		if err != nil {
			return err
		}
		ensure = directories.Ensure
	}
	lifecycle, abort := context.WithCancelCause(context.Background())
	inst := &instance{
		ctx: ctx, resolved: ResolveConfig(config), agents: agents, ensure: ensure,
		versions: NewInstructionVersionCache(), lifecycle: lifecycle, abort: abort,
		sessions:         map[*session.Session]*sessionState{},
		executionTouches: map[tools.ToolExecutionToken][]projectionTouch{},
		tails:            map[coreagent.Agent]chan struct{}{},
	}
	if _, err := ctx.EffectLabeled("agent-instructions.projectionLifecycle", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			abort(errors.New("agent-instructions disposed"))
			inst.mu.Lock()
			clear(inst.executionTouches)
			inst.mu.Unlock()
			inst.pending.Wait()
		})}
	}); err != nil {
		return err
	}
	if _, err := session.OnDisposed(ctx, func(s *session.Session) {
		inst.mu.Lock()
		delete(inst.sessions, s)
		inst.mu.Unlock()
		inst.versions.Delete(s)
	}); err != nil {
		return err
	}
	if _, err := session.OnEvent(ctx, func(s *session.Session, event session.SessionEvent) {
		if event.Type != session.EventStepEnd {
			return
		}
		inst.mu.Lock()
		state := inst.sessions[s]
		var pending []projectionTouch
		if state != nil {
			pending, state.stepTouches = state.stepTouches, nil
		}
		inst.mu.Unlock()
		for _, touch := range pending {
			inst.queueProjection(touch.agent, touch.path)
		}
	}); err != nil {
		return err
	}
	if _, err := coreagent.OnPreStep(ctx, inst.preStep); err != nil {
		return err
	}
	_, err = tools.OnResult(ctx, inst.onResult)
	return err
}

func (p *instance) fileSystem() dshfs.FileSystem {
	fileSystem, ok := cordis.Get(p.ctx, dshfs.Key)
	if !ok {
		return nil
	}
	return fileSystem
}

func signalErr(signal context.Context) error {
	if signal.Err() != nil {
		return context.Cause(signal)
	}
	return nil
}

// compose builds the desired workspace context for one agent. The caller
// holds the Session's composition lock.
func (p *instance) compose(agent coreagent.Agent, signal context.Context, claimed, pending []llm.Message, touchedPaths []string) (*llm.Message, error) {
	if err := signalErr(signal); err != nil {
		return nil, err
	}
	resolved := p.resolved
	if isDisabledBudget(resolved.MaxBytes) {
		return nil, nil
	}
	fileSystem := p.fileSystem()
	if fileSystem == nil {
		return nil, nil
	}
	state := p.session(agent.Session())
	var content []llm.ContentBlock
	changes := []AgentInstructionChange{}
	desiredBaseline := false
	authorityMessages := slices.Clone(claimed)
	cwd, err := p.ensure(signal, agent)
	if err != nil {
		return nil, err
	}
	projectRoot, err := FindProjectRoot(cwd, resolved.ProjectRootMarkers, fileSystem, signal)
	if err != nil {
		return nil, err
	}
	identity := WorkspaceBaselineIdentity(resolved, cwd, projectRoot)
	if len(touchedPaths) == 0 && len(pending) > 0 && state.preparation != nil && state.preparation.identity == identity {
		return &pending[0], nil
	}
	visibleBaseline, baselinePresent := visibleBaselineSource(agent, authorityMessages)
	keepVisibleBaseline := baselinePresent && visibleBaseline.baselineIdentity != nil && *visibleBaseline.baselineIdentity == identity
	var excludedBaselineScopes map[string]bool
	if keepVisibleBaseline && state.preparation != nil && state.preparation.identity == identity {
		excludedBaselineScopes = state.preparation.excludedScopes
	}
	var nextPreparation *baselinePreparation
	if !baselinePresent || !keepVisibleBaseline || excludedBaselineScopes == nil {
		replacePreviousBaseline := baselinePresent && !keepVisibleBaseline
		maxSourceBytes := resolved.MaxSourceBytes
		instructions, err := LoadBaselineInstructionSet(LoadOptions{
			DiscoverOptions: DiscoverOptions{
				Cwd: cwd, DshHome: resolved.DshHome, AgentsHome: resolved.AgentsHome,
				ProjectRootMarkers: resolved.ProjectRootMarkers, InstructionFileCandidates: resolved.InstructionFileCandidates,
				LocalInstructionFileCandidates: resolved.LocalInstructionFileCandidates, ProjectRoot: projectRoot, Signal: signal,
			},
			MaxBytes: resolved.MaxBytes, MaxSourceBytes: &maxSourceBytes, ReplacePreviousBaseline: replacePreviousBaseline,
		}, fileSystem)
		if err != nil {
			return nil, err
		}
		var included, observed, deduped []LoadedInstructionFile
		if instructions != nil {
			included, observed, deduped = instructions.Included, instructions.Observed, instructions.Deduped
		}
		baseline := BaselineInstructionStateOf(included)
		observedBaseline := BaselineInstructionStateOf(observed)
		includedDigestsByGroup := map[string]map[string]bool{}
		for _, file := range included {
			group := InstructionCandidateGroup(ScopeForDisplayPath(file.DisplayPath))
			if includedDigestsByGroup[group] == nil {
				includedDigestsByGroup[group] = map[string]bool{}
			}
			includedDigestsByGroup[group][TrimmedInstructionDigest(file.Content)] = true
		}
		// A duplicate inherits its winner's budget omission. Only duplicates
		// of represented content remain eligible for promotion during
		// reconciliation.
		excludedScopes := map[string]bool{}
		for scope := range observedBaseline.Changes {
			excludedScopes[scope] = true
		}
		for scope := range baseline.Changes {
			delete(excludedScopes, scope)
		}
		for _, file := range deduped {
			group := InstructionCandidateGroup(ScopeForDisplayPath(file.DisplayPath))
			if includedDigestsByGroup[group][TrimmedInstructionDigest(file.Content)] {
				delete(excludedScopes, InstructionScopeKey(file.DisplayPath))
			}
		}
		excludedBaselineScopes = excludedScopes
		nextPreparation = &baselinePreparation{identity: identity, excludedScopes: excludedScopes}
		if len(baseline.Versions) > 0 || p.versions.Has(agent.Session()) {
			states := versionStatesFor(agent.Session(), p.versions)
			for _, scope := range baseline.Order {
				if version, ok := baseline.Versions[scope]; ok {
					states[scope] = version
				}
			}
		}
		if !keepVisibleBaseline && instructions != nil && instructions.Rendered.Text != "" {
			baselineContent := AgentInstructionsMessage(instructions.Rendered.Text).Content
			content = append(content, baselineContent...)
			var baselineChanges []AgentInstructionChange
			if replacePreviousBaseline {
				for _, change := range visibleBaseline.changes {
					if _, replaced := baseline.Changes[change.Scope]; change.Action == ActionRemove || replaced {
						continue
					}
					baselineChanges = append(baselineChanges, AgentInstructionChange{Action: ActionRemove, Scope: change.Scope, Path: change.Path})
				}
			}
			for _, scope := range baseline.Order {
				baselineChanges = append(baselineChanges, baseline.Changes[scope])
			}
			changes = append(changes, baselineChanges...)
			authorityMessages = append(authorityMessages, llm.CreateUserMessage(baselineContent, newSource(true, identity, baselineChanges).MessageSource()))
			desiredBaseline = true
		}
	}
	options := ReconcileOptions{
		Cwd: cwd, AuthorityMessages: authorityMessages, ScopeMessages: pending,
		IncludeBaselineScopes: keepVisibleBaseline, TouchedPaths: touchedPaths, ProjectRoot: projectRoot, Signal: signal,
	}
	if keepVisibleBaseline {
		options.ExcludedBaselineScopes = excludedBaselineScopes
		if options.ExcludedBaselineScopes == nil {
			options.ExcludedBaselineScopes = map[string]bool{}
		}
	}
	update, err := ReconcileInstructionContext(agent, resolved, p.versions, fileSystem, options)
	if err != nil {
		return nil, err
	}
	if update != nil {
		content = append(content, update.Context.Content...)
		if source, ok := sourceOf(update.Context.Source); ok {
			changes = append(changes, source.changes...)
		}
		ApplyInstructionVersionUpdates(agent.Session(), update.VersionUpdates, p.versions)
	}
	if nextPreparation != nil {
		state.preparation = nextPreparation
	}
	if len(content) == 0 {
		return nil, nil
	}
	identityField := ""
	if desiredBaseline {
		identityField = identity
	}
	message := llm.CreateUserMessage(content, newSource(desiredBaseline, identityField, changes).MessageSource())
	return &message, nil
}

func (p *instance) alreadySupplied(agent coreagent.Agent, claimed []llm.Message, desired llm.Message) bool {
	for _, message := range claimed {
		if sameContextPayload(message, desired) {
			return true
		}
	}
	for _, message := range surfaceUserMessages(agent.Session()) {
		if sameContextPayload(message, desired) {
			return true
		}
	}
	return false
}

func (p *instance) syncInbox(agent coreagent.Agent, claimed []llm.Message, desired *llm.Message) error {
	inbox := agent.Inbox()
	pending := filterInstructions(inbox.NextStep())
	if desired == nil || p.alreadySupplied(agent, claimed, *desired) {
		for _, message := range pending {
			if _, err := inbox.Remove(message.ID); err != nil {
				return err
			}
		}
		return nil
	}
	for _, reusable := range pending {
		if sameContextPayload(reusable, *desired) {
			for _, message := range pending {
				if message.ID != reusable.ID {
					if _, err := inbox.Remove(message.ID); err != nil {
						return err
					}
				}
			}
			return nil
		}
	}
	if len(pending) == 0 {
		if err := inbox.Prepend(coreagent.NextStep, *desired); err != nil {
			return err
		}
	} else if _, err := inbox.Replace(pending[0].ID, *desired); err != nil {
		return err
	}
	for _, message := range pending[min(1, len(pending)):] {
		if _, err := inbox.Remove(message.ID); err != nil {
			return err
		}
	}
	return nil
}

func (p *instance) composeAndSync(agent coreagent.Agent, signal context.Context, claimed []llm.Message, touchedPaths []string) error {
	state := p.session(agent.Session())
	state.mu.Lock()
	defer state.mu.Unlock()
	pending := filterInstructions(agent.Inbox().NextStep())
	desired, err := p.compose(agent, signal, claimed, pending, touchedPaths)
	if err != nil {
		return err
	}
	if err := signalErr(signal); err != nil {
		return err
	}
	return p.syncInbox(agent, claimed, desired)
}

// queueProjection chains one touched-path projection after the earlier
// projections of the same agent: emit listeners are not awaited, so each
// projection composes against the inbox produced by earlier results.
func (p *instance) queueProjection(agent coreagent.Agent, touchedPath string) {
	p.mu.Lock()
	previous := p.tails[agent]
	current := make(chan struct{})
	p.tails[agent] = current
	p.pending.Add(1)
	p.mu.Unlock()
	go func() {
		defer p.pending.Done()
		if previous != nil {
			<-previous
		}
		err := p.composeAndSync(agent, p.lifecycle, nil, []string{touchedPath})
		if err != nil && p.lifecycle.Err() == nil {
			p.ctx.Logger().Warn(fmt.Sprintf("workspace instruction refresh failed: %s", err), nil)
		}
		p.mu.Lock()
		if p.tails[agent] == current {
			delete(p.tails, agent)
		}
		p.mu.Unlock()
		close(current)
	}()
}

func (p *instance) waitForProjections(agent coreagent.Agent) {
	for {
		p.mu.Lock()
		tail := p.tails[agent]
		p.mu.Unlock()
		if tail == nil {
			return
		}
		<-tail
	}
}

func (p *instance) stepIsOpen(s *session.Session) bool {
	boundary := p.agents.TurnBoundaryOf(s)
	return boundary != nil && boundary.OpenTurnStartSeq != nil &&
		boundary.LastStepBoundary != nil && boundary.LastStepBoundary.Kind == "start" &&
		boundary.LastStepBoundary.Seq > *boundary.OpenTurnStartSeq
}

func (p *instance) projectTouch(touch projectionTouch) {
	s := touch.agent.Session()
	if !p.stepIsOpen(s) {
		p.queueProjection(touch.agent, touch.path)
		return
	}
	state := p.session(s)
	p.mu.Lock()
	state.stepTouches = append(state.stepTouches, touch)
	p.mu.Unlock()
}

func (p *instance) preStep(signal context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
	decision, err := next()
	if err != nil {
		return decision, err
	}
	agent := payload.Agent
	p.waitForProjections(agent)
	state := p.session(agent.Session())
	state.mu.Lock()
	defer state.mu.Unlock()
	pending := filterInstructions(agent.Inbox().NextStep())
	desired, err := p.compose(agent, signal, payload.Messages, pending, nil)
	if err != nil {
		return decision, err
	}
	if err := signalErr(signal); err != nil {
		return decision, err
	}
	// An empty first entry owns a no-step turn; keep context pending instead
	// of turning it into a standalone request. Later entries may be tool
	// continuations.
	if decision.Kind == coreagent.DecisionReject || (payload.Step == 1 && len(decision.Messages) == 0) {
		return decision, p.syncInbox(agent, payload.Messages, desired)
	}
	// A proceeding step settles the pending context: it either enters below
	// as desired, or its payload is already covered by the batch.
	for _, message := range pending {
		if _, err := agent.Inbox().Remove(message.ID); err != nil {
			return decision, err
		}
	}
	if desired == nil {
		return decision, nil
	}
	for _, message := range decision.Messages {
		if sameContextPayload(message, *desired) {
			return decision, nil
		}
	}
	// Fold the context right after the claimed batch, so the direct prompt
	// precedes it and the driver-appended runtime context follows it.
	claimedIDs := map[llm.MessageID]bool{}
	for _, message := range payload.Messages {
		claimedIDs[message.ID] = true
	}
	lastClaimedIndex := -1
	for i, message := range decision.Messages {
		if claimedIDs[message.ID] {
			lastClaimedIndex = i
		}
	}
	decision.Messages = slices.Insert(slices.Clone(decision.Messages), lastClaimedIndex+1, *desired)
	return decision, nil
}

func (p *instance) onResult(exec *tools.ToolExecution, result tools.ToolExecutionResult) error {
	p.mu.Lock()
	touches := p.executionTouches[exec.Token]
	delete(p.executionTouches, exec.Token)
	p.mu.Unlock()
	if !result.IsError && exec.Agent != nil && (exec.Signal == nil || exec.Signal.Err() == nil) {
		if ownPath, ok := filePathFromExecution(exec); ok {
			touches = append(touches, projectionTouch{agent: exec.Agent, path: ownPath})
		}
	}
	if exec.Parent != nil {
		if len(touches) > 0 {
			p.mu.Lock()
			p.executionTouches[exec.Parent] = append(p.executionTouches[exec.Parent], touches...)
			p.mu.Unlock()
		}
		return nil
	}
	for _, touch := range touches {
		p.projectTouch(touch)
	}
	return nil
}
