// Port of DSH packages/session/session-title/src/index.ts: log-backed session
// title service, deterministic fallback, and provider contract.

package sessiontitle

import (
	"context"
	"errors"
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	z "github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service `sessionTitle`.
const ServiceName = "sessionTitle"

// Key is the `sessionTitle` service key.
var Key = cordis.NewServiceKey[*SessionTitleService](ServiceName)

// EventSessionTitle is the latest-wins, log-only session title event. It
// never enters the model surface or derived history.
const EventSessionTitle = "session/title"

// copySessionTitleSource is a defensive copy of a logged title source.
func copySessionTitleSource(source SessionTitleSource) SessionTitleSource {
	out := SessionTitleSource{Kind: source.Kind, Provider: source.Provider}
	if source.Model != nil {
		model := *source.Model
		out.Model = &model
	}
	return out
}

// titleSnapshotFromState converts title event facts into a detached snapshot.
func titleSnapshotFromState(state TitleProjection) *SessionTitleSnapshot {
	return &SessionTitleSnapshot{
		SessionTitleEventData: SessionTitleEventData{
			Title:       state.Title,
			MessageSeqs: append([]session.SessionSeq{}, state.MessageSeqs...),
			Source:      copySessionTitleSource(state.Source),
		},
		EventSeq:  state.EventSeq,
		UpdatedAt: state.UpdatedAt,
	}
}

// FoldSessionTitle folds the latest logged title without consulting mutable
// metadata; nil when the log has no `session/title` event (or its payload
// does not decode).
func FoldSessionTitle(events []session.SessionEvent) *SessionTitleSnapshot {
	for i := len(events) - 1; i >= 0; i-- {
		event := events[i]
		if event.Type != EventSessionTitle {
			continue
		}
		data, err := session.DecodeData[SessionTitleEventData](event)
		if err != nil {
			return nil
		}
		return titleSnapshotFromState(TitleProjection{SessionTitleEventData: data, EventSeq: event.Seq, UpdatedAt: event.Time})
	}
	return nil
}

// validateTitleView is DSH's `z.string().min(1).nullable()` view schema.
func validateTitleView(view any) error {
	switch text := view.(type) {
	case nil:
		return nil
	case *string:
		if text == nil || *text != "" {
			return nil
		}
	case string:
		if text != "" {
			return nil
		}
	}
	return errors.New("invalid title view")
}

// TitleProjectionDefinition is the `title` unit: the latest logged title
// text and its client view (nil before the first title lands).
var TitleProjectionDefinition = sp.ProjectionDefinition[*string]{
	Key:          "title",
	StateVersion: 1,
	StateSchema: sp.DecodeJSONState(func(state *string) error {
		if state != nil && *state == "" {
			return errors.New("invalid title state")
		}
		return nil
	}),
	Init: func(session.SessionHeader, session.SessionLogOffset) *string { return nil },
	Apply: func(state *string, event session.SessionEvent) *string {
		if event.Type != EventSessionTitle {
			return state
		}
		data, err := session.DecodeData[struct {
			Title string `json:"title"`
		}](event)
		if err != nil || data.Title == "" {
			return state
		}
		title := data.Title
		return &title
	},
	Wire: &sp.Wire[*string]{
		ViewSchema: validateTitleView,
		View:       func(state *string) any { return state },
	},
}

// --- service ---------------------------------------------------------------

// Config is the required deterministic fallback and accepted-title limits.
type Config struct {
	// FallbackMaxWords is the maximum whitespace-delimited words in the built-in fallback.
	FallbackMaxWords int `json:"fallbackMaxWords"`
	// FallbackMaxBytes is the maximum UTF-8 bytes in the built-in fallback.
	FallbackMaxBytes int `json:"fallbackMaxBytes"`
	// MaxTitleBytes is the maximum UTF-8 bytes in any accepted title.
	MaxTitleBytes int `json:"maxTitleBytes"`
}

// ConfigSchema is the DSH `SessionTitleService.Config` schema.
var ConfigSchema = z.Object(
	z.Field("fallbackMaxWords", z.Number().Step(1).Min(1).Required()),
	z.Field("fallbackMaxBytes", z.Number().Step(1).Min(1).Required()),
	z.Field("maxTitleBytes", z.Number().Step(1).Min(1).Required()),
)

// SessionTitleInvalidError rejects an explicit user title whose text
// normalizes to empty — the one Rename failure that blames the input.
// Liveness and disposal failures stay plain errors.
type SessionTitleInvalidError struct{ Message string }

func (e *SessionTitleInvalidError) Error() string { return e.Message }

// SessionTitleAutomaticMode is the automatic generation cadence owned by a
// registered provider.
type SessionTitleAutomaticMode string

// Automatic modes.
const (
	AutomaticFirstPrompt SessionTitleAutomaticMode = "first-prompt"
	AutomaticAllPrompts  SessionTitleAutomaticMode = "all-prompts"
)

// SessionTitleProviderRequest is the immutable input supplied to one
// title-provider call.
type SessionTitleProviderRequest struct {
	// Session is the live session being titled.
	Session *session.Session
	// Messages are all eligible human messages through this generation revision.
	Messages []SessionTitleUserMessage
	// Route is the exact current logged main-request route, when recorded (nil = absent).
	Route *SessionTitleModelIdentity
	// CurrentTitle is the latest accepted title captured at invocation (nil
	// before any title is accepted).
	CurrentTitle *SessionTitleSnapshot
	// Signal cancels on supersession, disposal, or the explicit caller.
	Signal context.Context
}

// SessionTitleProviderResult is provider output before service-owned
// normalization and log acceptance.
type SessionTitleProviderResult struct {
	// Title is the proposed title text.
	Title string
	// MessageSeqs are the exact seqs from request.Messages used by this result.
	MessageSeqs []session.SessionSeq
	// Model is the auxiliary LLM route, when generation used a model.
	Model *SessionTitleModelIdentity
}

// SessionTitleProvider is one optional title implementation registered with
// the service.
type SessionTitleProvider struct {
	// ID is the stable id of the provider recorded with the title.
	ID SessionTitleProviderId
	// Automatic says when new human prompts start automatic generation.
	Automatic SessionTitleAutomaticMode
	// Generate produces one title revision; it must honor request.Signal.
	Generate func(request SessionTitleProviderRequest) (*SessionTitleProviderResult, error)
}

type userMessageData struct {
	Content []llm.ContentBlock `json:"content"`
	Source  struct {
		Kind string `json:"kind"`
	} `json:"source"`
}

// sessionTitleUserMessageOf extracts one eligible human text message from a
// session event.
func sessionTitleUserMessageOf(event session.SessionEvent) *SessionTitleUserMessage {
	if event.Type != session.EventUserMessage {
		return nil
	}
	data, err := session.DecodeData[userMessageData](event)
	if err != nil || data.Source.Kind != "user" {
		return nil
	}
	text := llm.ExtractTextContent(data.Content, llm.ExtractTextOptions{Separator: "\n"})
	if visibleLength(text) == 0 {
		return nil
	}
	return &SessionTitleUserMessage{Seq: event.Seq, Text: text}
}

// collectSessionTitleMessages collects eligible human text messages from a
// session log, in seq order, through throughSeq (nil = all).
func collectSessionTitleMessages(events []session.SessionEvent, throughSeq *session.SessionSeq) []SessionTitleUserMessage {
	messages := []SessionTitleUserMessage{}
	for _, event := range events {
		if throughSeq != nil && event.Seq > *throughSeq {
			break
		}
		if message := sessionTitleUserMessageOf(event); message != nil {
			messages = append(messages, *message)
		}
	}
	return messages
}

func validateTitleInput(state *TitleInputState) error {
	if state == nil {
		return errors.New("invalid title input state")
	}
	empty := state.First == nil && state.LastSeq == nil && state.Count == 0
	populated := state.First != nil && state.LastSeq != nil && state.Count > 0 && state.First.Seq <= *state.LastSeq
	if state.Count < 0 || (!empty && !populated) {
		return errors.New("title input state must pair its count with first and last message seqs")
	}
	return nil
}

var emptyTitleInput = &TitleInputState{}

// TitleInputProjectionDefinition is the bounded `titleInput` unit.
var TitleInputProjectionDefinition = sp.ProjectionDefinition[*TitleInputState]{
	Key:          "titleInput",
	StateVersion: 3,
	StateSchema:  sp.DecodeJSONState(validateTitleInput),
	Init:         func(session.SessionHeader, session.SessionLogOffset) *TitleInputState { return emptyTitleInput },
	Apply: func(state *TitleInputState, event session.SessionEvent) *TitleInputState {
		message := sessionTitleUserMessageOf(event)
		if message == nil {
			return state
		}
		first := state.First
		if first == nil {
			first = message
		}
		seq := message.Seq
		return &TitleInputState{First: first, Count: state.Count + 1, LastSeq: &seq}
	},
}

// providerRegistration is one exact provider registration generation.
type providerRegistration struct {
	provider SessionTitleProvider
	active   map[*task]struct{}
	closing  bool
}

// pendingAutomaticWork is automatic work waiting for the matching
// main-request header.
type pendingAutomaticWork struct {
	registration *providerRegistration
	revision     int
	throughSeq   session.SessionSeq
}

// activeProviderWork is the provider call currently allowed to commit.
type activeProviderWork struct {
	pendingAutomaticWork
	cancel   context.CancelCauseFunc
	signal   context.Context
	upstream context.Context
	stop     func() bool
}

// err is the work's cancellation cause, folding in the caller's signal
// synchronously (DSH AbortSignal.any propagates without a hop).
func (w *activeProviderWork) err() error {
	if w.upstream != nil && w.upstream.Err() != nil {
		w.cancel(context.Cause(w.upstream))
	}
	return aborted(w.signal)
}

// fallbackCall shares one queued fallback among concurrent callers.
type fallbackCall struct {
	done     chan struct{}
	snapshot *SessionTitleSnapshot
	err      error
}

// sessionTitleWorkState is mutable concurrency state scoped to one session.
type sessionTitleWorkState struct {
	revision int
	fallback *fallbackCall
	pending  *pendingAutomaticWork
	active   *activeProviderWork
}

// task is one tracked in-flight operation.
type task struct{ _ byte }

// SessionTitleService is the log-backed title fold plus asynchronous
// fallback generation and the optional provider registration.
type SessionTitleService struct {
	ctx         cordis.Context
	config      Config
	sessions    *session.SessionStore
	agents      *agent.AgentRegistry
	titleInput  *sp.ProjectionHandle[*TitleInputState]
	lifetime    context.Context
	endLifetime context.CancelCauseFunc

	mu           sync.Mutex
	settled      *sync.Cond
	registration *providerRegistration
	work         map[*session.Session]*sessionTitleWorkState
	inFlight     map[*task]struct{}
}

// NewSessionTitleService validates config (DSH constructor checks).
func NewSessionTitleService(ctx cordis.Context, config *Config) (*SessionTitleService, error) {
	if config == nil {
		return nil, errors.New("session-title: configuration is required")
	}
	for _, field := range []struct {
		name  string
		value int
	}{{"fallbackMaxWords", config.FallbackMaxWords}, {"fallbackMaxBytes", config.FallbackMaxBytes}, {"maxTitleBytes", config.MaxTitleBytes}} {
		if field.value <= 0 {
			return nil, fmt.Errorf("session-title: %s must be a positive integer", field.name)
		}
	}
	if config.FallbackMaxBytes > config.MaxTitleBytes {
		return nil, errors.New("session-title: fallbackMaxBytes must not exceed maxTitleBytes")
	}
	lifetime, end := context.WithCancelCause(context.Background())
	s := &SessionTitleService{
		ctx: ctx, config: *config, lifetime: lifetime, endLifetime: end,
		work: map[*session.Session]*sessionTitleWorkState{}, inFlight: map[*task]struct{}{},
	}
	s.settled = sync.NewCond(&s.mu)
	return s, nil
}

// Plugin is the Loader row `@deepseek-ai/dsh-session-title` (DSH default
// export SessionTitleService, inject sessions, sessionProjections, agents).
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return ServiceName }

