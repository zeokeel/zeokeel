// Port of DSH packages/compaction/compaction-basic/src/index.ts.
//
// Basic replay-aware compaction backend.

package compactionbasic

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/compaction/compaction"
	"github.com/zeokeel/zeokeel/packages/compaction/compaction-tool-result-pruner"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	tokenmeter "github.com/zeokeel/zeokeel/packages/llm/token-meter"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name.
const Name = "compaction-basic"

// ConfigSchema is DSH `Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("thresholdRatio", schemastery.Number()),
	schemastery.Field("headroomTokens", schemastery.Natural()),
	schemastery.Field("retainRatio", schemastery.Number()),
	schemastery.Field("retainTokens", schemastery.Natural()),
	schemastery.Field("summarizationProvider", schemastery.String()),
	schemastery.Field("summarizationModel", schemastery.String()),
	schemastery.Field("maxTokens", schemastery.Natural().Min(1)),
	schemastery.Field("compactionRetries", schemastery.Natural()),
	schemastery.Field("maxOverflowRetries", schemastery.Natural()),
	schemastery.Field("modelPolicies", schemastery.Array(schemastery.Object(
		schemastery.Field("provider", schemastery.String().Required(true)),
		schemastery.Field("model", schemastery.String().Required(true)),
		schemastery.Field("thresholdRatio", schemastery.Number()),
		schemastery.Field("headroomTokens", schemastery.Natural()),
		schemastery.Field("retainRatio", schemastery.Number()),
		schemastery.Field("retainTokens", schemastery.Natural()),
		schemastery.Field("summarizationProvider", schemastery.String()),
		schemastery.Field("summarizationModel", schemastery.String()),
		schemastery.Field("maxTokens", schemastery.Natural().Min(1)),
		schemastery.Field("compactionRetries", schemastery.Natural()),
		schemastery.Field("maxOverflowRetries", schemastery.Natural()),
	))),
	schemastery.Field("auto", schemastery.Boolean()),
)

// engineHooks are the substitution points DSH's specs reach with
// `vi.spyOn(compact, 'compactIfNeeded' | 'compactRegion')` and
// `vi.spyOn(ctx.tokenMeter, 'measure')`: the automatic listeners and the
// pressure gate dispatch through these fields, and a nil field runs the real
// implementation. Only tests set them.
type engineHooks struct {
	compactIfNeeded func(agent compaction.CompactionAgentContext, trigger compaction.CompactionTrigger, signal context.Context) (*compaction.CompactionResult, error)
	compactRegion   func(start, end session.SessionSeq, agent compaction.CompactionAgentContext, signal context.Context) (compaction.CompactionResult, error)
	measure         func(s *session.Session, requestHeader *session.EpochHeader) (tokenmeter.TokenMeasurement, error)
}

// BasicCompactionEngine is the dependency-light compaction backend.
type BasicCompactionEngine struct {
	ctx cordis.Context
	// Config is the resolved and validated configuration.
	Config ResolvedConfig

	answeredRoute *sp.ProjectionHandle[*AnsweredRoute]

	hooks engineHooks

	mu                    sync.Mutex
	warnedPressureTargets map[string]bool
	overflowRetries       map[coreagent.Agent]int
	overflowAgents        map[*session.Session]coreagent.Agent
}

// NewBasicCompactionEngine creates the engine value.
func NewBasicCompactionEngine(ctx cordis.Context, config ResolvedConfig) *BasicCompactionEngine {
	return &BasicCompactionEngine{
		ctx: ctx, Config: config,
		warnedPressureTargets: map[string]bool{},
		overflowRetries:       map[coreagent.Agent]int{},
		overflowAgents:        map[*session.Session]coreagent.Agent{},
	}
}

// compactIfNeeded is DSH `this.compactIfNeeded` as the automatic listeners
// dispatch it (a test hook may replace it).
func (e *BasicCompactionEngine) compactIfNeeded(agent compaction.CompactionAgentContext, trigger compaction.CompactionTrigger, signal context.Context) (*compaction.CompactionResult, error) {
	if e.hooks.compactIfNeeded != nil {
		return e.hooks.compactIfNeeded(agent, trigger, signal)
	}
	return e.CompactIfNeeded(agent, trigger, signal)
}

// compactRegion is DSH `this.compactRegion` as compactPressure dispatches it
// (a test hook may replace it).
func (e *BasicCompactionEngine) compactRegion(start, end session.SessionSeq, agent compaction.CompactionAgentContext, signal context.Context) (compaction.CompactionResult, error) {
	if e.hooks.compactRegion != nil {
		return e.hooks.compactRegion(start, end, agent, signal)
	}
	return e.CompactRegion(start, end, agent, signal)
}

