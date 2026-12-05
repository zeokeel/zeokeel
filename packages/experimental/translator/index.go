// Port of DSH packages/experimental/translator/src/index.ts.
//
// Anonymous text translation with optional durable provider-independent
// Session results.

package translator

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service key (DSH `ctx.translator`).
const ServiceName = "translator"

// Key is the `translator` service key.
var Key = cordis.NewServiceKey[*Translator](ServiceName)

// Config is the routing and bounds for anonymous requests and independent
// native model translation.
type Config struct {
	// Provider is the provider selected when a consumer omits it.
	Provider TranslationProvider `json:"provider"`
	// GoogleEndpoint is the Google-compatible anonymous translation endpoint.
	GoogleEndpoint string `json:"googleEndpoint"`
	// BingEndpoint is the Bing-compatible Microsoft Edge browser translation endpoint.
	BingEndpoint string `json:"bingEndpoint"`
	// TimeoutMs is the deadline covering the request and complete response body.
	TimeoutMs int `json:"timeoutMs"`
	// MaxTextChars is the maximum UTF-16 code units per request; at least two
	// to admit one supplementary-plane character.
	MaxTextChars int `json:"maxTextChars"`
	// MaxResponseBytes is the maximum anonymous JSON-body bytes or paid
	// assembled UTF-8 translation bytes.
	MaxResponseBytes int `json:"maxResponseBytes"`
	// DeepseekTimeoutMs is the deadline for native admission and complete
	// translation output.
	DeepseekTimeoutMs int `json:"deepseekTimeoutMs"`
	// DeepseekMaxOutputTokens is the requested output-token cap for
	// independent native Flash translation.
	DeepseekMaxOutputTokens int `json:"deepseekMaxOutputTokens"`
}

func endpointTransform(value any, _ *schemastery.Options) (any, error) {
	text, _ := value.(string)
	return validateEndpoint(text)
}

// ConfigSchema is DSH `Translator.Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("provider", schemastery.Union("google", "bing", "deepseek-account", "deepseek-official").Default("bing")),
	schemastery.Field("googleEndpoint", schemastery.Transform(schemastery.String(), endpointTransform).Default("https://translate.googleapis.com/translate_a/single")),
	schemastery.Field("bingEndpoint", schemastery.Transform(schemastery.String(), endpointTransform).Default("https://edge.microsoft.com/translate/translatetext")),
	schemastery.Field("timeoutMs", schemastery.Natural().Min(1).Max(2_147_483_647).Default(10_000.0)),
	schemastery.Field("maxTextChars", schemastery.Natural().Min(2).Default(4_000.0)),
	schemastery.Field("maxResponseBytes", schemastery.Natural().Min(1).Default(1024*1024.0)),
	schemastery.Field("deepseekTimeoutMs", schemastery.Natural().Min(1).Max(2_147_483_647).Default(60_000.0)),
	schemastery.Field("deepseekMaxOutputTokens", schemastery.Natural().Min(1).Default(8192.0)),
)

// ResolveConfig validates a raw config and fills defaults (DSH
// `Translator.Config(value)`).
func ResolveConfig(value any) (Config, error) {
	if value == nil {
		value = map[string]any{}
	}
	validated, err := ConfigSchema.Validate(value)
	if err != nil {
		return Config{}, err
	}
	var config Config
	if err := schemastery.Decode(validated, &config); err != nil {
		return Config{}, err
	}
	return config, nil
}

// errDisposed is the lifetime cancellation cause.
var errDisposed = errors.New("Translator service disposed")

// Translator is one Host service with explicit routing, cancellation and
// quiescent unload.
type Translator struct {
	ctx      cordis.Context
	config   Config
	lifetime context.Context
	stop     context.CancelCauseFunc
	pending  *pendingWork
	storage  *TranslationStorage
}

// NewTranslator constructs the service owned by ctx (it is not provided).
// ctx's disposal aborts accepted work and waits for it to settle.
func NewTranslator(ctx cordis.Context, config Config) (*Translator, error) {
	lifetime, stop := context.WithCancelCause(context.Background())
	t := &Translator{ctx: ctx, config: config, lifetime: lifetime, stop: stop, pending: newPendingWork()}
	storage, err := NewTranslationStorage(ctx)
	if err != nil {
		stop(nil)
		return nil, err
	}
	t.storage = storage
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			t.stop(errDisposed)
			t.pending.wait()
		})}
	}); err != nil {
		stop(nil)
		return nil, err
	}
	return t, nil
}

