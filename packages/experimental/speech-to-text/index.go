// Port of DSH packages/experimental/speech-to-text/src/index.ts.
//
// Named transcription providers with disposable registration and explicit
// routing.

package speechtotext

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	dshsettings "github.com/zeokeel/zeokeel/packages/settings/settings"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/loader"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service name (`ctx.speechToText`).
const ServiceName = "speechToText"

// Key resolves `ctx.speechToText`: the experimental speech recognition
// provider registry.
var Key = cordis.NewServiceKey[*SpeechToText](ServiceName)

// auto is the preference value that follows `autoOrder`; no provider may
// register it as an id.
const auto = SpeechAutomaticChoice

// recordable are the phases in which a recording starts without preparation.
var recordable = map[string]bool{PhaseReady: true, PhaseStandby: true, PhaseWaking: true}

// refusing are the phases that refuse recordings until the user acts or the
// failure is resolved.
var refusing = map[string]bool{PhaseUnavailable: true, PhaseFailed: true}

// Config is DSH `SpeechToText.Config`.
var Config = schemastery.Object(
	schemastery.Field("defaultProvider", schemastery.String().Min(1).Required().Volatile()),
	schemastery.Field("autoOrder", schemastery.Array(schemastery.String().Min(1)).Default([]any{})),
	schemastery.Field("language", schemastery.String().Min(1).Default("auto").Volatile()),
)

// PluginConfig is the decoded Config: the live selection read before a
// transcription starts; `Configure` writes it through the profile.
type PluginConfig struct {
	// DefaultProvider is the registered provider selected when the caller
	// omits an id, or `auto` to follow AutoOrder.
	DefaultProvider *cosmokit.Volatile `json:"defaultProvider"`
	// AutoOrder are provider ids considered by automatic selection, in
	// preference order; required while DefaultProvider is `auto`.
	AutoOrder []string `json:"autoOrder"`
	// Language is the provider language hint selected when the caller omits
	// one.
	Language *cosmokit.Volatile `json:"language"`
}

// SettingsUpdater is the member of `ctx.settings` this service writes the
// selection through; *settings.SettingsForms implements it.
type SettingsUpdater interface {
	Update(ns string, patch any, expectedRevision *int) error
}

// settingsKey reads `ctx.settings` through the member this service needs, so
// a stand-in can be provided under the same service name.
var settingsKey = cordis.NewServiceKey[SettingsUpdater](dshsettings.ServiceName)

var _ SettingsUpdater = (*dshsettings.SettingsForms)(nil)

type registration struct {
	provider    *SpeechProvider
	lifetime    context.Context
	cancel      context.CancelCauseFunc
	pending     sync.WaitGroup
	unsubscribe func()
}

// SpeechToText is the registry shared by all transcription consumers in one
// Host composition.
type SpeechToText struct {
	ctx    cordis.Context
	config PluginConfig
	// entryID is the profile-local entry id used by Settings; empty when the
	// plugin was mounted without Loader.
	entryID string

	lifetime context.Context
	stop     context.CancelCauseFunc

	mu        sync.Mutex
	order     []SpeechProviderID
	providers map[SpeechProviderID]*registration
	listeners map[int]func()
	nextID    int
}

// New builds the service owned by ctx; it fails like DSH's constructor for a
// reserved or missing automatic order.
func New(ctx cordis.Context, config PluginConfig, entryID string) (*SpeechToText, error) {
	if slices.Contains(config.AutoOrder, auto) {
		return nil, errors.New("Speech autoOrder lists provider ids; `auto` is reserved")
	}
	if volatileString(config.DefaultProvider) == auto && len(config.AutoOrder) == 0 {
		return nil, errors.New("Automatic speech provider selection requires a non-empty autoOrder")
	}
	lifetime, stop := context.WithCancelCause(context.Background())
	return &SpeechToText{ctx: ctx, config: config, entryID: entryID, lifetime: lifetime, stop: stop,
		providers: map[SpeechProviderID]*registration{}, listeners: map[int]func(){}}, nil
}

func volatileString(v *cosmokit.Volatile) string {
	if v == nil {
		return ""
	}
	text, _ := v.Get().(string)
	return text
}

// Plugin mounts SpeechToText (DSH default export).
type Plugin struct {
	entry *loader.Entry
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return PackageName }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// BindEntry implements loader.EntryAware (DSH `ctx.fiber.entry`).
func (p *Plugin) BindEntry(entry *loader.Entry) { p.entry = entry }

