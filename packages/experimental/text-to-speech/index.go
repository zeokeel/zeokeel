// Port of DSH packages/experimental/text-to-speech/src/index.ts.
//
// Named speech synthesis providers with disposable registration and explicit
// routing.

package texttospeech

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"unicode/utf16"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/settings/settings"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/loader"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service name (`ctx.textToSpeech`).
const ServiceName = "textToSpeech"

// Key resolves `ctx.textToSpeech`: the experimental speech synthesis provider
// registry.
var Key = cordis.NewServiceKey[*TextToSpeech](ServiceName)

// Name is the Cordis plugin name (DSH's default-exported class).
const Name = "TextToSpeech"

// ConfigSchema is DSH's `TextToSpeech.Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("defaultProvider", schemastery.String().Min(1).Required()),
	schemastery.Field("voice", schemastery.String().Min(1).Volatile()),
)

// Config is the composition choice and the live voice preference, both read
// when a synthesis is resolved.
type Config struct {
	// DefaultProvider is the id of the registered provider that speaks every
	// request.
	DefaultProvider string `json:"defaultProvider"`
	// Voice is the saved voice id, written by Configure; absent, or a voice
	// the provider does not offer, selects the provider's default.
	Voice *cosmokit.Volatile `json:"voice"`
}

// settingsWriter is the part of the `settings` service Configure uses.
type settingsWriter interface {
	Update(ns string, patch any, expectedRevision *int) error
}

// lookupSettings reads the optional `settings` service (DSH
// `this.ctx.get('settings')`); a test seam for DSH's settings stub.
var lookupSettings = func(ctx cordis.Context) (settingsWriter, bool) {
	forms, ok := cordis.Get(ctx, settings.Key)
	if !ok || forms == nil {
		return nil, false
	}
	return forms, true
}

// callSet tracks provider calls in flight; withdrawal joins them.
type callSet struct {
	mu   sync.Mutex
	n    int
	idle chan struct{}
}

func (c *callSet) enter() {
	c.mu.Lock()
	if c.n == 0 {
		c.idle = make(chan struct{})
	}
	c.n++
	c.mu.Unlock()
}

func (c *callSet) leave() {
	c.mu.Lock()
	c.n--
	if c.n == 0 {
		close(c.idle)
	}
	c.mu.Unlock()
}

func (c *callSet) wait() {
	c.mu.Lock()
	if c.n == 0 {
		c.mu.Unlock()
		return
	}
	idle := c.idle
	c.mu.Unlock()
	<-idle
}

type registration struct {
	provider    *SynthesisProvider
	lifetime    context.Context
	abort       context.CancelCauseFunc
	calls       callSet
	unsubscribe func()
}

// TextToSpeech is the registry shared by all synthesis consumers in one Host
// composition.
type TextToSpeech struct {
	ctx    cordis.Context
	config Config
	// entryID is the profile-local entry id used by Settings; empty when the
	// plugin was mounted without Loader.
	entryID string

	lifetime context.Context
	stop     context.CancelCauseFunc

	mu        sync.Mutex
	providers []*registration
	observers map[*func()]struct{}
}

// New builds the service owned by ctx (DSH constructor). entry is the Loader
// entry hosting the plugin, or nil.
func New(ctx cordis.Context, config Config, entry *loader.Entry) *TextToSpeech {
	lifetime, stop := context.WithCancelCause(context.Background())
	s := &TextToSpeech{ctx: ctx, config: config, lifetime: lifetime, stop: stop, observers: map[*func()]struct{}{}}
	if entry != nil {
		s.entryID = entry.LocalID()
	}
	return s
}

func (s *TextToSpeech) find(id SynthesisProviderID) *registration {
	for _, registration := range s.providers {
		if registration.provider.Info.ID == id {
			return registration
		}
	}
	return nil
}

// Register registers one synthesizer; a duplicate id fails without replacing
// the original. The returned disposer is idempotent: it rejects later pulls,
// cancels, and joins provider calls in flight.
func (s *TextToSpeech) Register(provider *SynthesisProvider) (func(), error) {
	if s.lifetime.Err() != nil {
		return nil, context.Cause(s.lifetime)
	}
	s.mu.Lock()
	if s.find(provider.Info.ID) != nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("Speech synthesis provider already registered: %s", provider.Info.ID)
	}
	if len(provider.Info.Voices) == 0 {
		s.mu.Unlock()
		return nil, fmt.Errorf("Speech synthesis provider lists no voice: %s", provider.Info.ID)
	}
	lifetime, abort := context.WithCancelCause(context.Background())
	registration := &registration{provider: provider, lifetime: lifetime, abort: abort, unsubscribe: func() {}}
	s.providers = append(s.providers, registration)
	s.mu.Unlock()
	if provider.Availability != nil {
		registration.unsubscribe = provider.Availability.Subscribe(s.notify)
	}
	s.notify()
	return func() { s.withdraw(registration) }, nil
}