// Inject implements the DSH `static inject`.
func (*Plugin) Inject() []string {
	return []string{session.ServiceName, sp.ServiceName, agent.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin (DSH constructor + Service.init).
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	if value == nil {
		return errors.New("session-title: configuration is required")
	}
	var config Config
	if err := z.Decode(value, &config); err != nil {
		return err
	}
	s, err := NewSessionTitleService(ctx, &config)
	if err != nil {
		return err
	}
	if err := s.init(); err != nil {
		return err
	}
	_, err = ctx.Provide(Key, s)
	return err
}

func (s *SessionTitleService) init() error {
	ctx := s.ctx
	sessions, _ := ctx.Get(session.Key)
	agents, _ := ctx.Get(agent.Key)
	if sessions == nil || agents == nil {
		return errors.New("session-title: missing injected service")
	}
	s.sessions, s.agents = sessions, agents
	if _, err := ctx.EffectLabeled("sessionTitle lifecycle", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			disposed := errors.New("session-title service disposed")
			s.endLifetime(disposed)
			s.mu.Lock()
			if s.registration != nil {
				s.registration.closing = true
			}
			s.registration = nil
			for _, state := range s.work {
				state.pending = nil
				if state.active != nil {
					state.active.cancel(disposed)
				}
			}
			s.drainLocked(func() int { return len(s.inFlight) })
			clear(s.work)
			s.mu.Unlock()
		})}
	}); err != nil {
		return err
	}
	if _, err := session.OnEvent(ctx, func(target *session.Session, event session.SessionEvent) {
		switch event.Type {
		case session.EventUserMessage:
			s.onUserMessage(target, event)
		case session.EventRequestHeader:
			s.onRequestHeader(target, event)
		}
	}); err != nil {
		return err
	}
	// DSH registers this with { global: true, prepend: true }.
	if _, err := ctx.OnWaterfallWithOptions(llm.EventStream, cordis.EventOptions{Global: true, Prepend: true}, func(args []cordis.Value, next *cordis.WaterfallNext) cordis.Value {
		if len(args) > 0 {
			if options, ok := args[0].(*llm.GenerateOptions); ok && options != nil {
				s.onMainRequest(options)
			}
		}
		return next.Next()
	}); err != nil {
		return err
	}
	if _, err := session.OnDisposed(ctx, func(target *session.Session) {
		s.mu.Lock()
		defer s.mu.Unlock()
		state := s.work[target]
		if state == nil {
			return
		}
		if state.active != nil {
			state.active.cancel(errors.New("session disposed during title generation"))
		}
		delete(s.work, target)
	}); err != nil {
		return err
	}
	if _, err := sp.Register(ctx, TitleProjectionDefinition); err != nil {
		return err
	}
	handle, err := sp.Register(ctx, TitleInputProjectionDefinition)
	if err != nil {
		return err
	}
	s.titleInput = handle
	return nil
}