// Activate implements cordis.Plugin.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config PluginConfig
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	entryID := ""
	if p.entry != nil {
		entryID = p.entry.LocalID()
	}
	service, err := New(ctx, config, entryID)
	if err != nil {
		return err
	}
	if _, err := ctx.On("loader/volatile-update", func([]cordis.Value) cordis.EventResult {
		service.changed()
		return cordis.Continue()
	}); err != nil {
		return err
	}
	if _, err := ctx.EffectLabeled("speech-to-text: service", func() cordis.Effect {
		return cordis.Effect{service.dispose}
	}); err != nil {
		return err
	}
	_, err = ctx.Provide(Key, service)
	return err
}

func (s *SpeechToText) dispose() {
	s.stop(errors.New("Speech service disposed"))
	s.mu.Lock()
	registrations := make([]*registration, 0, len(s.order))
	for _, id := range s.order {
		registrations = append(registrations, s.providers[id])
	}
	s.mu.Unlock()
	for _, registration := range registrations {
		s.remove(registration)
	}
	s.mu.Lock()
	clear(s.listeners)
	s.mu.Unlock()
}

// Register registers one recognizer; duplicate ids fail without replacing the
// original. The returned disposer is idempotent: it rejects admission,
// cancels, and joins accepted work.
func (s *SpeechToText) Register(provider *SpeechProvider) (func(), error) {
	if s.lifetime.Err() != nil {
		return nil, context.Cause(s.lifetime)
	}
	id := provider.Info.ID
	if id == auto {
		return nil, errors.New("Speech provider id `auto` is reserved for automatic selection")
	}
	if !slices.Contains(provider.Info.Languages, auto) {
		return nil, fmt.Errorf("Speech provider %s must accept the language hint `auto`", id)
	}
	s.mu.Lock()
	if _, ok := s.providers[id]; ok {
		s.mu.Unlock()
		return nil, fmt.Errorf("Speech provider already registered: %s", id)
	}
	lifetime, cancel := context.WithCancelCause(context.Background())
	registration := &registration{provider: provider, lifetime: lifetime, cancel: cancel, unsubscribe: func() {}}
	s.providers[id] = registration
	s.order = append(s.order, id)
	s.mu.Unlock()
	if provider.Preparation != nil {
		registration.unsubscribe = provider.Preparation.Subscribe(s.changed)
	}
	s.changed()
	return func() { s.remove(registration) }, nil
}

func (s *SpeechToText) remove(registration *registration) {
	id := registration.provider.Info.ID
	s.mu.Lock()
	if s.providers[id] != registration {
		s.mu.Unlock()
		return
	}
	delete(s.providers, id)
	s.order = slices.DeleteFunc(s.order, func(item SpeechProviderID) bool { return item == id })
	s.mu.Unlock()
	registration.unsubscribe()
	s.changed()
	registration.cancel(errors.New("Speech provider unloaded"))
	registration.pending.Wait()
}

func (s *SpeechToText) registrations() []*registration {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*registration, 0, len(s.order))
	for _, id := range s.order {
		out = append(out, s.providers[id])
	}
	return out
}

func (s *SpeechToText) lookup(id SpeechProviderID) *registration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.providers[id]
}

// ListProviders reads the current recognizer roster: available provider
// facts in registration order.
func (s *SpeechToText) ListProviders() []SpeechProviderInfo {
	out := []SpeechProviderInfo{}
	for _, registration := range s.registrations() {
		out = append(out, registration.provider.Info)
	}
	return out
}

func (s *SpeechToText) changed() {
	s.mu.Lock()
	listeners := make([]func(), 0, len(s.listeners))
	for _, listener := range s.listeners {
		listeners = append(listeners, listener)
	}
	s.mu.Unlock()
	for _, listener := range listeners {
		listener()
	}
}

