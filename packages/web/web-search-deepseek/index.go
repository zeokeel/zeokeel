// Port of DSH packages/web/web-search-deepseek/src/index.ts.
//
// Register a DeepSeek-backed provider in `ctx.web`. It calls the
// Anthropic-compatible Messages API with native `web_search_20250305`.
// `ctx.deepseekAuth` releases its credential: a search initiated by a Session
// whose latest model request used the DeepSeek account route authenticates
// with the account sign-in when the search endpoint has the origin of that
// route's base URL and the account service allows the endpoint; every other
// search reuses `DEEPSEEK_API_KEY`. The provider does not reuse
// `DEEPSEEK_BASE_URL`; auxiliary search has its own endpoint configuration.
// The provider reports itself not ready for a model request whose search
// would have no credential.

package websearchdeepseek

import (
	"context"

	cordis "github.com/zeokeel/zeokeel-kernel"

	deepseekauth "github.com/zeokeel/zeokeel/packages/account/deepseek-auth"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	launchenvironment "github.com/zeokeel/zeokeel/packages/util/launch-environment"
	"github.com/zeokeel/zeokeel/packages/web/web"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name used by loader diagnostics.
const Name = "web-search-deepseek"

// Inject is the web seam this provider registers into, and the DeepSeek
// authentication its searches ask for credentials.
var Inject = []string{web.ServiceName, deepseekauth.ServiceName}

const defaultAPIKeyEnv = "DEEPSEEK_API_KEY"

// searchBaseURLEnv is the auxiliary-search endpoint, independent of the
// conversation adapter's `$DEEPSEEK_BASE_URL` and selected protocol.
const searchBaseURLEnv = "DEEPSEEK_SEARCH_BASE_URL"

// WebSearchDeepSeekSettingsNamespace is the settings namespace carrying this
// provider's endpoint, model, and key reference.
const WebSearchDeepSeekSettingsNamespace = "web-search-deepseek"

// Config is the plugin config schema (all fields volatile, so a settings
// change applies to the next search).
var Config = schemastery.Object(
	schemastery.Field("apiKey", schemastery.String().Role("secret").Volatile()),
	schemastery.Field("apiKeyEnv", schemastery.String().Role("credential-ref").Default(defaultAPIKeyEnv).Volatile()),
	// Declared here rather than only at the use site: a configuration surface
	// renders the resolved section, so a default the schema does not carry
	// reads there as no value at all.
	schemastery.Field("baseURL", schemastery.String().Volatile()),
	schemastery.Field("model", schemastery.String().Default(DeepSeekDefaultModel).Volatile()),
	schemastery.Field("apiVersion", schemastery.String().Default(DeepSeekDefaultAPIVersion).Volatile()),
	schemastery.Field("maxTokens", schemastery.Number().Step(1).Min(1).Default(DeepSeekDefaultMaxTokens).Volatile()),
	schemastery.Field("maxUses", schemastery.Number().Step(1).Min(1).Default(DeepSeekDefaultMaxUses).Volatile()),
)

// PluginConfig is the decoded Config: live references read per search.
type PluginConfig struct {
	APIKey     *cosmokit.Volatile `json:"apiKey"`
	APIKeyEnv  *cosmokit.Volatile `json:"apiKeyEnv"`
	BaseURL    *cosmokit.Volatile `json:"baseURL"`
	Model      *cosmokit.Volatile `json:"model"`
	APIVersion *cosmokit.Volatile `json:"apiVersion"`
	MaxTokens  *cosmokit.Volatile `json:"maxTokens"`
	MaxUses    *cosmokit.Volatile `json:"maxUses"`
}

// sectionSnapshot is one read of every config field.
type sectionSnapshot struct {
	apiKey     *string
	apiKeyEnv  string
	baseURL    *string
	model      string
	apiVersion string
	maxTokens  float64
	maxUses    float64
}

func (c PluginConfig) snapshot() sectionSnapshot {
	return sectionSnapshot{
		apiKey:     volatileString(c.APIKey),
		apiKeyEnv:  stringOr(volatileString(c.APIKeyEnv), defaultAPIKeyEnv),
		baseURL:    volatileString(c.BaseURL),
		model:      stringOr(volatileString(c.Model), DeepSeekDefaultModel),
		apiVersion: stringOr(volatileString(c.APIVersion), DeepSeekDefaultAPIVersion),
		maxTokens:  volatileNumber(c.MaxTokens, DeepSeekDefaultMaxTokens),
		maxUses:    volatileNumber(c.MaxUses, DeepSeekDefaultMaxUses),
	}
}

// Plugin registers the DeepSeek search provider with `ctx.web`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.Plugin (DSH `inject`).
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate implements cordis.Plugin (DSH `apply`).
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config PluginConfig
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	runtime, err := cordis.Require(ctx, web.Key)
	if err != nil {
		return err
	}
	auth, err := cordis.Require(ctx, deepseekauth.Key)
	if err != nil {
		return err
	}
	options := func() searchOptions { return resolveOptions(ctx, auth, config.snapshot()) }
	provider := NewDeepSeekSearchProvider(func() DeepSeekSearchProviderOptions { return options().DeepSeekSearchProviderOptions })
	_, err = runtime.RegisterSearchProvider(ctx, &registeredProvider{
		DeepSeekSearchProvider: provider,
		ready: func(signal context.Context, llmProvider string) (bool, error) {
			return searchConfigured(signal, auth, options(), llmProvider), nil
		},
	})
	return err
}