// Name implements cordis.ServiceValue naming.
func (s *SessionTitleService) Name() string { return ServiceName }

// Get reads the latest folded title from one live or replayed session (nil
// before eligible input).
func (s *SessionTitleService) Get(target *session.Session) *SessionTitleSnapshot {
	return FoldSessionTitle(target.Events())
}

func (s *SessionTitleService) live(target *session.Session) bool {
	current, ok := s.sessions.Get(target.ID())
	return ok && current == target
}

func notLive(target *session.Session) error {
	return fmt.Errorf("session \"%s\" is not live in this store", target.ID())
}

// Rename accepts an explicit user title: it appends a `session/title` event
// with the `user` source, which pins the title (in-flight automatic
// generation is superseded and later user messages schedule none). A title
// that normalizes to empty fails with *SessionTitleInvalidError.
func (s *SessionTitleService) Rename(target *session.Session, title string) (*SessionTitleSnapshot, error) {
	if err := s.assertServiceActive(); err != nil {
		return nil, err
	}
	if !s.live(target) {
		return nil, notLive(target)
	}
	normalized, err := NormalizeSessionTitle(title, s.config.MaxTitleBytes)
	if err != nil {
		return nil, err
	}
	if normalized == "" {
		return nil, &SessionTitleInvalidError{Message: "session title must contain visible characters"}
	}
	s.mu.Lock()
	s.supersede(s.stateFor(target), "user rename superseded automatic title generation")
	s.mu.Unlock()
	if _, err := target.Append(EventSessionTitle, SessionTitleEventData{
		Title: normalized, MessageSeqs: []session.SessionSeq{}, Source: SessionTitleSource{Kind: SourceUser},
	}, nil); err != nil {
		return nil, err
	}
	snapshot := s.Get(target)
	if snapshot == nil {
		return nil, errors.New("renamed title failed to fold")
	}
	return snapshot, nil
}