// Follow observes complete readiness snapshots; a slow reader coalesces
// intermediate progress. It yields an initial snapshot followed by the latest
// provider states until caller or the service ends; an already ended
// observer fails with its cause.
func (s *SpeechToText) Follow(caller context.Context, yield func(SpeechSnapshot) error) error {
	signal, cancel := context.WithCancelCause(caller)
	defer cancel(nil)
	stopLifetime := context.AfterFunc(s.lifetime, func() { cancel(context.Cause(s.lifetime)) })
	defer stopLifetime()
	if signal.Err() != nil {
		return context.Cause(signal)
	}
	if s.lifetime.Err() != nil {
		return context.Cause(s.lifetime)
	}
	wake := make(chan struct{}, 1)
	notify := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	s.mu.Lock()
	id := s.nextID
	s.nextID++
	s.listeners[id] = notify
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.listeners, id)
		s.mu.Unlock()
	}()
	// The lifetime is read directly: AfterFunc forwards it asynchronously.
	aborted := func() bool { return signal.Err() != nil || s.lifetime.Err() != nil }
	changed := true
	for !aborted() {
		if !changed {
			select {
			case <-wake:
			case <-signal.Done():
			}
		}
		if aborted() {
			break
		}
		changed = false
		select {
		case <-wake:
		default:
		}
		if err := yield(s.Snapshot()); err != nil {
			return err
		}
		select {
		case <-wake:
			changed = true
		default:
		}
	}
	return nil
}

func preparationOf(provider *SpeechProvider) SpeechPreparationState {
	if provider.Preparation == nil {
		return SpeechPreparationState{Phase: PhaseReady}
	}
	return provider.Preparation.Snapshot()
}

// Snapshot reads provider readiness and current user preferences together as
// one detached complete observation.
func (s *SpeechToText) Snapshot() SpeechSnapshot {
	providers := []SpeechProviderView{}
	registrations := s.registrations()
	for _, registration := range registrations {
		providers = append(providers, SpeechProviderView{SpeechProviderInfo: registration.provider.Info,
			Preparation: preparationOf(registration.provider)})
	}
	return SpeechSnapshot{Providers: providers, Selection: s.selection(registrations)}
}

// selection applies the saved preference: an explicit id is kept even while
// unregistered; `auto` takes the first registered `autoOrder` provider that
// records without preparation, else the first one that is neither
// unavailable nor failed, else the first registered one so its state explains
// the refusal. A saved language no registered provider lists is reported as
// `auto`.
func (s *SpeechToText) selection(registrations []*registration) SpeechSelection {
	language, choice := s.savedLanguage(registrations), volatileString(s.config.DefaultProvider)
	if choice != auto {
		return SpeechSelection{Mode: "explicit", ProviderID: choice, Language: language}
	}
	var registered []*SpeechProvider
	for _, id := range s.config.AutoOrder {
		for _, registration := range registrations {
			if registration.provider.Info.ID == id {
				registered = append(registered, registration.provider)
			}
		}
	}
	var chosen *SpeechProvider
	for _, provider := range registered {
		if recordable[preparationOf(provider).Phase] {
			chosen = provider
			break
		}
	}
	if chosen == nil {
		for _, provider := range registered {
			if !refusing[preparationOf(provider).Phase] {
				chosen = provider
				break
			}
		}
	}
	if chosen == nil && len(registered) > 0 {
		chosen = registered[0]
	}
	id := ""
	if chosen != nil {
		id = chosen.Info.ID
	} else if len(s.config.AutoOrder) > 0 {
		id = s.config.AutoOrder[0]
	}
	return SpeechSelection{Mode: "auto", ProviderID: id, Language: language}
}

// savedLanguage is the saved language hint, or `auto` when no registered
// provider lists it, as after its provider is removed.
func (s *SpeechToText) savedLanguage(registrations []*registration) string {
	language := volatileString(s.config.Language)
	for _, registration := range registrations {
		if slices.Contains(registration.provider.Info.Languages, language) {
			return language
		}
	}
	return auto
}

// Configure persists changed selection fields into this plugin's profile
// entry. The language must be listed by at least one registered provider; a
// provider that does not list it receives `auto` when it transcribes.
func (s *SpeechToText) Configure(patch SpeechSelectionPatch) error {
	settings, ok := s.ctx.Get(settingsKey)
	if !ok || settings == nil || s.entryID == "" {
		return errors.New("Speech selection requires the settings service and a profile entry")
	}
	choice := volatileString(s.config.DefaultProvider)
	if patch.ProviderID != nil {
		choice = *patch.ProviderID
	}
	if choice == auto {
		if len(s.config.AutoOrder) == 0 {
			return errors.New("Automatic speech provider selection requires a non-empty autoOrder")
		}
	} else if _, err := s.registered(choice); err != nil {
		return err
	}
	language := volatileString(s.config.Language)
	if patch.Language != nil {
		language = *patch.Language
	}
	if _, err := s.knownLanguage(language); err != nil {
		return err
	}
	update := map[string]any{}
	if patch.ProviderID != nil {
		update["defaultProvider"] = *patch.ProviderID
	}
	if patch.Language != nil {
		update["language"] = *patch.Language
	}
	return settings.Update(s.entryID, update, nil)
}