// measure is DSH `ctx.tokenMeter.measure` as this engine calls it (a test hook
// may observe it).
func (e *BasicCompactionEngine) measure(s *session.Session, requestHeader *session.EpochHeader) (tokenmeter.TokenMeasurement, error) {
	if e.hooks.measure != nil {
		return e.hooks.measure(s, requestHeader)
	}
	meter, err := e.meter()
	if err != nil {
		return tokenmeter.TokenMeasurement{}, err
	}
	return meter.Measure(s, requestHeader)
}

// completeRoute detaches a route that names both provider and model.
func completeRoute(provider, model string) *SummaryRoute {
	if provider == "" || model == "" {
		return nil
	}
	return &SummaryRoute{Provider: provider, Model: model}
}

// routedTarget resolves the exact provider/model durably routed for the latest
// request.
func routedTarget(s *session.Session) *SummaryRoute {
	header := s.RequestHeader()
	if header == nil {
		return nil
	}
	return completeRoute(header.Config.Provider, header.Config.Model)
}

// reservedCompletionTokens is the output reservation of the routed request.
func reservedCompletionTokens(header session.EpochHeader, defaultMaxTokens *int) int {
	if header.Config.MaxTokens != nil {
		return *header.Config.MaxTokens
	}
	if defaultMaxTokens != nil {
		return *defaultMaxTokens
	}
	return 0
}

// conversationTarget resolves the route that summarizes the conversation.
func (e *BasicCompactionEngine) conversationTarget(s *session.Session, answered *AnsweredRoute) *SummaryRoute {
	if answered != nil {
		return completeRoute(answered.Provider, answered.Model)
	}
	return routedTarget(s)
}

// CompactIfNeeded implements compaction.CompactionEngine.
func (e *BasicCompactionEngine) CompactIfNeeded(agent compaction.CompactionAgentContext, trigger compaction.CompactionTrigger, signal context.Context) (*compaction.CompactionResult, error) {
	header := agent.Session.RequestHeader()
	if header == nil || routedTarget(agent.Session) == nil {
		return nil, nil
	}
	switch trigger {
	case compaction.TriggerPressure:
		return e.compactPressure(agent, *header, signal, false)
	case compaction.TriggerContextOverflow:
		if pruner, ok := e.ctx.Get(compactiontoolresultpruner.Key); ok && pruner != nil {
			if _, err := pruner.PruneSession(agent.Session); err != nil {
				return nil, err
			}
		}
		measurement, err := e.measure(agent.Session, nil)
		if err != nil {
			return nil, err
		}
		start, end, ok, err := SelectCompactableRange(agent.Session, measurement, 0)
		if err != nil || !ok {
			return nil, err
		}
		result, err := e.compactRegion(start, end, agent, signal)
		if err != nil {
			return nil, err
		}
		return &result, nil
	default:
		return nil, fmt.Errorf("unreachable variant in compaction trigger: %q", string(trigger))
	}
}