func aborted(signal context.Context) error {
	if signal != nil && signal.Err() != nil {
		return context.Cause(signal)
	}
	return nil
}

// Refresh explicitly retries the registered provider, or materializes the
// built-in fallback when no provider is registered. It returns the latest
// accepted title, or nil when no eligible text exists. signal may be nil.
func (s *SessionTitleService) Refresh(target *session.Session, signal context.Context) (*SessionTitleSnapshot, error) {
	if err := aborted(signal); err != nil {
		return nil, err
	}
	if err := s.assertServiceActive(); err != nil {
		return nil, err
	}
	if !s.live(target) {
		return nil, notLive(target)
	}
	input := s.titleInputOf(target)
	s.mu.Lock()
	registration := s.registration
	if registration == nil || registration.closing || input.LastSeq == nil {
		s.mu.Unlock()
		// Explicit refresh is the unpin even without a provider: a standing
		// user title must not short-circuit ensureFallback into a no-op.
		current := s.Get(target)
		if current != nil && current.Source.Kind == SourceUser && input.First != nil {
			if err := s.appendFallback(target, *input.First); err != nil {
				return nil, err
			}
			if err := aborted(signal); err != nil {
				return nil, err
			}
			return s.Get(target), nil
		}
		fallback, err := s.ensureFallback(target)
		if err != nil {
			return nil, err
		}
		if err := aborted(signal); err != nil {
			return nil, err
		}
		return fallback, nil
	}
	state := s.stateFor(target)
	revision := s.supersede(state, "explicit title refresh superseded older generation")
	work := s.activate(pendingAutomaticWork{registration: registration, revision: revision, throughSeq: *input.LastSeq}, state, signal)
	s.mu.Unlock()
	var route *SessionTitleModelIdentity
	if header := target.RequestHeader(); header != nil {
		route = &SessionTitleModelIdentity{Provider: header.Config.Provider, Model: header.Config.Model}
	}
	return s.startProvider(target, work, route)
}