func (s *TextToSpeech) withdraw(registration *registration) {
	s.mu.Lock()
	index := slices.Index(s.providers, registration)
	if index < 0 {
		s.mu.Unlock()
		return
	}
	s.providers = slices.Delete(s.providers, index, index+1)
	s.mu.Unlock()
	registration.unsubscribe()
	s.notify()
	registration.abort(errors.New("Speech synthesis provider unloaded"))
	registration.calls.wait()
}

func (s *TextToSpeech) notify() {
	s.mu.Lock()
	observers := make([]func(), 0, len(s.observers))
	for observer := range s.observers {
		observers = append(observers, *observer)
	}
	s.mu.Unlock()
	for _, observer := range observers {
		observer()
	}
}

// Snapshot reads provider availability, the configured selection, and the
// voice preference together as one detached complete observation.
func (s *TextToSpeech) Snapshot() SynthesisSnapshot {
	s.mu.Lock()
	providers := make([]*SynthesisProvider, len(s.providers))
	for index, registration := range s.providers {
		providers[index] = registration.provider
	}
	s.mu.Unlock()
	views := make([]SynthesisProviderView, 0, len(providers))
	for _, provider := range providers {
		availability := Ready()
		if provider.Availability != nil {
			availability = provider.Availability.Snapshot()
		}
		info := provider.Info
		info.Voices = slices.Clone(info.Voices)
		views = append(views, SynthesisProviderView{SynthesisProviderInfo: info, Availability: availability, Voice: s.voiceOf(provider)})
	}
	return SynthesisSnapshot{Providers: views, Selected: SynthesisProviderID(s.config.DefaultProvider)}
}

func (s *TextToSpeech) savedVoice() (string, bool) {
	if s.config.Voice == nil {
		return "", false
	}
	voice, ok := s.config.Voice.Get().(string)
	return voice, ok
}

// voiceOf is the saved voice while the provider offers it, else the
// provider's default, as after the provider is replaced.
func (s *TextToSpeech) voiceOf(provider *SynthesisProvider) string {
	if saved, ok := s.savedVoice(); ok && slices.Contains(provider.Info.Voices, saved) {
		return saved
	}
	// Register refused an empty list, so the first voice exists.
	return provider.Info.Voices[0]
}

// selectedProvider is the configured provider, or a classified failure while
// none is registered under that id.
func (s *TextToSpeech) selectedProvider() (*SynthesisProvider, error) {
	s.mu.Lock()
	registration := s.find(SynthesisProviderID(s.config.DefaultProvider))
	s.mu.Unlock()
	if registration == nil {
		return nil, NewSpeechSynthesisError(FailureServiceUnavailable, "Speech synthesis provider is unavailable: "+s.config.DefaultProvider, nil)
	}
	return registration.provider, nil
}

// offered refuses a voice that the provider does not offer; such a value
// cannot come from any offered choice.
func offered(provider *SynthesisProvider, voice string) (string, error) {
	if !slices.Contains(provider.Info.Voices, voice) {
		return "", fmt.Errorf("Speech synthesis provider %s offers no voice %s", provider.Info.ID, voice)
	}
	return voice, nil
}

// Configure persists the voice preference into this plugin's profile entry.
// The configured provider must be registered and offer the voice. It returns
// after the profile write and the live update it applies.
func (s *TextToSpeech) Configure(patch SynthesisSelectionPatch) error {
	writer, ok := lookupSettings(s.ctx)
	if !ok || s.entryID == "" {
		return errors.New("Speech synthesis selection requires the settings service and a profile entry")
	}
	provider, err := s.selectedProvider()
	if err != nil {
		return err
	}
	voice, err := offered(provider, patch.Voice)
	if err != nil {
		return err
	}
	return writer.Update(s.entryID, map[string]any{"voice": voice}, nil)
}

// Follow observes complete snapshots; an observer that falls behind receives
// only the latest one. It yields an initial snapshot followed by one per
// change, ending when the caller or the service stops. A caller already
// aborted fails with its cause; a later stop ends normally.
func (s *TextToSpeech) Follow(caller context.Context, yield func(SynthesisSnapshot) error) error {
	if caller.Err() != nil {
		return context.Cause(caller)
	}
	if s.lifetime.Err() != nil {
		return context.Cause(s.lifetime)
	}
	wake := make(chan struct{}, 1)
	observer := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	s.mu.Lock()
	s.observers[&observer] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.observers, &observer)
		s.mu.Unlock()
	}()
	stale := true
	for {
		if !stale {
			select {
			case <-wake:
			case <-caller.Done():
			case <-s.lifetime.Done():
			}
		}
		if caller.Err() != nil || s.lifetime.Err() != nil {
			return nil
		}
		// A change that lands while the follower handles a snapshot is
		// delivered next, without a wait.
		select {
		case <-wake:
		default:
		}
		stale = false
		if err := yield(s.Snapshot()); err != nil {
			return err
		}
		select {
		case <-wake:
			stale = true
		default:
		}
	}
}