// compactPressure prices the proposed header and compacts when it qualifies.
func (e *BasicCompactionEngine) compactPressure(agent compaction.CompactionAgentContext, header session.EpochHeader, signal context.Context, requireBelowThreshold bool) (*compaction.CompactionResult, error) {
	target := LlmCallTarget{Provider: header.Config.Provider, Model: header.Config.Model}
	policy := ResolveTargetPolicy(e.Config, target)
	measurement, err := e.measure(agent.Session, &header)
	if err != nil {
		return nil, err
	}
	var pruner *compactiontoolresultpruner.ToolResultPruner
	if candidate, ok := e.ctx.Get(compactiontoolresultpruner.Key); ok {
		pruner = candidate
	}
	runtime, ok := e.ctx.Get(llm.Key)
	if !ok || runtime == nil {
		return nil, errors.New("compaction-basic: the llm service is not available")
	}
	info, err := runtime.ResolveModelInfo(signal, target.Provider, target.Model)
	if err != nil {
		return nil, err
	}
	if err := AssertNoActiveCompaction(agent.Session, "automatic pressure compaction"); err != nil {
		return nil, err
	}
	targetKey := target.Provider + "/" + target.Model
	if info.Context == nil {
		return nil, &TargetPressureConfigError{TargetKey: targetKey,
			Message: fmt.Sprintf("compaction-basic: no context capacity for %s; configure contextWindow on that adapter model", targetKey)}
	}
	spec, err := ResolveCompactSpec(policy, info.Context.ContextWindow, reservedCompletionTokens(header, info.DefaultMaxTokens))
	if err != nil {
		return nil, err
	}
	if measurement.TotalTokens < spec.ThresholdTokens {
		return nil, nil
	}
	// Once pressure qualifies, land the model-free pass before choosing a
	// summary range, then remeasure through the singleton replay fold.
	if pruner != nil {
		if _, err := pruner.PruneSession(agent.Session); err != nil {
			return nil, err
		}
		if measurement, err = e.measure(agent.Session, &header); err != nil {
			return nil, err
		}
		if measurement.TotalTokens < spec.ThresholdTokens {
			return nil, nil
		}
	}
	var result *compaction.CompactionResult
	for attempt := 0; attempt <= spec.CompactionRetries; attempt++ {
		start, end, ok, err := SelectCompactableRange(agent.Session, measurement, spec.RetainTokens)
		if err != nil {
			return nil, err
		}
		if !ok {
			if result == nil && !requireBelowThreshold {
				return nil, nil
			}
			return nil, fmt.Errorf(
				"no safe compaction range can reduce context below threshold (%d estimated tokens >= threshold %d)",
				measurement.TotalTokens, spec.ThresholdTokens)
		}
		compacted, err := e.compactRegion(start, end, agent, signal)
		if err != nil {
			return nil, err
		}
		result = &compacted
		if measurement, err = e.measure(agent.Session, &header); err != nil {
			return nil, err
		}
		if measurement.TotalTokens < spec.ThresholdTokens {
			return result, nil
		}
	}
	return nil, fmt.Errorf(
		"compaction still above threshold after %d compaction attempts (%d estimated tokens >= threshold %d)",
		spec.CompactionRetries+1, measurement.TotalTokens, spec.ThresholdTokens)
}

// CompactRegion implements compaction.CompactionEngine.
func (e *BasicCompactionEngine) CompactRegion(start, end session.SessionSeq, agent compaction.CompactionAgentContext, signal context.Context) (compaction.CompactionResult, error) {
	return CompactSurfaceRegion(e.regionDependencies(), agent.Session, start, end,
		CompactionTransactionOptions{OwnerCurrentTurn: true, WholeSurface: true}, signal)
}

// CompactNow implements compaction.CompactionEngine.
func (e *BasicCompactionEngine) CompactNow(agent compaction.ManualCompactAgentContext, signal context.Context, sourceCommandID commands.CommandId) (*compaction.CompactionResult, error) {
	if err := contextAbort(signal); err != nil {
		return nil, err
	}
	if agent.RunMaintenance == nil {
		return nil, compaction.NewManualCompactionError(compaction.ErrBusy,
			"manual compaction requires an idle agent with no waking queued work", nil)
	}
	// ran distinguishes an admission refusal (the only synchronous failure) from
	// the task's own settled error, exactly as DSH's outer catch does.
	ran := false
	value, err := agent.RunMaintenance(func(agentSignal context.Context) (any, error) {
		ran = true
		sessionSignal := agentSignal
		if signal != nil {
			sessionSignal = mergeSignals(agentSignal, signal)
		}
		if abortErr := contextAbort(sessionSignal); abortErr != nil {
			return nil, abortErr
		}
		result, taskErr := e.compactNowTransaction(agent, sessionSignal, sourceCommandID)
		if taskErr != nil {
			// An agent-owned cancellation is an expected cancellation; any
			// other abort keeps its own exact reason.
			if agentCause := contextAbort(agentSignal); agentCause != nil && contextAbort(sessionSignal) == agentCause {
				return nil, compaction.NewManualCompactionError(compaction.ErrCancelled,
					"manual compaction was cancelled", taskErr)
			}
			if abortErr := contextAbort(sessionSignal); abortErr != nil {
				return nil, abortErr
			}
			return nil, taskErr
		}
		return result, nil
	})
	if err != nil {
		if !ran {
			return nil, compaction.NewManualCompactionError(compaction.ErrBusy,
				"manual compaction requires an idle agent with no waking queued work", err)
		}
		return nil, err
	}
	result, _ := value.(*compaction.CompactionResult)
	return result, nil
}