// Name implements cordis.Service.
func (t *Translator) Name() string { return ServiceName }

// MaxTextChars is the maximum UTF-16 code units accepted by one provider request.
func (t *Translator) MaxTextChars() int { return t.config.MaxTextChars }

// AvailableProviders inspects eligible native routes without inference; saved
// results remain readable for unavailable routes. It returns anonymous
// choices followed by eligible explicitly selected paid routes. signal (nil =
// none) is combined with service disposal.
func (t *Translator) AvailableProviders(signal context.Context) ([]TranslationProvider, error) {
	combined, release, err := t.signal(signal)
	if err != nil {
		return nil, err
	}
	type outcome struct {
		providers []TranslationProvider
		err       error
	}
	done := make(chan outcome, 1)
	t.track(func() {
		defer release()
		providers, err := availablePaidProviders(t.ctx, t.config, combined, t.track)
		done <- outcome{providers, err}
	})
	result := <-done
	return result.providers, result.err
}

// Resolve resolves provider and source-language defaults without sending
// text; exceeding MaxTextChars fails with TRANSLATION_TEXT_LIMIT.
func (t *Translator) Resolve(request TranslationRequest) (TranslationSpec, error) {
	if cause := aborted(t.lifetime); cause != nil {
		return TranslationSpec{}, cause
	}
	if err := t.assertTextLimit(request.Text); err != nil {
		return TranslationSpec{}, err
	}
	provider := request.Provider
	if provider == "" {
		provider = t.config.Provider
	}
	source := request.SourceLanguage
	if source == "" {
		source = "auto"
	}
	spec := TranslationSpec{Text: request.Text, TargetLanguage: request.TargetLanguage, SourceLanguage: source, Provider: provider}
	switch {
	case isAnonymous(provider):
		spec.SessionID = request.SessionID
	case isPaid(provider):
		if request.SessionID == "" {
			return TranslationSpec{}, NewTranslationError(CodeSessionRequired, "Paid translation requires a durable Session")
		}
		spec.SessionID = request.SessionID
	default:
		return TranslationSpec{}, fmt.Errorf("unexpected translation provider %q", provider)
	}
	return spec, nil
}

// Translate translates one resolved specification; the selected provider
// receives its text. With a Session the result is durably retained before it
// returns; an uncached supplied Session must be active, otherwise it fails
// with TRANSLATION_SESSION_INACTIVE before dispatch. Cancellation returns
// the cause of signal (nil = none, combined with service disposal) while the
// accepted work stays owned until it settles.
func (t *Translator) Translate(spec TranslationSpec, signal context.Context) (string, error) {
	if err := t.assertTextLimit(spec.Text); err != nil {
		return "", err
	}
	combined, release, err := t.signal(signal)
	if err != nil {
		return "", err
	}
	identity := TranslationIdentity{Provider: spec.Provider, Text: spec.Text, SourceLanguage: spec.SourceLanguage, TargetLanguage: spec.TargetLanguage}
	if isAnonymous(spec.Provider) {
		identity.Recipe = AnonymousRecipe(spec.Provider, t.config)
	} else {
		identity.Recipe = DeepseekRecipe(t.config)
	}
	inSession := func(id session.SessionID) (string, error) {
		return t.storage.Run(id, identity, combined, func(log TranslationLog) (string, error) {
			if isPaid(spec.Provider) {
				return translateWithDeepSeek(t.ctx, spec, t.config, combined, t.track, log, identity)
			}
			requestSeq, err := log.Request(TranslationRequestRecord{TranslationIdentity: identity})
			if err != nil {
				return "", err
			}
			if cause := aborted(combined); cause != nil {
				return "", cause
			}
			text, err := TranslateText(spec, t.config, combined)
			if err != nil {
				return "", err
			}
			if cause := aborted(combined); cause != nil {
				return "", cause
			}
			if err := log.Result(requestSeq, text); err != nil {
				return "", err
			}
			return text, nil
		})
	}
	type outcome struct {
		text string
		err  error
	}
	done := make(chan outcome, 1)
	t.track(func() {
		defer release()
		var text string
		var err error
		switch {
		case isAnonymous(spec.Provider) && spec.SessionID == "":
			text, err = TranslateText(spec, t.config, combined)
		case isAnonymous(spec.Provider) || isPaid(spec.Provider):
			text, err = inSession(spec.SessionID)
		default:
			err = fmt.Errorf("unexpected translation provider %q", spec.Provider)
		}
		done <- outcome{text, err}
	})
	select {
	case result := <-done:
		return result.text, result.err
	case <-combined.Done():
		// A settled result wins over the release that follows it.
		select {
		case result := <-done:
			return result.text, result.err
		default:
		}
		// Preserve the caller's arbitrary cause while accepted work remains owned until settlement.
		return "", context.Cause(combined)
	}
}