// registeredProvider is the provider as registered: its search plus a
// `ready()` answering whether a search for a model request on the given route
// would have a credential to send.
type registeredProvider struct {
	*DeepSeekSearchProvider
	ready func(signal context.Context, llmProvider string) (bool, error)
}

var _ web.Readier = (*registeredProvider)(nil)

// Ready implements web.Readier.
func (p *registeredProvider) Ready(signal context.Context, llmProvider string) (bool, error) {
	return p.ready(signal, llmProvider)
}

// searchOptions are the options for one search, with what the search asks
// `ctx.deepseekAuth`.
type searchOptions struct {
	DeepSeekSearchProviderOptions
	// authRequest is the request a search to endpoint makes for a model
	// request on route, or nil when the literal key is the only credential it
	// can send.
	authRequest func(route, endpoint string) *deepseekauth.DeepSeekAuthRequest
}

// resolveOptions projects one resolved section into the options the provider
// serves its next search with.
func resolveOptions(ctx cordis.Context, auth *deepseekauth.DeepSeekAuth, config sectionSnapshot) searchOptions {
	reference := credentials.CredentialRef(config.apiKeyEnv)
	literalAPIKey := ""
	if config.apiKey != nil {
		literalAPIKey = *config.apiKey
	}
	baseURL := DeepSeekDefaultBaseURL
	if config.baseURL != nil {
		baseURL = *config.baseURL
	} else if entry, ok := launchenvironment.LaunchEnvironmentOf(ctx).Get(searchBaseURLEnv); ok {
		baseURL = entry.Value
	}
	authRequest := func(route, endpoint string) *deepseekauth.DeepSeekAuthRequest {
		// The account sign-in pays only for a conversation on the account
		// route, and only through that route.
		accountConversation := auth.RouteKind(route) == deepseekauth.KindAccount
		if literalAPIKey != "" && !accountConversation {
			return nil
		}
		// A literal key is this provider's own credential, so beside it only
		// the account sign-in is asked for.
		accepts := []deepseekauth.DeepSeekAuthKind{deepseekauth.KindAccount, deepseekauth.KindAPIKey}
		if literalAPIKey != "" {
			accepts = []deepseekauth.DeepSeekAuthKind{deepseekauth.KindAccount}
		}
		billing := deepseekauth.KindAPIKey
		if accountConversation {
			billing = deepseekauth.BillingAuto
		}
		return &deepseekauth.DeepSeekAuthRequest{
			Consumer:    Name,
			Accepts:     accepts,
			Billing:     billing,
			Route:       route,
			Destination: deepseekauth.DeepSeekAuthDestination{URL: endpoint},
			// The referenced key is this provider's own too: it goes to the
			// search endpoint, whatever the API-key route uses.
			Connections: map[deepseekauth.DeepSeekAuthKind]deepseekauth.DeepSeekAuthConnection{
				deepseekauth.KindAPIKey: {BaseURL: baseURL, Reference: reference},
			},
			// Official DeepSeek expects `x-api-key`; an Anthropic-compatible
			// proxy may expect `Authorization: Bearer`.
			APIKeyHeaders: []deepseekauth.DeepSeekAPIKeyHeader{"x-api-key", "authorization"},
		}
	}
	return searchOptions{
		authRequest: authRequest,
		DeepSeekSearchProviderOptions: DeepSeekSearchProviderOptions{
			APIKey: literalAPIKey,
			Authorize: func(signal context.Context, endpoint string) (*SearchAuth, error) {
				// The latest request context names the route that served the
				// model request which called this search.
				initiator, err := initiatorSession(ctx, signal)
				if err != nil {
					return nil, err
				}
				route := ""
				if initiator != nil {
					if requestContext := initiator.RequestContext(); requestContext != nil {
						route = requestContext.Provider
					}
				}
				request := authRequest(route, endpoint)
				if request == nil {
					return nil, nil
				}
				authorization, err := auth.Authorize(signal, *request)
				if err != nil || authorization == nil {
					return nil, err
				}
				return searchAuthOf(authorization), nil
			},
			APIKeyEnv:  reference,
			BaseURL:    baseURL,
			Model:      config.model,
			APIVersion: config.apiVersion,
			MaxTokens:  config.maxTokens,
			MaxUses:    config.maxUses,
			RecordRequest: func(signal context.Context, request DeepSeekSearchLlmRequest) error {
				initiator, err := initiatorSession(ctx, signal)
				if err != nil || initiator == nil {
					return err
				}
				_, err = initiator.Append(EventSearchLlmRequest, request, nil)
				return err
			},
		},
	}
}