// compactNowTransaction runs one standalone compaction inside the maintenance
// gate.
func (e *BasicCompactionEngine) compactNowTransaction(agent compaction.ManualCompactAgentContext, signal context.Context, sourceCommandID commands.CommandId) (*compaction.CompactionResult, error) {
	meter, meterErr := e.meter()
	if meterErr != nil {
		return nil, meterErr
	}
	measurement, measureErr := meter.Measure(agent.Session, nil)
	if measureErr != nil {
		return nil, measureErr
	}
	start, end, ok, rangeErr := SelectCompactableRange(agent.Session, measurement, 0)
	if rangeErr != nil {
		return nil, rangeErr
	}
	if !ok {
		return (*compaction.CompactionResult)(nil), nil
	}
	result, compactErr := CompactSurfaceRegion(e.regionDependencies(), agent.Session, start, end,
		CompactionTransactionOptions{
			OwnerCurrentTurn: false,
			WholeSurface:     false,
			SourceCommandID:  sourceCommandID,
			Flush: func() error {
				store, ok := e.ctx.Get(session.Key)
				if !ok || store == nil {
					return nil
				}
				_, err := store.Flush(context.Background(), agent.Session)
				return err
			},
		}, signal)
	if compactErr != nil {
		return nil, compactErr
	}
	return &result, nil
}

// mergedSignal is DSH `AbortSignal.any([first, second])`: either parent's
// cancellation — and its reason — is observable synchronously, so an adapter or
// summarizer that checks the signal immediately after a cancel sees it, exactly
// as a JavaScript composite signal does.
type mergedSignal struct {
	first, second context.Context
	done          chan struct{}
}

// Deadline returns the earliest parent deadline.
func (m *mergedSignal) Deadline() (time.Time, bool) {
	firstDeadline, firstOK := m.first.Deadline()
	secondDeadline, secondOK := m.second.Deadline()
	switch {
	case firstOK && secondOK:
		if secondDeadline.Before(firstDeadline) {
			return secondDeadline, true
		}
		return firstDeadline, true
	case firstOK:
		return firstDeadline, true
	default:
		return secondDeadline, secondOK
	}
}

// Done closes when either parent's Done channel closes.
func (m *mergedSignal) Done() <-chan struct{} { return m.done }

// Err reports the first parent's cancellation error.
func (m *mergedSignal) Err() error {
	if err := m.first.Err(); err != nil {
		return err
	}
	return m.second.Err()
}

// Value follows the agent signal, which owns the request's values.
func (m *mergedSignal) Value(key any) any { return m.first.Value(key) }

// AbortReason is the reason of the first aborted parent (DSH `signal.reason`).
// Go's context.Cause reads a cancelCtx's own cause through its internal value
// key, so a composite context cannot answer it; contextAbort consults this
// interface instead.
func (m *mergedSignal) AbortReason() error {
	if cause := context.Cause(m.first); cause != nil {
		return cause
	}
	return context.Cause(m.second)
}

// mergeSignals combines two cancellation contexts (DSH AbortSignal.any),
// preserving the reason of whichever aborts first.
func mergeSignals(first, second context.Context) context.Context {
	merged := &mergedSignal{first: first, second: second, done: make(chan struct{})}
	go func() {
		select {
		case <-first.Done():
		case <-second.Done():
		}
		close(merged.done)
	}()
	return merged
}

// regionDependencies binds the effective meter and summarizer hook.
func (e *BasicCompactionEngine) regionDependencies() RegionDependencies {
	return RegionDependencies{
		Meter: e.mustMeter(),
		Summarize: func(input SummarizationInput, s *session.Session, signal context.Context) (SummaryResult, error) {
			return e.summarize(input, s, signal)
		},
		Recover: func(cause error, s *session.Session, sourceEventSeqs []session.SessionSeq, signal context.Context) (bool, error) {
			return compaction.RecoverSummaryError(e.ctx, compaction.SummaryErrorPayload{
				Session: s, SourceEventSeqs: sourceEventSeqs, Error: cause, Signal: signal,
			})
		},
	}
}

// summarize replays the conversation region through one direct one-shot call.
func (e *BasicCompactionEngine) summarize(input SummarizationInput, s *session.Session, signal context.Context) (SummaryResult, error) {
	var answered *AnsweredRoute
	if e.answeredRoute != nil {
		answered = e.answeredRoute.StateOf(s)
	}
	target := e.conversationTarget(s, answered)
	config := e.Config
	if target != nil {
		policy := ResolveTargetPolicy(e.Config, *target)
		config.ResolvedPolicyFields = policy.ResolvedPolicyFields
	}
	return SummarizeWithLlm(e.ctx, SummaryConfig{
		SummarizationProvider: config.SummarizationProvider,
		SummarizationModel:    config.SummarizationModel,
		MaxTokens:             config.MaxTokens,
	}, input, s, nil, target, signal)
}

