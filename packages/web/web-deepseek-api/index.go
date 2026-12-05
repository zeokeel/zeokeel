// Port of DSH packages/web/web-deepseek-api/src/index.ts.
//
// Register the DeepSeek Search and Fetch APIs in `ctx.web` as
// `deepseek-search-api` and `deepseek-fetch-api`. Each operation is one
// direct API request without an auxiliary model request. Each capability's
// billing setting chooses its credential. `auto` follows the conversation: a
// Session whose latest model request used the mounted `deepseek-account`
// route sends the account credential to that route's origin and otherwise the
// API key; one on the mounted `deepseek-official` route sends the API key; any
// other operation sends the API key and, without a key, the signed-in
// account's credential. `account` sends only the account credential and
// `api-key` only the API key. `ctx.deepseekAuth` orders the two kinds and
// binds each to its deployment. A capability with its own `*BaseURL` or
// `*ApiKeyEnv` uses only that endpoint and key instead, whatever its billing.
// Both providers report themselves not ready when their next operation would
// have no credential.

package webdeepseekapi

import (
	"context"
	"fmt"
	"regexp"

	cordis "github.com/zeokeel/zeokeel-kernel"

	deepseekauth "github.com/zeokeel/zeokeel/packages/account/deepseek-auth"
	"github.com/zeokeel/zeokeel/packages/boot/cmdline"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/web/web"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name used by loader diagnostics.
const Name = "web-deepseek-api"

// Inject is the web seam both providers register into, and the DeepSeek
// authentication their operations ask for credentials.
var Inject = []string{web.ServiceName, deepseekauth.ServiceName}

// Billing values.
const (
	BillingAuto    = "auto"
	BillingAccount = "account"
	BillingAPIKey  = "api-key"
)

// Config is the live settings section, read by the next search or fetch
// without re-registering either provider. Stored fields of earlier settings
// (`baseURL`, `apiKeyEnv`, `apiKey`) are not schema fields: they load without
// error and have no effect.
var Config = schemastery.Object(
	schemastery.Field("count", schemastery.Number().Step(1).Min(1).Max(50).Default(DeepSeekDefaultCount).Volatile()),
	schemastery.Field("searchRequestsPerSecond", schemastery.Number().Step(1).Min(1).Default(DeepSeekSearchRequestsPerSecond).Volatile()),
	schemastery.Field("sendOriginalQuestion", schemastery.Boolean().Default(true).Volatile()),
	schemastery.Field("searchBilling", schemastery.Union(BillingAuto, BillingAccount, BillingAPIKey).Default(BillingAuto).Volatile()),
	schemastery.Field("fetchBilling", schemastery.Union(BillingAuto, BillingAccount, BillingAPIKey).Default(BillingAuto).Volatile()),
	schemastery.Field("searchBaseURL", schemastery.String().Volatile()),
	schemastery.Field("searchApiKeyEnv", schemastery.String().Role("credential-ref").Volatile()),
	schemastery.Field("fetchBaseURL", schemastery.String().Volatile()),
	schemastery.Field("fetchApiKeyEnv", schemastery.String().Role("credential-ref").Volatile()),
)

// PluginConfig is the decoded Config: live references read per operation.
type PluginConfig struct {
	Count                   *cosmokit.Volatile `json:"count"`
	SearchRequestsPerSecond *cosmokit.Volatile `json:"searchRequestsPerSecond"`
	SendOriginalQuestion    *cosmokit.Volatile `json:"sendOriginalQuestion"`
	SearchBilling           *cosmokit.Volatile `json:"searchBilling"`
	FetchBilling            *cosmokit.Volatile `json:"fetchBilling"`
	SearchBaseURL           *cosmokit.Volatile `json:"searchBaseURL"`
	SearchAPIKeyEnv         *cosmokit.Volatile `json:"searchApiKeyEnv"`
	FetchBaseURL            *cosmokit.Volatile `json:"fetchBaseURL"`
	FetchAPIKeyEnv          *cosmokit.Volatile `json:"fetchApiKeyEnv"`
}

// capability resolves its endpoint and credential independently of the other.
type capability string

const (
	capabilitySearch capability = "search"
	capabilityFetch  capability = "fetch"
)

// rule ordered an operation's credentials: `auto` billing in a conversation
// on the account route, on the API-key route, or anywhere else, or an
// explicit billing.
type rule string

const (
	ruleAccountConversation  rule = "account-conversation"
	ruleOfficialConversation rule = "official-conversation"
	ruleOtherConversation    rule = "other-conversation"
	ruleAccount              rule = "account"
	ruleAPIKey               rule = "api-key"
)

// toolsPath is the path prefix of the Search and Fetch APIs under a DeepSeek
// origin.
const toolsPath = "/v1/tools"

// deepseekAPIKey is the credential reference of the official DeepSeek API key.
const deepseekAPIKey credentials.CredentialRef = "DEEPSEEK_API_KEY"

// deepseekBaseURLEnv names the DeepSeek deployment the model routes default
// to; without the account route, its origin receives the account credential.
const deepseekBaseURLEnv = "DEEPSEEK_BASE_URL"

// capabilityInfo is the display name, configuration prefix, and operation
// path of each capability.
var capabilityInfo = map[capability]struct{ subject, prefix, path string }{
	capabilitySearch: {"Search", "search", "/search"},
	capabilityFetch:  {"Fetch", "fetch", "/fetch"},
}

// ownSettings are a capability's own base URL and credential reference ("" =
// unset) and its billing.
type ownSettings struct {
	baseURL, ref, billing string
}

// Plugin registers the Search API and Fetch API providers.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.Plugin (DSH `inject`).
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate implements cordis.Plugin (DSH `apply`): register both providers
// over one live settings section. Each operation reads one settings snapshot
// and the route of the initiating Session's latest model request; each
// `ready()` call reads one snapshot and the route its caller names.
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
	own := func(c capability) ownSettings {
		if c == capabilitySearch {
			return ownSettings{volatileString(config.SearchBaseURL), volatileString(config.SearchAPIKeyEnv), billingOf(config.SearchBilling)}
		}
		return ownSettings{volatileString(config.FetchBaseURL), volatileString(config.FetchAPIKeyEnv), billingOf(config.FetchBilling)}
	}
	target := func(c capability, llmProvider string) (DeepSeekWebAuth, DeepSeekWebGuidance) {
		return resolveTarget(auth, c, own(c), llmProvider)
	}
	current := func(c capability, signal context.Context) (DeepSeekWebAuth, DeepSeekWebGuidance) {
		route := ""
		if initiator := initiatorSession(ctx, signal); initiator != nil {
			if requestContext := initiator.RequestContext(); requestContext != nil {
				route = requestContext.Provider
			}
		}
		return target(c, route)
	}
	ready := func(c capability) func(context.Context, string) (bool, error) {
		return func(_ context.Context, llmProvider string) (bool, error) {
			sources, _ := target(c, llmProvider)
			return IsDeepSeekWebAuthReady(sources), nil
		}
	}
	searchAPI := NewDeepSeekSearchAPIProvider(func(signal context.Context) DeepSeekSearchAPIOptions {
		sources, guidance := current(capabilitySearch, signal)
		options := DeepSeekSearchAPIOptions{
			Auth: sources, Guidance: guidance,
			Count:             volatileNumber(config.Count, DeepSeekDefaultCount),
			RequestsPerSecond: volatileNumber(config.SearchRequestsPerSecond, DeepSeekSearchRequestsPerSecond),
		}
		if volatileBool(config.SendOriginalQuestion, true) {
			options.OriginalQuestion = func(signal context.Context) string {
				return latestUserQuestion(initiatorSession(ctx, signal))
			}
		}
		return options
	})
	fetchAPI := NewDeepSeekFetchAPIProvider(func(signal context.Context) DeepSeekFetchAPIOptions {
		sources, guidance := current(capabilityFetch, signal)
		return DeepSeekFetchAPIOptions{Auth: sources, Guidance: guidance}
	})
	register := func() error {
		if _, err := runtime.RegisterSearchProvider(ctx, &readySearch{searchAPI, ready(capabilitySearch)}); err != nil {
			return err
		}
		_, err := runtime.RegisterFetchProvider(ctx, &readyFetch{fetchAPI, ready(capabilityFetch)})
		return err
	}
	// DSH's Loader imports every row in parallel and applies each as its
	// module graph resolves; this row's graph (it pulls in dsh-llm/message)
	// resolves after the boot pass applied the later `web-fetch-http` row, so
	// both providers list after it. Under a launcher, registration waits for
	// the committed startup signal, which a boot pass precedes (PARITY.md).
	if appReady, ok := ctx.Get(cmdline.AppReadyKey); ok && appReady != nil {
		cancel := appReady.OnReady(func() {
			if err := register(); err != nil {
				ctx.Logger().Error(Name+": "+err.Error(), nil)
			}
		})
		_, err := ctx.EffectLabeled(Name+": application readiness", func() cordis.Effect { return cordis.Effect{cancel} })
		return err
	}
	return register()
}

