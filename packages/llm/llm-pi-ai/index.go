// Port of DSH packages/llm/llm-pi-ai/src/index.ts: the `llm-pi-ai` adapter
// plugin.

package llmpiai

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/credentials/authorization"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	dshsettings "github.com/zeokeel/zeokeel/packages/settings/settings"
	launchenv "github.com/zeokeel/zeokeel/packages/util/launch-environment"
	"github.com/zeokeel/zeokeel/packages/util/values"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/loader"
	z "github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the plugin name (`llm-pi-ai`), also the default settings namespace.
const Name = "llm-pi-ai"

// RequestHeadersEvent is the `llm-pi-ai/request-headers` waterfall: args are
// (PiAiRequestHeaderContext, http.Header); listeners call next.Next() and
// return the http.Header to send. A listener reports a failure by panicking
// with an error (a *HeaderTypeError hides its detail).
const RequestHeadersEvent = "llm-pi-ai/request-headers"

// Options is the decoded Config.
type Options struct {
	Providers *cosmokit.Volatile `json:"providers"`
}

// Plugin is the Loader row `@deepseek-ai/dsh-llm-pi-ai`.
type Plugin struct {
	entry *loader.Entry
	// client is the HTTP client protocol calls use (tests replace it).
	client *http.Client
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.PluginInjector.
func (*Plugin) Inject() []string { return []string{llm.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// BindEntry implements loader.EntryAware.
func (p *Plugin) BindEntry(entry *loader.Entry) { p.entry = entry }

type registrationFact struct {
	Provider    string                  `json:"provider"`
	DisplayName string                  `json:"displayName"`
	RetryPolicy llm.ResolvedRetryPolicy `json:"retryPolicy"`
}

func registrationFacts(profiles *profileSet) []registrationFact {
	facts := make([]registrationFact, 0, len(profiles.order))
	for _, provider := range profiles.order {
		profile := profiles.byRoute[provider]
		facts = append(facts, registrationFact{Provider: provider, DisplayName: profile.displayName, RetryPolicy: profile.retryPolicy})
	}
	sort.SliceStable(facts, func(i, j int) bool { return facts[i].Provider < facts[j].Provider })
	return facts
}

func directoryEntries(profiles *profileSet, settingsNs string) []llm.LlmConfigurableProvider {
	var order []string
	entries := map[string]llm.LlmConfigurableProvider{}
	declare := func(provider, displayName string, failure *string) {
		installed := catalogProvider(provider)
		entry := llm.LlmConfigurableProvider{Provider: provider, DisplayName: displayName, Declared: boolPtr(installed == nil)}
		if row, ok := profiles.rows[provider]; ok {
			entry.SettingsNs, entry.SettingsPath = row, []string{}
		} else {
			entry.SettingsNs, entry.SettingsPath = settingsNs, []string{providerDictSettingsKey, provider}
		}
		if installed != nil {
			built := &piProvider{ID: installed.ID, Auth: installed.auth()}
			if installed.BaseURL != nil {
				built.BaseURL = *installed.BaseURL
			}
			providerDefaultsOf(built, &entry)
		}
		if failure != nil {
			entry.Error = *failure
		}
		if _, seen := entries[provider]; !seen {
			order = append(order, provider)
		}
		entries[provider] = entry
	}
	for _, provider := range catalogProviderIDs() {
		declare(provider, provider, nil)
	}
	for _, provider := range profiles.order {
		profile := profiles.byRoute[provider]
		declare(provider, profile.displayName, profile.catalogError)
	}
	out := make([]llm.LlmConfigurableProvider, len(order))
	for i, provider := range order {
		out[i] = entries[provider]
	}
	return out
}

// Activate implements cordis.Plugin.
func (p *Plugin) Activate(ctx cordis.Context, config cordis.Value) error {
	var options Options
	if err := z.Decode(config, &options); err != nil {
		return err
	}
	if options.Providers == nil {
		return errors.New("llm-pi-ai: providers is not a volatile Config field")
	}
	runtime, err := cordis.Require(ctx, llm.Key)
	if err != nil {
		return err
	}
	if err := dshsettings.ConfigurePresentation(ctx, dshsettings.Presentation{Auto: dshsettings.Bool(false)}); err != nil {
		return err
	}
	settingsNs := Name
	if p.entry != nil && p.entry.Options().ID() != "" {
		settingsNs = p.entry.Options().ID()
	}
	client := p.client
	if client == nil {
		client = http.DefaultClient
	}
	var mu sync.Mutex
	var lastRaw any
	var memoOrder []string
	var memo map[string]*resolvedProfile
	ownGeneration := 0
	own := func() ([]string, map[string]*resolvedProfile, error) {
		raw := options.Providers.Get()
		if memo != nil && values.DeepEqualJson(raw, lastRaw) {
			return memoOrder, memo, nil
		}
		next, order, err := resolveProfiles(cloneValue(raw), false)
		if err != nil {
			return nil, nil, err
		}
		lastRaw, memo, memoOrder = cloneValue(raw), next, order
		ownGeneration++
		return order, next, nil
	}
	rows := emptyRowRoutes()
	laidOwn := -1
	var laidRows rowRoutes
	var laid *profileSet
	routes := func() (*profileSet, error) {
		mu.Lock()
		defer mu.Unlock()
		order, dict, err := own()
		if err != nil {
			return nil, err
		}
		if laid == nil || laidOwn != ownGeneration || laidRows != rows {
			laidOwn, laidRows, laid = ownGeneration, rows, routesInEffect(order, dict, rows)
		}
		return laid, nil
	}
	if _, err := routes(); err != nil {
		return err
	}
	resolveAPIKey := func(provider string, profile *resolvedProfile) (*string, error) {
		if profile.apiKeyEnv == nil {
			return nil, nil
		}
		ref := *profile.apiKeyEnv
		var hit string
		found := false
		if store, mounted := cordis.Get(ctx, credentials.Key); mounted && store != nil {
			resolved, err := store.Resolve(ref)
			if err != nil {
				return nil, err
			}
			if resolved != nil {
				hit, found = resolved.Value, true
			}
		} else if entry, ok := launchenv.LaunchEnvironmentOf(ctx).Get(string(ref)); ok {
			hit, found = entry.Value, true
		}
		if found && hit != "" {
			checked := credentials.NormalizeApiKey(hit)
			if checked.OK {
				return &checked.Value, nil
			}
			defect := fmt.Sprintf("is blank; set %s to the raw key (the web Models page writes it) or export it in the launching environment", ref)
			if checked.Reason != credentials.ApiKeyEmpty {
				defect = fmt.Sprintf("contains characters no HTTP header can carry; set %s to the raw key alone (the web Models page writes it)", ref)
			}
			return nil, llm.NewLlmError(fmt.Sprintf("llm-pi-ai: the API key resolved from %s %s", ref, defect), llm.InvalidCredentialCode, nil)
		}
		return nil, llm.NewLlmError(fmt.Sprintf("llm-pi-ai: no credential for provider route %q; its profile resolves %s, which is not"+
			" set — store %s through the credentials service (the web Models page writes it) or export it,"+
			" and remove apiKeyEnv only if this provider should authenticate from pi-ai's own environment discovery", provider, ref, ref), "MISSING_CREDENTIAL", nil)
	}
	adapter := newPiAiAdapter(adapterOptions{
		profiles:      routes,
		resolveAPIKey: resolveAPIKey,
		credentials:   credentialStoreFrom(ctx),
		authContext:   authContextFrom(ctx),
		client:        client,
		prepareHeaders: func(request PiAiRequestHeaderContext, headers http.Header) (out http.Header, err error) {
			defer func() {
				if recovered := recover(); recovered != nil {
					if e, ok := recovered.(error); ok {
						err = e
					} else {
						err = errors.New("the contributing plugin threw a non-Error value; throw an Error with a safe diagnostic")
					}
				}
			}()
			result := ctx.Waterfall(RequestHeadersEvent, []cordis.Value{request, headers}, func([]cordis.Value) cordis.Value { return headers })
			if h, ok := result.(http.Header); ok {
				return h, nil
			}
			return headers, nil
		},
		resolveAttachments: func() attachment.AttachmentStore {
			if store, mounted := cordis.Get(ctx, attachment.Key); mounted {
				return store
			}
			return nil
		},
		onReplayDegrade: func(provider, model, reason string) {
			ctx.Logger().Warn(fmt.Sprintf("llm-pi-ai: unusable replay state on assistant history for route \"%s/%s\";"+
				" sending that message as provider-neutral content (%s)", provider, model, reason), nil)
		},
		onThinkingOmitted: func(provider, model string, count int) {
			ctx.Logger().Debug(fmt.Sprintf("llm-pi-ai: omitted stale thinking from %d assistant message(s) for route \"%s/%s\"", count, provider, model), nil)
		},
	})
	if _, err := ctx.Inject([]string{authorization.ServiceName}, func(child cordis.Context) error {
		if service, mounted := cordis.Get(child, authorization.Key); mounted && service != nil {
			registerPiAiFlows(child, service)
		}
		return nil
	}); err != nil {
		return err
	}
	var directory *llm.DirectoryRegistrationHandle
	var directoryFacts []llm.LlmConfigurableProvider
	ensureDirectory := func() error {
		profiles, err := routes()
		if err != nil {
			return err
		}
		entries := directoryEntries(profiles, settingsNs)
		if directory != nil && values.DeepEqualJson(entries, directoryFacts) {
			return nil
		}
		if directory == nil {
			handle, err := runtime.RegisterConfigurableProviders(ctx, entries)
			if err != nil {
				return err
			}
			directory = handle
		} else if err := directory.Replace(entries); err != nil {
			return err
		}
		directoryFacts = entries
		return nil
	}
	if err := ensureDirectory(); err != nil {
		return err
	}
	if _, err := runtime.RegisterModelDiscovery(ctx, settingsNs, func(signal context.Context, request llm.LlmModelDiscoveryRequest) ([]llm.LlmDiscoveredModel, error) {
		return discoverModels(client, signal, request, func() *storedDiscoveryProfile {
			if request.Provider == "" {
				return nil
			}
			profiles, err := routes()
			if err != nil {
				return nil
			}
			profile := profiles.get(request.Provider)
			if profile == nil {
				return nil
			}
			return &storedDiscoveryProfile{headers: profile.headers, resolveAPIKey: func() (*string, error) { return resolveAPIKey(request.Provider, profile) }}
		})
	}); err != nil {
		return err
	}
	var registration *llm.AdapterRegistrationHandle
	var registeredFacts []registrationFact
	factsKnown := false
	ensureRegistrationFacts := func() error {
		profiles, err := routes()
		if err != nil {
			return err
		}
		facts := registrationFacts(profiles)
		if factsKnown && values.DeepEqualJson(facts, registeredFacts) {
			return nil
		}
		providers := append([]string(nil), profiles.order...)
		if registration == nil {
			if len(providers) == 0 {
				registeredFacts, factsKnown = facts, true
				return nil
			}
			handle, err := runtime.RegisterAdapter(ctx, providers, adapter)
			if err != nil {
				return err
			}
			registration = handle
		} else if err := registration.Replace(providers); err != nil {
			return err
		}
		registeredFacts, factsKnown = facts, true
		return nil
	}
	if err := ensureRegistrationFacts(); err != nil {
		return err
	}
	if _, err := ctx.On("loader/volatile-update", func([]cordis.Value) cordis.EventResult {
		err := ensureRegistrationFacts()
		if err == nil {
			err = ensureDirectory()
		}
		if err != nil {
			ctx.Logger().Error("llm-pi-ai: configuration conflicts with an existing provider route", nil)
			ctx.Logger().Error(err.Error(), nil)
		}
		return cordis.Continue()
	}); err != nil {
		return err
	}
	_, err = newPiAiProviderRegistry(ctx, p.entry, func(next rowRoutes) error {
		mu.Lock()
		previous := rows
		rows = next
		mu.Unlock()
		err := ensureRegistrationFacts()
		if err == nil {
			err = ensureDirectory()
		}
		if err != nil {
			mu.Lock()
			rows = previous
			mu.Unlock()
			_ = ensureRegistrationFacts()
			_ = ensureDirectory()
			return err
		}
		return nil
	})
	return err
}