// meter resolves the tokenMeter service.
func (e *BasicCompactionEngine) meter() (*tokenmeter.TokenMeter, error) {
	meter, ok := e.ctx.Get(tokenmeter.Key)
	if !ok || meter == nil {
		return nil, errors.New("compaction-basic: the tokenMeter service is not available")
	}
	return meter, nil
}

func (e *BasicCompactionEngine) mustMeter() *tokenmeter.TokenMeter {
	meter, _ := e.meter()
	return meter
}

// registerAutomaticCompaction registers the automatic listeners.
func (e *BasicCompactionEngine) registerAutomaticCompaction() error {
	logResult := func(result compaction.CompactionResult, trigger string) {
		e.ctx.Logger().Info(fmt.Sprintf(
			"compaction (%s): shadowed %d surface nodes (seqs %d-%d, ~%v tokens)",
			trigger, len(result.ShadowedSeqs), result.ShadowedRange.Start, result.ShadowedRange.End, result.ShadowedTokenCount), nil)
	}
	if _, err := coreagent.OnPreStep(e.ctx, func(c context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		if c != nil && c.Err() != nil {
			return next()
		}
		switched := switchedHeader(payload.Agent.Session().RequestHeader(), payload.ModelSelection)
		if switched != nil {
			agentContext := compaction.CompactionAgentContext{
				Session: payload.Agent.Session(), Options: optionsOf(payload.Agent),
			}
			result, err := e.compactPressure(agentContext, *switched, c, true)
			if err != nil {
				if abortErr := contextAbort(c); abortErr != nil {
					return coreagent.PreStepDecision{}, abortErr
				}
				return coreagent.PreStepDecision{}, llm.NewLlmError(
					fmt.Sprintf("Cannot switch to %s/%s: context compaction failed: %v. The previous request model is preserved; retry or select a model with a larger context window.",
						payload.ModelSelection.Provider, payload.ModelSelection.Model, err),
					"MODEL_SWITCH_COMPACTION_FAILED", &llm.LlmErrorOptions{Cause: err})
			}
			if result != nil {
				logResult(*result, "model switch")
			}
			return next()
		}
		agentContext := compaction.CompactionAgentContext{Session: payload.Agent.Session(), Options: optionsOf(payload.Agent)}
		result, err := e.compactIfNeeded(agentContext, compaction.TriggerPressure, c)
		if err != nil {
			var configError *TargetPressureConfigError
			if errors.As(err, &configError) {
				e.mu.Lock()
				warned := e.warnedPressureTargets[configError.TargetKey]
				e.warnedPressureTargets[configError.TargetKey] = true
				e.mu.Unlock()
				if warned {
					return next()
				}
			}
			e.ctx.Logger().Warn(fmt.Sprintf("step compaction failed: %v; continuing the turn", err), nil)
			return next()
		}
		if result != nil {
			logResult(*result, "step pressure")
		}
		return next()
	}); err != nil {
		return err
	}
	if _, err := coreagent.OnStatus(e.ctx, func(payload coreagent.StatusPayload) error {
		if payload.Status != coreagent.StatusIdle {
			return nil
		}
		e.mu.Lock()
		delete(e.overflowRetries, payload.Agent)
		e.mu.Unlock()
		return nil
	}); err != nil {
		return err
	}
	// A successful response starts a fresh overflow-recovery sequence even
	// when tool calls continue the same turn into another request.
	if _, err := session.OnEvent(e.ctx, func(subject *session.Session, event session.SessionEvent) {
		if event.Type != session.EventAssistantMessage {
			return
		}
		e.mu.Lock()
		agent, ok := e.overflowAgents[subject]
		if ok {
			delete(e.overflowRetries, agent)
		}
		e.mu.Unlock()
	}); err != nil {
		return err
	}
	if _, err := coreagent.OnRequestError(e.ctx, func(c context.Context, payload coreagent.RequestErrorPayload, next func() (*coreagent.RequestErrorAction, error)) (*coreagent.RequestErrorAction, error) {
		if payload.Failure.Code != llm.ContextWindowExceededCode || (c != nil && c.Err() != nil) {
			return next()
		}
		subject := payload.Agent.Session()
		e.mu.Lock()
		e.overflowAgents[subject] = payload.Agent
		retries := e.overflowRetries[payload.Agent]
		e.mu.Unlock()
		target := routedTarget(subject)
		if target == nil {
			return next()
		}
		policy := ResolveTargetPolicy(e.Config, *target)
		if retries >= policy.MaxOverflowRetries {
			return next()
		}

		generation := subject.Surface().ReplaceGeneration()
		agentContext := compaction.CompactionAgentContext{Session: subject, Options: optionsOf(payload.Agent)}
		result, recoveryErr := e.compactIfNeeded(agentContext, compaction.TriggerContextOverflow, c)
		if recoveryErr != nil {
			// A model-free prune can land before later summary work fails.
			// That durable reduction is sufficient retry proof; do not discard
			// it just because the optional second phase failed. Cancellation
			// still wins.
			if (c == nil || c.Err() == nil) && subject.Surface().ReplaceGeneration() > generation {
				e.ctx.Logger().Warn(fmt.Sprintf(
					"context-overflow compaction failed after durable surface progress: %v; retrying from the replacement surface",
					recoveryErr), nil)
				e.setOverflowRetries(payload.Agent, retries+1)
				return &coreagent.RequestErrorAction{Kind: coreagent.RequestErrorRetry}, nil
			}
			e.ctx.Logger().Warn(fmt.Sprintf(
				"context-overflow compaction failed: %v; %s", recoveryErr, map[bool]string{
					true:  "cancellation prevents retry",
					false: "preserving the original request error",
				}[c != nil && c.Err() != nil]), nil)
			return next()
		}
		if (c != nil && c.Err() != nil) || subject.Surface().ReplaceGeneration() <= generation {
			return next()
		}
		if result != nil {
			logResult(*result, "context overflow recovery")
		}
		e.setOverflowRetries(payload.Agent, retries+1)
		return &coreagent.RequestErrorAction{Kind: coreagent.RequestErrorRetry}, nil
	}); err != nil {
		return err
	}
	return nil
}