// codeUnits is the UTF-16 length (JavaScript `string.length`).
func codeUnits(text string) int { return len(utf16.Encode([]rune(text))) }

// Resolve applies the configured provider and the voice preference, and
// captures both. A missing provider, a text over the provider's limit, and a
// named voice the provider does not offer fail explicitly.
func (s *TextToSpeech) Resolve(request SynthesisRequest) (SynthesisSpec, error) {
	provider, err := s.selectedProvider()
	if err != nil {
		return SynthesisSpec{}, err
	}
	info := provider.Info
	if length := codeUnits(request.Text); length > info.MaxCharacters {
		return SynthesisSpec{}, fmt.Errorf("Speech synthesis provider %s accepts at most %d characters, got %d", info.ID, info.MaxCharacters, length)
	}
	voice := s.voiceOf(provider)
	if request.Voice != nil {
		if voice, err = offered(provider, *request.Voice); err != nil {
			return SynthesisSpec{}, err
		}
	}
	return SynthesisSpec{SynthesisInput: SynthesisInput{Text: request.Text, Voice: voice}, Provider: provider}, nil
}

// Synthesize speaks through exactly the resolved provider; no fallback sends
// text elsewhere. A stream nobody pulls holds no provider call: withdrawal
// cancels the provider's context and joins only calls in flight. Pulls after
// cancellation or withdrawal fail.
func (s *TextToSpeech) Synthesize(spec SynthesisSpec, caller context.Context) (AudioStream, error) {
	if caller.Err() != nil {
		return nil, context.Cause(caller)
	}
	s.mu.Lock()
	registration := s.find(spec.Provider.Info.ID)
	s.mu.Unlock()
	if registration == nil || registration.provider != spec.Provider {
		return nil, errors.New("Resolved speech synthesis provider is no longer registered")
	}
	combined, cancel := context.WithCancelCause(caller)
	stop := context.AfterFunc(registration.lifetime, func() { cancel(context.Cause(registration.lifetime)) })
	source := spec.Provider.Synthesize(combined, SynthesisInput{Text: spec.Text, Voice: spec.Voice})
	return &joinedStream{registration: registration, combined: combined, cancel: cancel, stop: stop, source: source}, nil
}

// joinedStream is DSH's wrapping iterator: every pull and return is a joined
// provider call, checked against the combined cancellation around it.
type joinedStream struct {
	registration *registration
	combined     context.Context
	cancel       context.CancelCauseFunc
	stop         func() bool
	source       AudioStream

	mu     sync.Mutex
	closed bool
}

func (j *joinedStream) Next() ([]byte, bool, error) {
	j.registration.calls.enter()
	defer j.registration.calls.leave()
	j.mu.Lock()
	closed := j.closed
	j.mu.Unlock()
	if closed {
		return nil, true, nil
	}
	if j.combined.Err() != nil {
		return nil, false, context.Cause(j.combined)
	}
	chunk, done, err := j.source.Next()
	if j.combined.Err() != nil {
		return nil, false, context.Cause(j.combined)
	}
	return chunk, done, err
}

// Close returns the provider stream (DSH `return()`), also for a provider
// stream without its own return, and releases the combined cancellation.
func (j *joinedStream) Close() error {
	j.registration.calls.enter()
	defer j.registration.calls.leave()
	j.mu.Lock()
	if j.closed {
		j.mu.Unlock()
		return nil
	}
	j.closed = true
	j.mu.Unlock()
	err := j.source.Close()
	j.stop()
	j.cancel(context.Canceled)
	return err
}

// dispose ends followers, withdraws providers, and refuses registration.
func (s *TextToSpeech) dispose() {
	s.stop(errors.New("Speech synthesis service disposed"))
	s.mu.Lock()
	registrations := slices.Clone(s.providers)
	s.mu.Unlock()
	var wait sync.WaitGroup
	for _, registration := range registrations {
		wait.Add(1)
		go func() {
			defer wait.Done()
			s.withdraw(registration)
		}()
	}
	wait.Wait()
	s.mu.Lock()
	clear(s.observers)
	s.mu.Unlock()
}

// Plugin mounts TextToSpeech.
type Plugin struct {
	entry *loader.Entry
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// BindEntry implements loader.EntryAware (DSH `ctx.fiber.entry`).
func (p *Plugin) BindEntry(entry *loader.Entry) { p.entry = entry }

// Activate implements cordis.Plugin.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	service := New(ctx, config, p.entry)
	if _, err := ctx.On("loader/volatile-update", func([]cordis.Value) cordis.EventResult {
		service.notify()
		return cordis.Continue()
	}); err != nil {
		return err
	}
	if _, err := ctx.EffectLabeled("text-to-speech: providers", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(service.dispose)}
	}); err != nil {
		return err
	}
	_, err := ctx.Provide(Key, service)
	return err
}
