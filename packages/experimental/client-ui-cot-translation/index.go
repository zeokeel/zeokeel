// Port of DSH packages/experimental/client-ui-cot-translation/src/index.ts:
// Host access to machine translation of displayed reasoning.

package cottranslation

import (
	"context"
	"errors"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	sessioncontroller "github.com/zeokeel/zeokeel/packages/api/session-controller"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/experimental/translator"
	dshsettings "github.com/zeokeel/zeokeel/packages/settings/settings"
	typertregistry "github.com/zeokeel/zeokeel/packages/typert/registry"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service and Remote namespace (DSH `ctx.cotTranslation`).
const ServiceName = "cotTranslation"

// Key is the `cotTranslation` service key.
var Key = cordis.NewServiceKey[*CotTranslationController](ServiceName)

// ConfigSchema is DSH `CotTranslationController.Config`: the live
// preferences presented on the bundle's Plugins page.
var ConfigSchema = schemastery.Object(
	schemastery.Field("provider", schemastery.Union(anyStrings(ProviderPreferences)...).Default("bing").Volatile()),
	schemastery.Field("targetLanguage", schemastery.String().Pattern(LanguagePreferencePattern.String()).Default("auto").Volatile()),
)

func anyStrings(values []string) []any {
	out := make([]any, len(values))
	for index, value := range values {
		out[index] = value
	}
	return out
}

// Config is the decoded ConfigSchema; both fields are live (volatile) values.
type Config struct {
	// Provider is the explicit translation provider, defaulting to Bing.
	Provider *cosmokit.Volatile `json:"provider"`
	// TargetLanguage is the target language code; auto follows the browser UI locale.
	TargetLanguage *cosmokit.Volatile `json:"targetLanguage"`
}

// Translator is the part of the `translator` service the controller uses.
type Translator interface {
	MaxTextChars() int
	AvailableProviders(signal context.Context) ([]translator.TranslationProvider, error)
	Resolve(request translator.TranslationRequest) (translator.TranslationSpec, error)
	Translate(spec translator.TranslationSpec, signal context.Context) (string, error)
}

// AgentResolver is the part of `sessionController` used for ordinary GUI
// Session activation.
type AgentResolver interface {
	ResolveAgent(id session.SessionID) sessioncontroller.ApiSessionAgentResult
}

// CotTranslationController is the optional reasoning translation service; it
// delegates Session-bound storage to the translator.
type CotTranslationController struct {
	config     Config
	translator func() (Translator, bool)
	agents     func() (AgentResolver, bool)
	warn       func(message string)
}

// NewController builds the controller over its live dependencies.
func NewController(config Config, translatorOf func() (Translator, bool), agentsOf func() (AgentResolver, bool), warn func(string)) *CotTranslationController {
	return &CotTranslationController{config: config, translator: translatorOf, agents: agentsOf, warn: warn}
}

// Name implements cordis.Service.
func (c *CotTranslationController) Name() string { return ServiceName }

func stringOf(value *cosmokit.Volatile) string {
	text, _ := value.Get().(string)
	return text
}

func aborted(signal context.Context) error {
	if signal == nil || signal.Err() == nil {
		return nil
	}
	return context.Cause(signal)
}

var errUnavailable = errors.New("translator service is unavailable")

// Limits reads accepted translation preferences and the current request limit
// without sending text.
func (c *CotTranslationController) Limits(signal context.Context) (CotTranslationSnapshot, error) {
	if cause := aborted(signal); cause != nil {
		return CotTranslationSnapshot{}, cause
	}
	service, ok := c.translator()
	if !ok {
		return CotTranslationSnapshot{}, errUnavailable
	}
	available, err := service.AvailableProviders(signal)
	if err != nil {
		return CotTranslationSnapshot{}, err
	}
	if cause := aborted(signal); cause != nil {
		return CotTranslationSnapshot{}, cause
	}
	return CotTranslationSnapshot{MaxTextChars: service.MaxTextChars(),
		Preferences:        CotTranslationPreferences{Provider: stringOf(c.config.Provider), TargetLanguage: stringOf(c.config.TargetLanguage)},
		AvailableProviders: available}, nil
}

func failed() *gateway.RemoteError {
	return gateway.NewRemoteError(ErrorFailed, "Translation failed", map[string]any{})
}

// Translate translates one displayed fragment through the reader's selected
// provider. An uncached inactive Session joins ordinary GUI activation before
// one retry. Failures omit the source and provider response; cancellation
// stops this caller's wait, not the shared activation.
func (c *CotTranslationController) Translate(request translator.TranslationRequest, signal context.Context) (string, error) {
	if cause := aborted(signal); cause != nil {
		return "", cause
	}
	text, err := c.translate(request, signal)
	if err == nil {
		return text, nil
	}
	if cause := aborted(signal); cause != nil {
		return "", cause
	}
	return "", failed()
}

func (c *CotTranslationController) translate(request translator.TranslationRequest, signal context.Context) (string, error) {
	service, ok := c.translator()
	if !ok {
		return "", errUnavailable
	}
	spec, err := c.resolveSelected(service, request)
	if err != nil {
		return "", err
	}
	text, err := service.Translate(spec, signal)
	if err == nil {
		return text, nil
	}
	var inactive *translator.TranslationError
	if !errors.As(err, &inactive) || inactive.Code != translator.CodeSessionInactive || spec.SessionID == "" {
		return "", err
	}
	if cause := aborted(signal); cause != nil {
		return "", cause
	}
	agents, ok := c.agents()
	if !ok {
		return "", errors.New("session controller is unavailable")
	}
	activation := make(chan error, 1)
	go func() {
		result := agents.ResolveAgent(spec.SessionID)
		var failure error
		if result.Error != nil {
			failure = result.Error
		}
		if failure != nil && aborted(signal) != nil {
			c.warn("Reasoning translation Session activation failed after cancellation")
		}
		activation <- failure
	}()
	var done <-chan struct{}
	if signal != nil {
		done = signal.Done()
	}
	select {
	case err := <-activation:
		if err != nil {
			return "", err
		}
	case <-done:
		return "", context.Cause(signal)
	}
	if cause := aborted(signal); cause != nil {
		return "", cause
	}
	retry, err := c.resolveSelected(service, translator.TranslationRequest{Text: spec.Text, TargetLanguage: spec.TargetLanguage,
		SourceLanguage: spec.SourceLanguage, Provider: spec.Provider, SessionID: spec.SessionID})
	if err != nil {
		return "", err
	}
	return service.Translate(retry, signal)
}

func (c *CotTranslationController) resolveSelected(service Translator, request translator.TranslationRequest) (translator.TranslationSpec, error) {
	accepted := stringOf(c.config.Provider)
	provider := request.Provider
	if provider == "" {
		provider = accepted
	}
	if provider != accepted {
		return translator.TranslationSpec{}, errors.New("Translation provider is not selected")
	}
	targetLanguage := stringOf(c.config.TargetLanguage)
	if targetLanguage != "auto" && request.TargetLanguage != targetLanguage {
		return translator.TranslationSpec{}, errors.New("Translation language is not selected")
	}
	request.Provider = provider
	return service.Resolve(request)
}

type translateArgs struct {
	Request RemoteRequest `remote:"request"`
}

// Plugin is the `cotTranslation` Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return ServiceName }

// Inject implements cordis.Plugin (DSH `inject = ['translator', 'typert',
// 'sessionController']`): the translator service the controller calls, the
// typert registry the Remote methods register with, and the session controller
// that owns ordinary GUI Session activation.
func (*Plugin) Inject() []string {
	return []string{translator.ServiceName, typertregistry.ServiceName, sessioncontroller.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate provides the controller and its Remote methods.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	logger := ctx.Logger()
	controller := NewController(config,
		func() (Translator, bool) {
			service, ok := cordis.Get(ctx, translator.Key)
			return service, ok && service != nil
		},
		func() (AgentResolver, bool) {
			service, ok := cordis.Get(ctx, sessioncontroller.Key)
			return service, ok && service != nil
		},
		func(message string) { logger.Warn(message, nil) })
	if err := dshsettings.ConfigurePresentation(ctx, dshsettings.Presentation{Auto: dshsettings.Bool(false)}); err != nil {
		return err
	}
	if _, err := ctx.Provide(Key, controller); err != nil {
		return err
	}
	_, err := gateway.Register(ctx, cotTranslationMethods...)
	return err
}

// cotTranslationOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func cotTranslationOf(inv *gateway.Invocation) *CotTranslationController {
	return gateway.MustReceiver[*CotTranslationController](inv)
}

// cotTranslation// options is the option list every `cotTranslation` method carries: the Cordis
// key checked (and resolved) at call time, plus the trailing `signal`.
var options = []gateway.Option{gateway.WithService(ServiceName), gateway.WithCancellation()}

// cotTranslationMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
var cotTranslationMethods = []gateway.Method{
	gateway.Unary(ServiceName, "limits", func(inv *gateway.Invocation, _ struct{}) (CotTranslationSnapshot, error) {
		return cotTranslationOf(inv).Limits(inv.Signal)
	}, options...),
	gateway.Unary(ServiceName, "translate", func(inv *gateway.Invocation, args translateArgs) (string, error) {
		return cotTranslationOf(inv).Translate(args.Request.TranslationRequest, inv.Signal)
	}, options...),
}

func init() { gateway.Declare(PackageName, cotTranslationMethods...) }