// Register registers the sole optional title provider, owned by ctx (DSH:
// the service proxy's caller context). Disposal aborts its pending and
// active work and returns once its active calls quiesce; a replacement may
// register once disposal has started, and the closing provider's late
// results never commit.
func (s *SessionTitleService) Register(ctx cordis.Context, provider SessionTitleProvider) (func(), error) {
	if err := validateProvider(provider); err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.registration != nil && !s.registration.closing {
		id := s.registration.provider.ID
		s.mu.Unlock()
		return nil, fmt.Errorf("session-title provider \"%s\" is already registered", id)
	}
	s.mu.Unlock()
	registration := &providerRegistration{provider: provider, active: map[*task]struct{}{}}
	disposer, err := ctx.EffectLabeled("sessionTitle.register()", func() cordis.Effect {
		s.mu.Lock()
		s.registration = registration
		s.mu.Unlock()
		return cordis.Effect{cordis.CleanupOf(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			registration.closing = true
			reason := fmt.Errorf("session-title provider \"%s\" was disposed", provider.ID)
			for _, state := range s.work {
				if state.pending != nil && state.pending.registration == registration {
					state.pending = nil
				}
				if state.active != nil && state.active.registration == registration {
					state.active.cancel(reason)
				}
			}
			s.drainLocked(func() int { return len(registration.active) })
			if s.registration == registration {
				s.registration = nil
			}
		})}
	})
	if err != nil {
		return nil, err
	}
	return disposer.Dispose, nil
}

func validateProvider(provider SessionTitleProvider) error {
	if provider.ID == "" {
		return errors.New("session-title provider id must be a non-empty string")
	}
	if provider.Automatic != AutomaticFirstPrompt && provider.Automatic != AutomaticAllPrompts {
		return errors.New("session-title provider automatic mode is invalid")
	}
	if provider.Generate == nil {
		return fmt.Errorf("session-title provider \"%s\" requires generate()", provider.ID)
	}
	return nil
}

// onUserMessage schedules current-provider work; activation-time messages
// only request the fallback.
func (s *SessionTitleService) onUserMessage(target *session.Session, event session.SessionEvent) {
	if sessionTitleUserMessageOf(event) == nil {
		return
	}
	fiber := s.ctx.Fiber()
	if fiber != nil && fiber.State() == cordis.Loading {
		s.deferTask(func() {
			_ = fiber.AwaitSettled()
			if s.serviceActive() && s.live(target) {
				_, _ = s.ensureFallback(target)
			}
		}, false)
		return
	}
	if !s.serviceActive() {
		return
	}
	// A user rename pins the title: no automatic revision may override it.
	current := s.Get(target)
	if current != nil && current.Source.Kind == SourceUser {
		return
	}
	s.mu.Lock()
	registration := s.registration
	if registration != nil && !registration.closing {
		count := s.titleInputOf(target).Count
		header := target.Header()
		shouldSchedule := registration.provider.Automatic == AutomaticAllPrompts ||
			(!header.IsSeeded && header.Origin != session.OriginSubagent && count == 1 && current == nil)
		if shouldSchedule {
			state := s.stateFor(target)
			revision := s.supersede(state, "newer user message superseded title generation")
			state.pending = &pendingAutomaticWork{registration: registration, revision: revision, throughSeq: event.Seq}
		}
	}
	s.mu.Unlock()
	s.deferTask(func() {
		if _, err := s.ensureFallback(target); err != nil {
			if !s.serviceActive() {
				return
			}
			s.ctx.Logger().Warn(fmt.Sprintf("session \"%s\": fallback title update failed: %v", target.ID(), err), nil)
		}
	}, true)
}

