// Port of DSH packages/experimental/timeline/src/reports.ts (scheduler and
// auxiliary-call mechanism adapted from kermanx/dsh-progress-check, MIT).
//
// Go-only structure: DSH's single-threaded event loop becomes one scheduler
// mutex. Listeners and timers update the work map under it; each admitted
// check runs in its own goroutine and releases the mutex around session
// writes, flushes, and model calls (see PARITY.md Deviations).

package timeline

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

type reportOutcome struct {
	ok      bool
	message string
}

type reportSnapshot struct {
	request      StoredRequest
	toolCount    int
	seq          int
	time         float64
	prefixLength int
}

type reportWork struct {
	agent           coreagent.Agent
	timer           Timer
	retryAt         map[int]float64
	snapshot        *reportSnapshot
	snapshotCurrent bool
	rollupSnapshot  *reportSnapshot
	covered         int
	lastEnd         float64
	running         bool
	cancel          context.CancelCauseFunc
	requestSignal   context.Context
}

// rollupBatch combines unconsumed children once the level's elapsed-time
// threshold is reached.
func rollupBatch(reports []IntervalReport, level int, period float64, policy string, now float64) []IntervalReport {
	createdOrEnd := func(item IntervalReport) float64 {
		if item.CreatedAt != nil {
			return *item.CreatedAt
		}
		return item.End
	}
	var parents []IntervalReport
	used := map[string]bool{}
	for _, item := range reports {
		if item.Level == level && item.Policy == policy {
			parents = append(parents, item)
			for _, child := range item.Children {
				used[child] = true
			}
		}
	}
	available := []IntervalReport{}
	for _, item := range reports {
		if item.Level == level-1 && item.Policy == policy && max(item.End, createdOrEnd(item)) <= now && !used[item.ID] {
			available = append(available, item)
		}
	}
	slices.SortStableFunc(available, func(a, b IntervalReport) int {
		switch {
		case a.End < b.End:
			return -1
		case a.End > b.End:
			return 1
		}
		return 0
	})
	var start float64
	if len(parents) == 0 {
		start = now
		if len(available) > 0 {
			start = available[0].Start
		}
	} else {
		for _, item := range parents {
			start = max(start, item.End, createdOrEnd(item))
		}
	}
	if now-start >= period {
		return available
	}
	return nil
}

type reportScheduler struct {
	ctx      cordis.Context
	config   *Config
	storage  *TimelineStorage
	owns     OwnsAgent
	disabled error

	mu      sync.Mutex
	work    map[session.SessionID]*reportWork
	order   []*reportWork
	enabled bool
	stopped bool
	active  int
	pending sync.WaitGroup
	// outcomes receives each finished check (tests); nil drops them.
	outcomes chan<- reportOutcome
}