// searchAuthOf projects a released authorization onto what a search reads.
func searchAuthOf(authorization *deepseekauth.DeepSeekAuthorization) *SearchAuth {
	out := &SearchAuth{Kind: authorization.Kind, Headers: authorization.Headers, Revoked: authorization.Revoked}
	if authorization.Reject != nil {
		reject := authorization.Reject
		out.Reject = func() error { reject(); return nil }
	}
	return out
}

// initiatorSession is the Session of the Agent initiating the operation
// carried by signal, or nil outside an initiator boundary or without the
// agents service.
func initiatorSession(ctx cordis.Context, signal context.Context) (*session.Session, error) {
	registry, ok := cordis.Get(ctx, coreagent.Key)
	if !ok || registry == nil {
		return nil, nil
	}
	initiator, err := registry.CurrentInitiator(signal)
	if err != nil || initiator == nil {
		return nil, err
	}
	return initiator.Session(), nil
}

// searchConfigured reports whether the search a model request on route would
// make has a credential, checked in the order the search resolves them. A
// route whose settings do not resolve, or a failed read, answers false. Only
// presence is checked.
func searchConfigured(_ context.Context, auth *deepseekauth.DeepSeekAuth, options searchOptions, route string) bool {
	request := options.authRequest(route, options.BaseURL+"/messages")
	if request != nil {
		for _, candidate := range auth.Candidates(*request) {
			// The search stops at a route whose settings do not resolve
			// before it reads any credential.
			if candidate.Unresolved != "" {
				return false
			}
			configured, err := candidate.Configured()
			if err != nil {
				// The search fails on this read before it tries the next
				// credential.
				return false
			}
			if configured {
				return true
			}
		}
	}
	return options.APIKey != ""
}

func volatileString(v *cosmokit.Volatile) *string {
	if v == nil {
		return nil
	}
	if s, ok := v.Get().(string); ok {
		return &s
	}
	return nil
}

func stringOr(value *string, fallback string) string {
	if value == nil {
		return fallback
	}
	return *value
}

func volatileNumber(v *cosmokit.Volatile, fallback float64) float64 {
	if v == nil {
		return fallback
	}
	switch n := v.Get().(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case int64:
		return float64(n)
	}
	return fallback
}