// readySearch is the Search API provider as registered, with `ready()`.
type readySearch struct {
	*DeepSeekSearchAPIProvider
	ready func(context.Context, string) (bool, error)
}

// Ready implements web.Readier.
func (p *readySearch) Ready(signal context.Context, llmProvider string) (bool, error) {
	return p.ready(signal, llmProvider)
}

// readyFetch is the Fetch API provider as registered, with `ready()`.
type readyFetch struct {
	*DeepSeekFetchAPIProvider
	ready func(context.Context, string) (bool, error)
}

// Ready implements web.Readier.
func (p *readyFetch) Ready(signal context.Context, llmProvider string) (bool, error) {
	return p.ready(signal, llmProvider)
}

// latestUserQuestion reads the text of the latest human prompt, the question
// that triggered the current turn; "" without a prompt. Injected user-role
// context carries another source kind.
func latestUserQuestion(s *session.Session) string {
	if s == nil {
		return ""
	}
	messages, err := s.DeriveMessages()
	if err != nil {
		return ""
	}
	for i := len(messages) - 1; i >= 0; i-- {
		message := messages[i]
		if message.Role == llm.RoleUser && message.Source.Kind == llm.SourceUser {
			return llm.ExtractTextContent(message.Content, llm.ExtractTextOptions{Separator: "\n"})
		}
	}
	return ""
}