// setOverflowRetries records one agent's overflow-recovery attempt count.
func (e *BasicCompactionEngine) setOverflowRetries(agent coreagent.Agent, retries int) {
	e.mu.Lock()
	e.overflowRetries[agent] = retries
	e.mu.Unlock()
}

// switchedHeader is the header a step on a newly selected route will request
// under, or nil when the selection keeps the latest durable route.
func switchedHeader(previous *session.EpochHeader, selection coreagent.ModelSelection) *session.EpochHeader {
	if previous == nil || completeRoute(previous.Config.Provider, previous.Config.Model) == nil {
		return nil
	}
	if previous.Config.Provider == selection.Provider && previous.Config.Model == selection.Model {
		return nil
	}
	config := previous.Config
	config.Provider = selection.Provider
	config.Model = selection.Model
	if selection.ReasoningEffort == "" {
		config.ReasoningEffort = ""
	} else {
		config.ReasoningEffort = selection.ReasoningEffort
	}
	// A previous output cap carries over only when the caller set it, so the
	// destination adapter materializes its own defaults.
	if previous.AdapterDefaults != nil && previous.AdapterDefaults.MaxTokens {
		config.MaxTokens = nil
	}
	header := session.CanonicalHeader(session.EpochHeader{Config: config, Tools: previous.Tools})
	return &header
}

// optionsOf reads one agent's routing options.
func optionsOf(a coreagent.Agent) compaction.CompactionAgentOptions {
	if a == nil || a.Options() == nil {
		return compaction.CompactionAgentOptions{}
	}
	return compaction.CompactionAgentOptions{Provider: a.Options().Provider, Model: a.Options().Model}
}

// Plugin is the `compaction-basic` Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements the DSH `inject`.
func (*Plugin) Inject() []string {
	return []string{llm.ServiceName, tokenmeter.ServiceName, session.ServiceName, sp.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config BasicCompactionConfig
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	keys := []string{}
	if raw, ok := value.(map[string]any); ok {
		for key := range raw {
			keys = append(keys, key)
		}
	}
	resolved, err := ResolveConfig(config, keys)
	if err != nil {
		return err
	}
	engine := NewBasicCompactionEngine(ctx, resolved)
	handle, err := sp.Register(ctx, AnsweredRouteProjectionDefinition)
	if err != nil {
		return err
	}
	engine.answeredRoute = handle
	if _, err := ctx.Provide(compaction.Key, compaction.CompactionEngine(engine)); err != nil {
		return err
	}
	if resolved.Auto {
		return engine.registerAutomaticCompaction()
	}
	return nil
}