// onRequestHeader starts pending automatic work only after its exact
// main-request route is logged.
func (s *SessionTitleService) onRequestHeader(target *session.Session, event session.SessionEvent) {
	if !s.serviceActive() {
		return
	}
	s.mu.Lock()
	state := s.work[target]
	if state == nil || state.pending == nil || state.pending.throughSeq >= event.Seq {
		s.mu.Unlock()
		return
	}
	pending := state.pending
	s.mu.Unlock()
	data, err := session.DecodeData[session.RequestHeaderData](event)
	if err != nil {
		return
	}
	s.startPending(target, state, pending, SessionTitleModelIdentity{Provider: data.Header.Config.Provider, Model: data.Header.Config.Model})
}

// onMainRequest starts unchanged-route work from the marked loop request
// after its header fold is current.
func (s *SessionTitleService) onMainRequest(options *llm.GenerateOptions) {
	if !s.serviceActive() || options.SessionID == "" || !llm.IsAgentLoopRequest(options) {
		return
	}
	target, ok := s.sessions.Get(session.SessionID(options.SessionID))
	if !ok {
		return
	}
	s.mu.Lock()
	state := s.work[target]
	var pending *pendingAutomaticWork
	if state != nil {
		pending = state.pending
	}
	s.mu.Unlock()
	if pending == nil {
		return
	}
	boundary := s.agents.TurnBoundaryOf(target)
	route := target.RequestHeader()
	if boundary == nil || boundary.LastStepBoundary == nil || boundary.LastStepBoundary.Kind != "start" ||
		route == nil || route.Config.Provider != options.Provider || route.Config.Model != options.Model {
		return
	}
	s.startPending(target, state, pending, SessionTitleModelIdentity{Provider: options.Provider, Model: options.Model})
}

// startPending consumes one pending revision and schedules its non-blocking
// provider call.
func (s *SessionTitleService) startPending(target *session.Session, state *sessionTitleWorkState, pending *pendingAutomaticWork, route SessionTitleModelIdentity) {
	s.mu.Lock()
	if state.pending == pending {
		state.pending = nil
	}
	s.mu.Unlock()
	s.deferTask(func() {
		s.mu.Lock()
		if s.registration != pending.registration || pending.registration.closing ||
			s.work[target] != state || state.revision != pending.revision {
			s.mu.Unlock()
			return
		}
		work := s.activate(*pending, state, nil)
		s.mu.Unlock()
		if _, err := s.startProvider(target, work, &route); err != nil {
			if work.signal.Err() != nil || !s.serviceActive() {
				return
			}
			s.ctx.Logger().Warn(fmt.Sprintf("session \"%s\": automatic title generation failed: %v", target.ID(), err), nil)
		}
	}, true)
}

// startProvider runs one tracked provider call after publishing its active
// revision.
func (s *SessionTitleService) startProvider(target *session.Session, work *activeProviderWork, route *SessionTitleModelIdentity) (*SessionTitleSnapshot, error) {
	token := s.track(work.registration)
	defer s.untrack(token, work.registration)
	return s.runProvider(target, work, route)
}

// runProvider executes and accepts one current provider revision.
func (s *SessionTitleService) runProvider(target *session.Session, work *activeProviderWork, route *SessionTitleModelIdentity) (snapshot *SessionTitleSnapshot, err error) {
	defer func() {
		work.stop()
		s.mu.Lock()
		if state := s.work[target]; state != nil && state.active == work {
			state.active = nil
		}
		s.mu.Unlock()
	}()
	if err := s.assertCurrent(target, work); err != nil {
		return nil, err
	}
	if _, err := s.ensureFallback(target); err != nil {
		return nil, err
	}
	if err := s.assertCurrent(target, work); err != nil {
		return nil, err
	}
	// One snapshot supplies both inputs: messages stop at the scheduled
	// watermark, while the current title is not bounded by that watermark.
	events := target.Events()
	messages := collectSessionTitleMessages(events, &work.throughSeq)
	result, err := safeGenerate(work.registration.provider, SessionTitleProviderRequest{
		Session: target, Messages: messages, Route: route, CurrentTitle: FoldSessionTitle(events), Signal: work.signal,
	})
	if err != nil {
		return nil, err
	}
	if err := s.assertCurrent(target, work); err != nil {
		return nil, err
	}
	accepted, err := s.validateResult(result, messages)
	if err != nil {
		return nil, err
	}
	if _, err := target.Append(EventSessionTitle, SessionTitleEventData{
		Title:       accepted.Title,
		MessageSeqs: append([]session.SessionSeq{}, accepted.MessageSeqs...),
		Source:      SessionTitleSource{Kind: SourceProvider, Provider: work.registration.provider.ID, Model: accepted.Model},
	}, nil); err != nil {
		return nil, err
	}
	return s.Get(target), nil
}