// initiatorSession is the Session of the Agent initiating the operation
// carried by signal; nil outside one, without the agents service, or for a
// nil signal (a check outside any operation).
func initiatorSession(ctx cordis.Context, signal context.Context) *session.Session {
	if signal == nil {
		return nil
	}
	registry, ok := cordis.Get(ctx, coreagent.Key)
	if !ok || registry == nil {
		return nil
	}
	initiator, err := registry.CurrentInitiator(signal)
	if err != nil || initiator == nil {
		return nil
	}
	return initiator.Session()
}

var trailingSlashes = regexp.MustCompile(`/+$`)

// resolveTarget resolves the ordered credentials and endpoint guidance of one
// capability without reading credential values.
func resolveTarget(auth *deepseekauth.DeepSeekAuth, c capability, own ownSettings, llmProvider string) (DeepSeekWebAuth, DeepSeekWebGuidance) {
	info := capabilityInfo[c]
	guidance := func(custom bool) DeepSeekWebGuidance {
		return DeepSeekWebGuidance{Subject: info.subject, Plugin: Name, Custom: custom,
			BaseURLField: info.prefix + "BaseURL", APIKeyEnvField: info.prefix + "ApiKeyEnv"}
	}
	if own.baseURL != "" || own.ref != "" {
		reference := deepseekAPIKey
		if own.ref != "" {
			reference = credentials.CredentialRef(own.ref)
		}
		baseURL := own.baseURL
		if baseURL == "" {
			baseURL = DeepSeekWebAPIBaseURL
		}
		json := jsonString(string(reference))
		// A base URL that does not parse, or that embeds credentials, leaves
		// no source, so the provider is unavailable.
		sources := []DeepSeekWebAuthSource{}
		for _, candidate := range auth.Candidates(deepseekauth.DeepSeekAuthRequest{
			Consumer: Name, Accepts: []deepseekauth.DeepSeekAuthKind{deepseekauth.KindAPIKey}, Billing: deepseekauth.KindAPIKey,
			Destination: deepseekauth.DeepSeekAuthDestination{URL: trailingSlashes.ReplaceAllString(baseURL, "") + info.path},
			Connections: map[deepseekauth.DeepSeekAuthKind]deepseekauth.DeepSeekAuthConnection{
				deepseekauth.KindAPIKey: {BaseURL: baseURL, Reference: reference},
			},
		}) {
			if candidate.Unresolved == "" {
				sources = append(sources, CandidateSource(candidate))
			}
		}
		return DeepSeekWebAuth{
			Sources: sources,
			MissingCredentialMessage: fmt.Sprintf("DeepSeek %s API sends the API key under %s to its own endpoint, and no key is", info.subject, json) +
				fmt.Sprintf(" configured for %s. Guide the user to export %s in the launching environment, or to correct", json, json) +
				fmt.Sprintf(" %s.%sApiKeyEnv.", Name, info.prefix),
		}, guidance(true)
	}
	candidates := auth.Candidates(deepseekauth.DeepSeekAuthRequest{
		Consumer: Name, Accepts: []deepseekauth.DeepSeekAuthKind{deepseekauth.KindAccount, deepseekauth.KindAPIKey},
		Billing: own.billing, Route: llmProvider,
		Destination: deepseekauth.DeepSeekAuthDestination{Path: toolsPath + info.path},
	})
	var r rule
	if own.billing != BillingAuto {
		r = rule(own.billing)
	} else {
		switch auth.RouteKind(llmProvider) {
		case deepseekauth.KindAccount:
			r = ruleAccountConversation
		case deepseekauth.KindAPIKey:
			r = ruleOfficialConversation
		default:
			r = ruleOtherConversation
		}
	}
	ref := string(deepseekAPIKey)
	for _, candidate := range candidates {
		if candidate.Unresolved == "" && candidate.Reference != "" {
			ref = string(candidate.Reference)
			break
		}
	}
	sources := make([]DeepSeekWebAuthSource, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.Unresolved == "" {
			sources = append(sources, CandidateSource(candidate))
		} else {
			sources = append(sources, unresolved(c, candidate))
		}
	}
	return DeepSeekWebAuth{Sources: sources, MissingCredentialMessage: missingMessage(c, r, ref)}, guidance(false)
}