func (s *SpeechToText) registered(id SpeechProviderID) (*SpeechProvider, error) {
	registration := s.lookup(id)
	if registration == nil {
		return nil, fmt.Errorf("Speech provider is unavailable: %s", id)
	}
	return registration.provider, nil
}

// knownLanguage rejects a hint that no registered provider lists; such a
// value cannot come from any offered choice.
func (s *SpeechToText) knownLanguage(language string) (string, error) {
	for _, registration := range s.registrations() {
		if slices.Contains(registration.provider.Info.Languages, language) {
			return language, nil
		}
	}
	return "", fmt.Errorf("No registered speech provider supports language: %s", language)
}

// Prepare starts or joins provider-owned preparation of the exact registered
// provider; options are a task-local source selection validated by the
// provider.
func (s *SpeechToText) Prepare(id SpeechProviderID, options SpeechPreparationOptions) error {
	registration := s.lookup(id)
	if registration == nil {
		return fmt.Errorf("Speech provider is unavailable: %s", id)
	}
	if registration.provider.Preparation == nil {
		return nil
	}
	return registration.provider.Preparation.Prepare(options)
}

// CancelPreparation explicitly cancels provider preparation without tying it
// to a browser connection; it returns after the preparation task settles.
func (s *SpeechToText) CancelPreparation(id SpeechProviderID) error {
	registration := s.lookup(id)
	if registration == nil {
		return fmt.Errorf("Speech provider is unavailable: %s", id)
	}
	if registration.provider.Preparation == nil {
		return nil
	}
	return registration.provider.Preparation.Cancel()
}

// Resolve applies the saved selection and captures the provider. Missing
// providers and requested hints no registered provider lists fail
// explicitly; a saved hint no registered provider lists becomes `auto`. The
// captured provider receives the hint when it lists it and `auto` otherwise.
func (s *SpeechToText) Resolve(request SpeechRequest) (SpeechSpec, error) {
	if request.ProviderID == "" && volatileString(s.config.DefaultProvider) == auto && len(s.config.AutoOrder) == 0 {
		return SpeechSpec{}, errors.New("Automatic speech provider selection requires a non-empty autoOrder")
	}
	id := request.ProviderID
	if id == "" {
		id = s.selection(s.registrations()).ProviderID
	}
	provider, err := s.registered(id)
	if err != nil {
		return SpeechSpec{}, err
	}
	var language string
	if request.Language == nil {
		language = s.savedLanguage(s.registrations())
	} else if language, err = s.knownLanguage(*request.Language); err != nil {
		return SpeechSpec{}, err
	}
	if !slices.Contains(provider.Info.Languages, language) {
		language = auto
	}
	return SpeechSpec{Provider: provider, SpeechInput: SpeechInput{Audio: request.Audio, Language: language}}, nil
}

// Transcribe executes exactly the resolved provider; no fallback sends audio
// elsewhere. A withdrawn or replaced registration is rejected; the result is
// the final transcript after provider settlement.
func (s *SpeechToText) Transcribe(spec SpeechSpec, signal context.Context) (Transcript, error) {
	if signal.Err() != nil {
		return Transcript{}, context.Cause(signal)
	}
	s.mu.Lock()
	registration := s.providers[spec.Provider.Info.ID]
	if registration == nil || registration.provider != spec.Provider {
		s.mu.Unlock()
		return Transcript{}, errors.New("Resolved speech provider is no longer registered")
	}
	registration.pending.Add(1)
	s.mu.Unlock()
	defer registration.pending.Done()
	combined, cancel := context.WithCancelCause(signal)
	defer cancel(nil)
	stop := context.AfterFunc(registration.lifetime, func() { cancel(context.Cause(registration.lifetime)) })
	defer stop()
	if combined.Err() != nil {
		return Transcript{}, context.Cause(combined)
	}
	result, err := spec.Provider.Transcribe(spec.SpeechInput, combined)
	if err != nil {
		return Transcript{}, err
	}
	if combined.Err() != nil {
		return Transcript{}, context.Cause(combined)
	}
	return result, nil
}