// PanicError is a provider panic contained as a failure.
type PanicError struct{ Value any }

func (e *PanicError) Error() string { return fmt.Sprint(e.Value) }

func safeGenerate(provider SessionTitleProvider, request SessionTitleProviderRequest) (result *SessionTitleProviderResult, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			if failure, ok := recovered.(error); ok {
				err = failure
			} else {
				err = &PanicError{recovered}
			}
		}
	}()
	return provider.Generate(request)
}

var errInvalidSeqs = errors.New("session-title provider messageSeqs must be unique, ordered seqs from the request")

// validateResult validates and normalizes provider output against the
// supplied message snapshot.
func (s *SessionTitleService) validateResult(result *SessionTitleProviderResult, messages []SessionTitleUserMessage) (*SessionTitleProviderResult, error) {
	if result == nil {
		return nil, errors.New("session-title provider returned an invalid result")
	}
	title, err := NormalizeSessionTitle(result.Title, s.config.MaxTitleBytes)
	if err != nil {
		return nil, err
	}
	if title == "" {
		return nil, errors.New("session-title provider returned an empty title")
	}
	if len(result.MessageSeqs) == 0 {
		return nil, errors.New("session-title provider must identify at least one source message seq")
	}
	order := make(map[session.SessionSeq]int, len(messages))
	for index, message := range messages {
		order[message.Seq] = index
	}
	seqs := []session.SessionSeq{}
	previous := -1
	for _, seq := range result.MessageSeqs {
		if seq < 0 || seq > session.MaxSafeInteger {
			return nil, errInvalidSeqs
		}
		index, ok := order[seq]
		if !ok || index <= previous {
			return nil, errInvalidSeqs
		}
		seqs = append(seqs, seq)
		previous = index
	}
	var model *SessionTitleModelIdentity
	if result.Model != nil {
		if result.Model.Provider == "" || result.Model.Model == "" {
			return nil, errors.New("session-title provider result model must contain non-empty provider and model strings")
		}
		copied := *result.Model
		model = &copied
	}
	return &SessionTitleProviderResult{Title: title, MessageSeqs: seqs, Model: model}, nil
}

// assertCurrent fails a completion whose provider, revision, session, or
// signal is stale.
func (s *SessionTitleService) assertCurrent(target *session.Session, work *activeProviderWork) error {
	if err := s.assertServiceActive(); err != nil {
		return err
	}
	if err := work.err(); err != nil {
		return err
	}
	s.mu.Lock()
	state := s.work[target]
	stale := s.registration != work.registration || state == nil || state.active != work || state.revision != work.revision
	s.mu.Unlock()
	if stale || !s.live(target) {
		return errors.New("session title generation state changed without cancellation")
	}
	return nil
}

// activate creates and publishes an active provider call from one fixed
// revision (s.mu held).
func (s *SessionTitleService) activate(pending pendingAutomaticWork, state *sessionTitleWorkState, upstream context.Context) *activeProviderWork {
	signal, cancel := context.WithCancelCause(s.lifetime)
	stop := func() bool { return true }
	if upstream != nil {
		stop = context.AfterFunc(upstream, func() { cancel(context.Cause(upstream)) })
	}
	work := &activeProviderWork{pendingAutomaticWork: pending, cancel: cancel, signal: signal, upstream: upstream, stop: stop}
	state.active = work
	return work
}

// supersede aborts older active work and reserves the next session-local
// revision (s.mu held).
func (s *SessionTitleService) supersede(state *sessionTitleWorkState, reason string) int {
	if state.active != nil {
		state.active.cancel(errors.New(reason))
	}
	state.pending = nil
	state.revision++
	return state.revision
}

// stateFor returns mutable work state for one session (s.mu held).
func (s *SessionTitleService) stateFor(target *session.Session) *sessionTitleWorkState {
	state := s.work[target]
	if state == nil {
		state = &sessionTitleWorkState{}
		s.work[target] = state
	}
	return state
}