// signal combines the caller's signal with service disposal.
func (t *Translator) signal(caller context.Context) (context.Context, func(), error) {
	if cause := aborted(t.lifetime); cause != nil {
		return nil, nil, cause
	}
	combined, release := anySignal(caller, t.lifetime)
	if cause := aborted(combined); cause != nil {
		release()
		return nil, nil, cause
	}
	return combined, release, nil
}

// track runs work in a goroutine the service's disposal joins.
func (t *Translator) track(work func()) { t.pending.run(work) }

func (t *Translator) assertTextLimit(text string) error {
	if sf.UTF16Length(text) > t.config.MaxTextChars {
		return NewTranslationError(CodeTextLimit, fmt.Sprintf("Translation text exceeds %d UTF-16 code units", t.config.MaxTextChars))
	}
	return nil
}

// Plugin is the `translator` Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return ServiceName }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate provides the service.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	service, err := NewTranslator(ctx, config)
	if err != nil {
		return err
	}
	_, err = ctx.Provide(Key, service)
	return err
}

// --- Go-only helpers and test seams ---

// tracker runs one piece of work under the translator's settlement tracking.
type tracker = func(work func())

// pendingWork is DSH's `pending` set: every accepted operation, joined on unload.
type pendingWork struct {
	mu    sync.Mutex
	count int
	idle  *sync.Cond
}

func newPendingWork() *pendingWork {
	p := &pendingWork{}
	p.idle = sync.NewCond(&p.mu)
	return p
}

func (p *pendingWork) run(work func()) {
	p.mu.Lock()
	p.count++
	p.mu.Unlock()
	go func() {
		defer func() {
			p.mu.Lock()
			p.count--
			if p.count == 0 {
				p.idle.Broadcast()
			}
			p.mu.Unlock()
		}()
		work()
	}()
}

func (p *pendingWork) wait() {
	p.mu.Lock()
	for p.count > 0 {
		p.idle.Wait()
	}
	p.mu.Unlock()
}

// aborted is `signal.throwIfAborted()`: the cancellation cause, or nil.
func aborted(signal context.Context) error {
	if signal == nil || signal.Err() == nil {
		return nil
	}
	return context.Cause(signal)
}

// deadline is DSH `deadline(signal, ms, code)` with synchronous upstream
// propagation: a child context observes the caller's cancellation in the
// same call that cancels it, as an AbortSignal does.
type deadline struct {
	Signal context.Context
	cancel context.CancelCauseFunc
	timer  *time.Timer
}

func newDeadline(upstream context.Context, timeoutMs int) (*deadline, error) {
	if upstream == nil {
		upstream = context.Background()
	}
	signal, cancel := context.WithCancelCause(upstream)
	reason := timeout.NewTimeoutReason(CodeTimeout, float64(timeoutMs))
	timer := time.AfterFunc(time.Duration(timeoutMs)*time.Millisecond, func() { cancel(reason) })
	return &deadline{Signal: signal, cancel: cancel, timer: timer}, nil
}

// Dispose clears the timer and releases the child context.
func (d *deadline) Dispose() {
	d.timer.Stop()
	d.cancel(context.Canceled)
}