// unresolved is the source of a credential kind whose model route settings,
// or whose deployment in `DEEPSEEK_BASE_URL`, do not resolve.
func unresolved(c capability, candidate deepseekauth.DeepSeekAuthCandidate) DeepSeekWebAuthSource {
	if candidate.Unresolved == deepseekauth.UnresolvedDeployment {
		return unresolvedSource(c, "the DeepSeek account sign-in to the origin of "+deepseekBaseURLEnv+", and that value does not resolve",
			candidate.Error, "correct "+deepseekBaseURLEnv+" in the launching environment")
	}
	provider, credential := "DeepSeek API-key model provider", "that provider's API key"
	if candidate.Kind == deepseekauth.KindAccount {
		provider, credential = "DeepSeek account model provider", "the DeepSeek account sign-in"
	}
	return unresolvedSource(c, credential+" to the origin of the "+provider+", and that provider's settings do not resolve",
		candidate.Error, "correct that provider's settings on the Models page or in the deployment configuration")
}

// unresolvedSource is a misconfigured source whose diagnostic names what the
// operation sends where, the failure, and both recoveries.
func unresolvedSource(c capability, destination string, err error, recovery string) DeepSeekWebAuthSource {
	info := capabilityInfo[c]
	message := "undefined"
	if err != nil {
		message = err.Error()
	}
	return DeepSeekWebAuthSource{Kind: SourceMisconfigured, Message: fmt.Sprintf("DeepSeek %s API sends %s: %s. %s did not", info.subject, destination, message, info.subject) +
		fmt.Sprintf(" send the request. Guide the user to %s, or to set %s.%sBaseURL and %s.%sApiKeyEnv so", recovery, Name, info.prefix, Name, info.prefix) +
		fmt.Sprintf(" %s uses its own endpoint.", info.subject)}
}

// missingMessage is the model-facing diagnostic for an operation billed by r
// that has no credential to send.
func missingMessage(c capability, r rule, keyRef string) string {
	info := capabilityInfo[c]
	subject, prefix := info.subject, info.prefix
	ref := jsonString(keyRef)
	addKey := "add the DeepSeek API key on the Models page or export " + ref + " in the launching environment"
	billing := Name + "." + prefix + "Billing"
	settings := "on the Web search and fetch settings page"
	switch r {
	case ruleAccountConversation:
		return "DeepSeek " + subject + " API uses the DeepSeek account sign-in of this conversation, then the DeepSeek API key, and" +
			" neither is available: no signed-in DeepSeek account is available, and no key is configured for " + ref + ". Guide the" +
			" user to sign in to DeepSeek, or to " + addKey + "."
	case ruleOfficialConversation:
		return "DeepSeek " + subject + " API uses the DeepSeek API key, as this conversation's model provider does, and no key is" +
			" configured for " + ref + ". Guide the user to " + addKey + ", or to sign in to DeepSeek and set " + billing + " to \"account\"" +
			" " + settings + "."
	case ruleOtherConversation:
		return "DeepSeek " + subject + " API uses the DeepSeek API key, then the DeepSeek account sign-in, and neither is available:" +
			" no key is configured for " + ref + ", and no signed-in DeepSeek account is available. Guide the user to " + addKey + ", or" +
			" to sign in to DeepSeek."
	case ruleAccount:
		return "DeepSeek " + subject + " API bills only the signed-in DeepSeek account, and no signed-in DeepSeek account is" +
			" available. " + subject + " did not send the request. Guide the user to sign in to DeepSeek, or to set " + billing + " to" +
			" \"api-key\" or \"auto\" " + settings + "."
	case ruleAPIKey:
		return "DeepSeek " + subject + " API bills only the DeepSeek API key, and no key is configured for " + ref + ". Guide the user to" +
			" " + addKey + ", or to set " + billing + " to \"account\" or \"auto\" " + settings + "."
	}
	panic("web-deepseek-api: unexpected value " + string(r))
}

func volatileString(v *cosmokit.Volatile) string {
	if v == nil {
		return ""
	}
	s, _ := v.Get().(string)
	return s
}

func billingOf(v *cosmokit.Volatile) string {
	if s := volatileString(v); s != "" {
		return s
	}
	return BillingAuto
}

func volatileBool(v *cosmokit.Volatile, fallback bool) bool {
	if v == nil {
		return fallback
	}
	if b, ok := v.Get().(bool); ok {
		return b
	}
	return fallback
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