// installReports checks elapsed thresholds while active; idle Sessions catch
// up on their next turn.
func installReports(ctx cordis.Context, config *Config, storage *TimelineStorage, owns OwnsAgent) (*reportScheduler, error) {
	r := &reportScheduler{
		ctx: ctx, config: config, storage: storage, owns: owns,
		disabled: errors.New("Timeline interval reports disabled"),
		work:     map[session.SessionID]*reportWork{},
		enabled:  config.ReportsEnabled(),
	}
	if _, err := ctx.On("loader/volatile-update", func([]cordis.Value) cordis.EventResult {
		r.volatileUpdate()
		return cordis.Continue()
	}); err != nil {
		return nil, err
	}
	if _, err := coreagent.OnCreated(ctx, func(_ context.Context, payload coreagent.CreatedPayload) error {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.attach(payload.Agent)
		return nil
	}); err != nil {
		return nil, err
	}
	if _, err := coreagent.OnStatus(ctx, func(payload coreagent.StatusPayload) error {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.attach(payload.Agent)
		entry := r.work[payload.Agent.Session().ID()]
		if entry == nil {
			return nil
		}
		if payload.Status == coreagent.StatusIdle {
			r.pause(entry)
		} else {
			r.arm(entry)
			r.pump()
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if _, err := coreagent.OnDisposed(ctx, func(payload coreagent.DisposedPayload) error {
		r.mu.Lock()
		defer r.mu.Unlock()
		id := payload.Agent.Session().ID()
		entry := r.work[id]
		if entry == nil {
			return nil
		}
		r.pause(entry)
		if entry.cancel != nil {
			entry.cancel(errors.New("Agent disposed"))
		}
		r.remove(id)
		return nil
	}); err != nil {
		return nil, err
	}
	if _, err := scope.OnWithOptions(ctx, session.EventSessionEvent, cordis.EventOptions{Global: true}, func(args []cordis.Value) cordis.EventResult {
		if len(args) < 2 {
			return cordis.Continue()
		}
		s, ok := args[0].(*session.Session)
		event, isEvent := args[1].(session.SessionEvent)
		if !ok || s == nil || !isEvent {
			return cordis.Continue()
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		entry := r.work[s.ID()]
		if entry == nil {
			return cordis.Continue()
		}
		if event.SurfaceOp != nil {
			entry.snapshotCurrent = false
		}
		switch event.Type {
		case session.EventTurnEnd:
			entry.snapshot = nil
		case session.EventTurnStart:
			r.pump()
		}
		return cordis.Continue()
	}); err != nil {
		return nil, err
	}
	if _, err := coreagent.OnWaterfallWithOptions(ctx, coreagent.EventRequest, cordis.EventOptions{Global: true},
		func(c context.Context, payload coreagent.RequestPayload, next func() (llm.LlmCallConfig, error)) (llm.LlmCallConfig, error) {
			r.mu.Lock()
			if entry := r.work[payload.Agent.Session().ID()]; entry != nil {
				entry.requestSignal = c
			}
			r.mu.Unlock()
			return next()
		}); err != nil {
		return nil, err
	}
	// The LLM dispatcher is global. The scoped admission map limits its consumers.
	if _, err := ctx.OnWaterfallWithOptions(llm.EventStream, cordis.EventOptions{Global: true, Prepend: true}, func(args []cordis.Value, next *cordis.WaterfallNext) cordis.Value {
		if len(args) > 0 {
			if options, ok := args[0].(*llm.GenerateOptions); ok && options != nil {
				r.observe(options)
			}
		}
		return next.Next()
	}); err != nil {
		return nil, err
	}
	if _, err := ctx.EffectLabeled("timeline: timers and requests", func() cordis.Effect {
		return cordis.Effect{func() {
			r.mu.Lock()
			r.stopped = true
			for _, entry := range r.order {
				r.pause(entry)
				if entry.cancel != nil {
					entry.cancel(errors.New("Timeline unloaded"))
				}
			}
			r.work = map[session.SessionID]*reportWork{}
			r.order = nil
			r.mu.Unlock()
			r.pending.Wait()
		}}
	}); err != nil {
		return nil, err
	}
	if registry, ok := cordis.Get(ctx, coreagent.Key); ok && registry != nil {
		r.mu.Lock()
		for _, agent := range registry.List() {
			r.attach(agent)
		}
		r.mu.Unlock()
	}
	if reportSchedulerHook != nil {
		reportSchedulerHook(r)
	}
	return r, nil
}

// reportSchedulerHook observes each installed scheduler (test seam: fake
// timers need to know when admitted checks have settled).
var reportSchedulerHook func(*reportScheduler)

// busy reports whether an admitted check is still running (test seam).
func (r *reportScheduler) busy() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.active > 0
}

func (r *reportScheduler) stateOf(entry *reportWork) *TimelineState {
	return r.storage.StateOf(entry.agent.Session())
}

func (r *reportScheduler) pause(entry *reportWork) {
	if entry.timer != nil {
		entry.timer.Stop()
	}
	entry.timer = nil
}

func (r *reportScheduler) remove(id session.SessionID) {
	entry := r.work[id]
	delete(r.work, id)
	r.order = slices.DeleteFunc(r.order, func(item *reportWork) bool { return item == entry })
}

func (r *reportScheduler) arm(entry *reportWork) {
	if r.stopped || !r.enabled || r.work[entry.agent.Session().ID()] != entry ||
		entry.agent.Status() != coreagent.StatusRunning || !r.owns(entry.agent) ||
		!r.storage.Available(entry.agent.Session()) || entry.timer != nil || entry.running {
		return
	}
	// Only active Agents own a minute tick; saved coverage owns every deadline.
	var timer Timer
	timer = afterFunc(time.Duration(MinuteMs)*time.Millisecond, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if entry.timer != timer {
			return
		}
		entry.timer = nil
		r.pump()
	})
	entry.timer = timer
}

func (r *reportScheduler) attach(agent coreagent.Agent) {
	if agent == nil {
		return
	}
	s := agent.Session()
	if _, ok := r.work[s.ID()]; ok || !r.storage.Available(s) || s.Header().Origin == session.OriginSubagent || !r.owns(agent) {
		return
	}
	state := r.storage.StateOf(s)
	entry := &reportWork{agent: agent, retryAt: map[int]float64{}, covered: state.Covered, lastEnd: state.LastReportEnd}
	r.work[s.ID()] = entry
	r.order = append(r.order, entry)
	r.arm(entry)
}

// flush runs without the scheduler mutex.
func (r *reportScheduler) flush(entry *reportWork) error {
	ok, err := r.storage.flush(entry.agent.Session())
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("Timeline requires durable session persistence")
	}
	// A failed Session flush can follow a durable report. A recovered flush acknowledges it once.
	state := r.stateOf(entry)
	r.mu.Lock()
	if state.LastReportEnd > entry.lastEnd {
		entry.covered = state.Covered
		entry.lastEnd = state.LastReportEnd
	}
	r.mu.Unlock()
	return nil
}

func (r *reportScheduler) baseStart(entry *reportWork, state *TimelineState, now float64) float64 {
	if state.ToolCount == 0 && state.LastReportEnd == float64(entry.agent.Session().Header().CreatedAt) {
		if state.Activity.Open != nil {
			return *state.Activity.Open
		}
		return now
	}
	return entry.lastEnd
}

func (r *reportScheduler) baseDue(entry *reportWork, now, period float64) bool {
	state := r.stateOf(entry)
	start := r.baseStart(entry, state, now)
	last := start
	for _, report := range state.View.Reports {
		if report.Level == 0 {
			created := report.End
			if report.CreatedAt != nil {
				created = *report.CreatedAt
			}
			last = max(last, created)
		}
	}
	if now-last < period {
		return false
	}
	activity := state.Activity
	return state.ToolCount > entry.covered || activity.OlderWorkMs > 0 ||
		len(activeRanges(activity, start, now)) > 0 || (activity.Open != nil && *activity.Open == now)
}

func (r *reportScheduler) baseEnd(entry *reportWork, now float64) (float64, bool) {
	count := r.stateOf(entry).ToolCount
	if count == entry.covered {
		return now, true
	}
	snapshot := entry.snapshot
	if snapshot == nil || snapshot.toolCount <= entry.covered {
		return 0, false
	}
	if snapshot.toolCount == count {
		return now, entry.snapshotCurrent
	}
	// Cover only the last complete request. A later tool batch keeps its own watermark.
	return snapshot.time, snapshot.time > entry.lastEnd && snapshot.time <= now
}

func (r *reportScheduler) ready(entry *reportWork, level int, now float64) bool {
	return now >= entry.retryAt[level]
}

func (r *reportScheduler) save(entry *reportWork, report IntervalReport, snapshot *reportSnapshot, children []IntervalReport, signal context.Context, settings summarySettings) error {
	if err := signalErr(signal); err != nil {
		return err
	}
	s := entry.agent.Session()
	result := report
	if report.Source == "model" {
		if snapshot == nil {
			return errors.New("Waiting for a complete model request")
		}
		var previous *Summary
		reports := r.stateOf(entry).View.Reports
		for index := len(reports) - 1; index >= 0; index-- {
			if item := reports[index]; item.Level == 0 && item.End <= report.Start {
				previous = &item.Summary
				break
			}
		}
		runtime, _ := cordis.Get(r.ctx, llm.Key)
		if runtime == nil {
			return errors.New("timeline: the llm service is not available")
		}
		summary, err := summarizeReport(runtime, summaryInput{
			draft: report, request: snapshot.request, previous: previous, children: children, settings: settings,
			record: func(request StoredRequest) error {
				if err := r.flush(entry); err != nil {
					return err
				}
				if err := signalErr(signal); err != nil {
					return err
				}
				sharesPrefix := len(children) == 0 && len(request.Messages) > 0 && len(snapshot.request.Messages) > 0 &&
					reflect.DeepEqual(request.Messages[0], snapshot.request.Messages[0])
				prefixLength := 0
				if sharesPrefix {
					prefixLength = snapshot.prefixLength
				}
				stored := request
				stored.Messages = request.Messages[min(prefixLength, len(request.Messages)):]
				return r.storage.Append(s, RecordRequest, func(*TimelineState) (any, error) {
					return RequestRecord{
						Version: 1, SessionID: string(s.ID()), ID: report.ID, ContextSeq: snapshot.seq,
						PrefixLength: prefixLength, Request: stored,
					}, nil
				})
			},
		}, signal)
		if err != nil {
			return err
		}
		result.Summary = summary
	}
	if err := signalErr(signal); err != nil {
		return err
	}
	if err := r.flush(entry); err != nil {
		return err
	}
	if err := r.storage.Append(s, RecordReport, func(*TimelineState) (any, error) {
		if err := signalErr(signal); err != nil {
			return nil, err
		}
		saved := result
		saved.CreatedAt = ptr(now())
		return ReportRecord{Version: 1, SessionID: string(s.ID()), Report: saved}, nil
	}); err != nil {
		return err
	}
	return r.flush(entry)
}

func (r *reportScheduler) settings() summarySettings {
	settings := summarySettings{
		IntervalMs: r.config.IntervalMs(), RollupFactors: r.config.RollupFactors(),
		Language: r.config.Language(), UILanguage: r.config.UILanguage(), LevelPrompts: r.config.LevelPrompts(),
		ReportMaxTokens: r.config.ReportMaxTokens(), SummaryPrompt: r.config.SummaryPrompt(),
		MaxResponseBytes: r.config.MaxResponseBytes(),
	}
	if effort, ok := r.config.ReportReasoningEffort(); ok {
		settings.ReportReasoningEffort = &effort
	}
	return settings
}

func reportPolicy(intervalMs float64, rollupFactors []float64) string {
	return stringify(append([]float64{intervalMs}, rollupFactors...))
}

type reportFailure struct {
	id  string
	err error
}

func (r *reportScheduler) check(entry *reportWork, signal context.Context) reportOutcome {
	id := newID("report", "")
	var failure *reportFailure
	attempt := func(level int, run func(requestSignal context.Context) error) error {
		requestSignal, cancel := context.WithCancelCause(signal)
		timer := afterFunc(time.Duration(r.config.TimeoutMs())*time.Millisecond, func() {
			cancel(errors.New("Timeline summary timed out"))
		})
		defer timer.Stop()
		defer cancel(nil)
		err := run(requestSignal)
		if err == nil {
			r.mu.Lock()
			delete(entry.retryAt, level)
			r.mu.Unlock()
			return nil
		}
		if signal.Err() != nil {
			return context.Cause(signal)
		}
		r.mu.Lock()
		entry.retryAt[level] = now() + MinuteMs
		r.mu.Unlock()
		failure = &reportFailure{id: id, err: err}
		return nil
	}
	err := func() error {
		r.mu.Lock()
		lastEnd := entry.lastEnd
		r.mu.Unlock()
		if r.stateOf(entry).LastReportEnd > lastEnd {
			if err := r.flush(entry); err != nil {
				return err
			}
		}
		// One operation keeps one policy/prompt snapshot, including any rollups it creates.
		settings := r.settings()
		policy := reportPolicy(settings.IntervalMs, settings.RollupFactors)
		r.mu.Lock()
		snapshot := entry.snapshot
		count := 0
		if snapshot != nil {
			count = snapshot.toolCount
		} else {
			count = r.stateOf(entry).ToolCount
		}
		current := now()
		var end *float64
		if r.ready(entry, 0, current) && r.baseDue(entry, current, settings.IntervalMs) {
			if value, ok := r.baseEnd(entry, current); ok {
				end = &value
			}
		}
		state := r.stateOf(entry)
		activity := state.Activity
		start := r.baseStart(entry, state, current)
		until := current
		if end != nil {
			until = *end
		}
		ranges := activeRanges(activity, start, until)
		workMs := 0.0
		if start == entry.lastEnd {
			workMs = activity.OlderWorkMs
		}
		for _, item := range ranges {
			workMs += item[1] - item[0]
		}
		source := "model"
		if count == entry.covered {
			source = "no-activity"
		}
		contextSeq := 0
		if snapshot != nil {
			contextSeq = snapshot.seq
		}
		draft := IntervalReport{
			ID: id, Level: 0, Start: start, End: until, Policy: policy, Children: []string{}, Source: source,
			ToolCount: max(0, count-entry.covered), Covered: count, ContextSeq: contextSeq,
			WorkMs: ptr(workMs), Ranges: ptr(ranges),
			Summary: Summary{
				Progress:      []string{fixedText(settings.Language, settings.UILanguage).NoActivity},
				Uncertainties: []string{}, UserActions: []string{},
			},
		}
		r.mu.Unlock()
		if end != nil {
			if err := attempt(0, func(requestSignal context.Context) error {
				return r.save(entry, draft, snapshot, nil, requestSignal, settings)
			}); err != nil {
				return err
			}
		}
		periods := reportPeriods(settings.IntervalMs, settings.RollupFactors)
		for index, period := range periods {
			if index == 0 {
				continue
			}
			childPeriod := periods[index-1]
			current := now()
			r.mu.Lock()
			ready := r.ready(entry, index, current)
			r.mu.Unlock()
			if !ready {
				continue
			}
			state := r.stateOf(entry)
			children := rollupBatch(state.View.Reports, index, period, policy, current)
			if len(children) == 0 {
				continue
			}
			first, last := children[0], children[len(children)-1]
			r.mu.Lock()
			rollupSnapshot := entry.rollupSnapshot
			r.mu.Unlock()
			if snapshot == nil && rollupSnapshot == nil && slices.ContainsFunc(children, func(item IntervalReport) bool { return item.Source == "model" }) {
				continue
			}
			id = newID("report", "")
			activity := state.Activity
			var combined *[]TimeRange
			merged := []TimeRange{}
			complete := true
			for _, child := range children {
				childRanges, ok := reportRanges(child, &activity)
				if !ok {
					complete = false
					break
				}
				merged = append(merged, childRanges...)
			}
			if complete {
				combined = ptr(mergeRanges(merged))
			}
			admitted := snapshot
			if admitted == nil {
				admitted = rollupSnapshot
			}
			route := admitted
			if selection := entry.agent.Model().Current(); admitted != nil && selection != nil {
				copied := *admitted
				copied.request = StoredRequest{
					Provider: selection.Provider, Model: selection.Model, SessionID: string(entry.agent.Session().ID()),
					Messages: []llm.Message{},
				}
				route = &copied
			}
			rollupSource := "no-activity"
			toolCount := 0
			workMs := 0.0
			childIDs := []string{}
			for _, item := range children {
				if item.Source != "no-activity" {
					rollupSource = "model"
				}
				toolCount += item.ToolCount
				if item.WorkMs != nil {
					workMs += *item.WorkMs
				} else {
					workMs += childPeriod
				}
				childIDs = append(childIDs, item.ID)
			}
			rollup := draft
			rollup.ID, rollup.Level, rollup.Start, rollup.End = id, index, first.Start, last.End
			rollup.Source, rollup.Covered, rollup.ContextSeq = rollupSource, last.Covered, last.ContextSeq
			rollup.ToolCount, rollup.Children, rollup.WorkMs, rollup.Ranges = toolCount, childIDs, ptr(workMs), combined
			if err := attempt(index, func(requestSignal context.Context) error {
				return r.save(entry, rollup, route, children, requestSignal, settings)
			}); err != nil {
				return err
			}
		}
		r.mu.Lock()
		delete(entry.retryAt, -1)
		r.mu.Unlock()
		return nil
	}()
	if err != nil {
		if context.Cause(signal) == r.disabled {
			return reportOutcome{ok: true}
		}
		r.mu.Lock()
		entry.retryAt[-1] = now() + MinuteMs
		r.mu.Unlock()
		failure = &reportFailure{id: id, err: err}
	}
	if failure == nil {
		return reportOutcome{ok: true}
	}
	message := failure.err.Error()
	s := entry.agent.Session()
	r.mu.Lock()
	current := !r.stopped && r.work[s.ID()] == entry
	r.mu.Unlock()
	if current {
		if store, ok := cordis.Get(r.ctx, session.Key); ok && store != nil {
			if live, ok := store.Get(s.ID()); ok && live == s {
				persistErr := r.storage.Append(s, RecordFailure, func(*TimelineState) (any, error) {
					return FailureRecord{Version: 1, SessionID: string(s.ID()), ID: failure.id, Message: message}, nil
				})
				if persistErr == nil {
					persistErr = r.flush(entry)
				}
				if persistErr != nil {
					r.ctx.Logger().Warn("Timeline persistence failed", map[string]any{"error": persistErr.Error()})
				}
				r.ctx.Logger().Warn("Timeline summary failed; retrying after one minute while active", map[string]any{"error": message})
			}
		}
	}
	return reportOutcome{ok: false, message: message}
}

// pump admits due Sessions up to maxConcurrent; the caller holds r.mu.
func (r *reportScheduler) pump() {
	if r.stopped || !r.enabled || r.active >= r.config.MaxConcurrent() {
		return
	}
	intervalMs, rollupFactors := r.config.IntervalMs(), r.config.RollupFactors()
	policy := reportPolicy(intervalMs, rollupFactors)
	periods := reportPeriods(intervalMs, rollupFactors)
	for _, entry := range slices.Clone(r.order) {
		if r.work[entry.agent.Session().ID()] != entry || entry.running || entry.agent.Status() != coreagent.StatusRunning ||
			!r.owns(entry.agent) || !r.storage.Available(entry.agent.Session()) {
			continue
		}
		current := now()
		due := false
		if r.ready(entry, -1, current) {
			if r.ready(entry, 0, current) && r.baseDue(entry, current, intervalMs) {
				_, due = r.baseEnd(entry, current)
			}
			if !due {
				for level, period := range periods {
					if level == 0 || !r.ready(entry, level, current) {
						continue
					}
					children := rollupBatch(r.stateOf(entry).View.Reports, level, period, policy, current)
					if len(children) > 0 && (entry.rollupSnapshot != nil ||
						!slices.ContainsFunc(children, func(item IntervalReport) bool { return item.Source != "no-activity" })) {
						due = true
						break
					}
				}
			}
		}
		if !due {
			r.arm(entry)
			continue
		}
		if r.active >= r.config.MaxConcurrent() {
			break
		}
		// An admitted Session goes behind Sessions still waiting for a slot.
		r.order = append(slices.DeleteFunc(r.order, func(item *reportWork) bool { return item == entry }), entry)
		r.pause(entry)
		r.active++
		signal, cancel := context.WithCancelCause(context.Background())
		entry.cancel = cancel
		entry.running = true
		r.pending.Add(1)
		// Session events are synchronous. Record writes run after their publication returns.
		go func() {
			outcome := r.check(entry, signal)
			r.mu.Lock()
			r.pause(entry)
			entry.running = false
			entry.cancel = nil
			cancel(nil)
			r.active--
			r.arm(entry)
			r.pump()
			outcomes := r.outcomes
			r.mu.Unlock()
			if outcomes != nil {
				outcomes <- outcome
			}
			r.pending.Done()
		}()
	}
}

func (r *reportScheduler) volatileUpdate() {
	r.mu.Lock()
	defer r.mu.Unlock()
	enabled := r.config.ReportsEnabled()
	if r.enabled == enabled {
		return
	}
	r.enabled = enabled
	if enabled {
		r.pump()
		return
	}
	for _, entry := range r.order {
		r.pause(entry)
		entry.snapshot = nil
		entry.rollupSnapshot = nil
		clear(entry.retryAt)
		if entry.cancel != nil {
			entry.cancel(r.disabled)
		}
	}
}

// observe captures the main-turn request of an owned Session (llm/stream).
func (r *reportScheduler) observe(options *llm.GenerateOptions) {
	r.mu.Lock()
	defer r.mu.Unlock()
	// Main requests have no declared purpose; an extension call may carry one.
	if !r.enabled || options.SessionID == "" || options.Purpose != "" {
		return
	}
	entry := r.work[session.SessionID(options.SessionID)]
	// Public Agent admission identifies the main turn across independent LLM module copies.
	// Compaction can share the turn signal; its public purpose keeps it out of main context.
	if entry == nil || options.Signal == nil || options.Signal != entry.requestSignal || options.Signal.Err() != nil {
		return
	}
	s := entry.agent.Session()
	messages, _ := s.DeriveMessages()
	prefixLength := len(options.Messages)
	for index, message := range options.Messages {
		if index >= len(messages) || !reflect.DeepEqual(message, messages[index]) {
			prefixLength = index
			break
		}
	}
	request := StoredRequest{
		Provider: options.Provider, Model: options.Model, SessionID: options.SessionID, System: options.System,
		Messages: slices.Clone(options.Messages), ReasoningEffort: string(options.ReasoningEffort),
		Temperature: options.Temperature, MaxTokens: options.MaxTokens, Stop: options.Stop,
	}
	entry.snapshot = &reportSnapshot{
		request: request, prefixLength: prefixLength, toolCount: r.stateOf(entry).ToolCount,
		seq: max(0, int(s.Seq())-1), time: now(),
	}
	entry.snapshotCurrent = true
	// Rollups retain routing metadata, not a second main-context snapshot after tool activity.
	rollup := *entry.snapshot
	rollup.prefixLength = 0
	rollup.request = StoredRequest{Provider: request.Provider, Model: request.Model, SessionID: options.SessionID, Messages: []llm.Message{}}
	entry.rollupSnapshot = &rollup
	r.pump()
}