// anySignal is `AbortSignal.any([a, b])`: cancelled with the first cause.
func anySignal(first, second context.Context) (context.Context, func()) {
	if first == nil {
		first = context.Background()
	}
	combined, cancel := context.WithCancelCause(first)
	stop := context.AfterFunc(second, func() { cancel(context.Cause(second)) })
	if cause := aborted(second); cause != nil && combined.Err() == nil {
		cancel(cause)
	}
	return combined, func() {
		stop()
		cancel(context.Canceled)
	}
}

// sameReason is `expired === signal.reason`.
func sameReason(expired error, signal context.Context) bool {
	if signal == nil || signal.Err() == nil {
		return false
	}
	cause := context.Cause(signal)
	if reflect.TypeOf(cause) != reflect.TypeOf(expired) {
		return false
	}
	return cause == expired
}

// sameService compares two service values by identity.
func sameService(left, right any) (same bool) {
	defer func() {
		if recover() != nil {
			same = false
		}
	}()
	return left == right
}

func sessionSeq(value int) session.SessionSeq { return session.SessionSeq(value) }

// llmView is the part of the `llm` service the native route reads (Go-only
// seam: DSH tests replace these methods with vi.spyOn).
type llmView interface {
	ListProviders() []llm.LlmProviderInfo
	ListConfigurableProviders() []llm.LlmConfigurableProvider
	ListModels(provider string) ([]llm.LlmModelInfo, error)
	PrepareCall(signal context.Context, config llm.LlmCallConfig) (preparedCall, error)
}

// preparedCall is one prepared native call (`PreparedLlmCall`).
type preparedCall interface {
	Config() llm.LlmCallConfig
	Stream(options *llm.GenerateOptions) (llm.ChunkStream, error)
}

type runtimeView struct{ runtime *llm.LlmRuntime }

func (v runtimeView) ListProviders() []llm.LlmProviderInfo { return v.runtime.ListProviders() }
func (v runtimeView) ListConfigurableProviders() []llm.LlmConfigurableProvider {
	return v.runtime.ListConfigurableProviders()
}
func (v runtimeView) ListModels(provider string) ([]llm.LlmModelInfo, error) {
	return v.runtime.ListModels(provider)
}
func (v runtimeView) PrepareCall(signal context.Context, config llm.LlmCallConfig) (preparedCall, error) {
	prepared, err := v.runtime.PrepareCall(signal, config, nil)
	if err != nil {
		return nil, err
	}
	return preparedRuntimeCall{prepared}, nil
}

type preparedRuntimeCall struct{ call *llm.PreparedLlmCall }

func (c preparedRuntimeCall) Config() llm.LlmCallConfig { return c.call.Config }
func (c preparedRuntimeCall) Stream(options *llm.GenerateOptions) (llm.ChunkStream, error) {
	return c.call.Stream(options)
}

// Test seams (nil in production).
var (
	wrapLlm         func(llmView) llmView
	wrapPersistence func(sessionpersistence.SessionPersistence) sessionpersistence.SessionPersistence
	flushHook       func(store *session.SessionStore, live *session.Session) (bool, error)
)

func llmOf(ctx cordis.Context) (llmView, bool) {
	runtime, ok := cordis.Get(ctx, llm.Key)
	if !ok || runtime == nil {
		return nil, false
	}
	var view llmView = runtimeView{runtime}
	if wrapLlm != nil {
		view = wrapLlm(view)
	}
	return view, true
}

func persistenceOf(ctx cordis.Context) (sessionpersistence.SessionPersistence, bool) {
	persistence, ok := cordis.Get(ctx, sessionpersistence.Key)
	if !ok || persistence == nil {
		return nil, false
	}
	if wrapPersistence != nil {
		persistence = wrapPersistence(persistence)
	}
	return persistence, true
}

func sessionsOf(ctx cordis.Context) (*session.SessionStore, bool) {
	store, ok := cordis.Get(ctx, session.Key)
	return store, ok && store != nil
}

func flushSession(store *session.SessionStore, live *session.Session) (bool, error) {
	if flushHook != nil {
		return flushHook(store, live)
	}
	return store.Flush(context.Background(), live)
}