func (s *SessionTitleService) titleInputOf(target *session.Session) *TitleInputState {
	return s.titleInput.StateOf(target)
}

// track retains one in-flight operation for service and optional provider
// teardown.
func (s *SessionTitleService) track(registration *providerRegistration) *task {
	token := &task{}
	s.mu.Lock()
	s.inFlight[token] = struct{}{}
	if registration != nil {
		registration.active[token] = struct{}{}
	}
	s.mu.Unlock()
	return token
}

func (s *SessionTitleService) untrack(token *task, registration *providerRegistration) {
	s.mu.Lock()
	delete(s.inFlight, token)
	if registration != nil {
		delete(registration.active, token)
	}
	s.settled.Broadcast()
	s.mu.Unlock()
}

// deferTask queues detached service work on its own goroutine and retains
// it through service disposal. gated tasks skip once the service is no
// longer active.
func (s *SessionTitleService) deferTask(run func(), gated bool) {
	token := s.track(nil)
	go func() {
		defer s.untrack(token, nil)
		if gated && !s.serviceActive() {
			return
		}
		run()
	}()
}

// drainLocked waits (s.mu held) until count reports no tracked work.
func (s *SessionTitleService) drainLocked(count func() int) {
	for count() > 0 {
		s.settled.Wait()
	}
}

// Idle waits until every in-flight title operation has settled (Go-only;
// DSH tests settle the microtask queue instead).
func (s *SessionTitleService) Idle() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drainLocked(func() int { return len(s.inFlight) })
}

// serviceActive reports whether the owning plugin fiber can still start or
// commit title work.
func (s *SessionTitleService) serviceActive() bool {
	if s.lifetime.Err() != nil {
		return false
	}
	fiber := s.ctx.Fiber()
	return fiber != nil && fiber.State() == cordis.Active
}

func (s *SessionTitleService) assertServiceActive() error {
	if !s.serviceActive() {
		return errors.New("session-title service disposed")
	}
	return nil
}

// appendFallback derives and appends the deterministic fallback over
// whatever stands (the refresh unpin path). An underivable fallback appends
// nothing.
func (s *SessionTitleService) appendFallback(target *session.Session, first SessionTitleUserMessage) error {
	title, err := FallbackSessionTitle(first.Text, s.config.FallbackMaxWords, s.config.FallbackMaxBytes)
	if err != nil || title == "" {
		return err
	}
	_, err = target.Append(EventSessionTitle, SessionTitleEventData{
		Title: title, MessageSeqs: []session.SessionSeq{first.Seq}, Source: SessionTitleSource{Kind: SourceFallback},
	}, nil)
	return err
}

// ensureFallback creates the first deterministic fallback if the session
// still lacks a title; concurrent callers share one append.
func (s *SessionTitleService) ensureFallback(target *session.Session) (*SessionTitleSnapshot, error) {
	if err := s.assertServiceActive(); err != nil {
		return nil, err
	}
	if current := s.Get(target); current != nil {
		return current, nil
	}
	first := s.titleInputOf(target).First
	if first == nil {
		return nil, nil
	}
	title, err := FallbackSessionTitle(first.Text, s.config.FallbackMaxWords, s.config.FallbackMaxBytes)
	if err != nil {
		return nil, err
	}
	if title == "" {
		return nil, nil
	}
	s.mu.Lock()
	state := s.stateFor(target)
	if call := state.fallback; call != nil {
		s.mu.Unlock()
		<-call.done
		return call.snapshot, call.err
	}
	call := &fallbackCall{done: make(chan struct{})}
	state.fallback = call
	s.mu.Unlock()
	call.snapshot, call.err = func() (*SessionTitleSnapshot, error) {
		if err := s.assertServiceActive(); err != nil {
			return nil, err
		}
		if !s.live(target) {
			return nil, notLive(target)
		}
		if accepted := s.Get(target); accepted != nil {
			return accepted, nil
		}
		if _, err := target.Append(EventSessionTitle, SessionTitleEventData{
			Title: title, MessageSeqs: []session.SessionSeq{first.Seq}, Source: SessionTitleSource{Kind: SourceFallback},
		}, nil); err != nil {
			return nil, err
		}
		return s.Get(target), nil
	}()
	s.mu.Lock()
	if state.fallback == call {
		state.fallback = nil
	}
	s.mu.Unlock()
	close(call.done)
	return call.snapshot, call.err
}
