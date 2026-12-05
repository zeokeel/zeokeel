// Port of DSH packages/llm/llm-deepseek-api-key/src/index.ts.
//
// API-key authentication, credential-gated discovery, and the official model
// listing for the official DeepSeek route.

package llmdeepseekapikey

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	deepseekauth "github.com/zeokeel/zeokeel/packages/account/deepseek-auth"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	llmdeepseek "github.com/zeokeel/zeokeel/packages/llm/llm-deepseek"
	launchenvironment "github.com/zeokeel/zeokeel/packages/util/launch-environment"
	"github.com/zeokeel/zeokeel/third_party/loader"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// Name is the DSH plugin name (`export const name`).
const Name = "llm-deepseek-api-key"

// Provider is the route this plugin owns.
const Provider = "deepseek-official"

// logTag is the console tag of listing diagnostics.
const logTag = "[" + Name + "]"

// HTTPClient is the Messages/listing transport seam for tests (nil = default).
var HTTPClient llmdeepseek.HTTPDoer

// listingLoader overrides the `/models` request (tests; nil = official request).
var listingLoader llmdeepseek.ListingLoader

// warnLine writes one console.warn line.
var warnLine = func(line string) { fmt.Fprintln(os.Stderr, line) }

// officialConnection is the connection facts of one operation: protocol
// settings plus the catalog resolved with them.
type officialConnection struct {
	*ResolvedDeepSeekOptions
	// offered are the selectable models.
	offered []llmdeepseek.DeepSeekCatalogModel
	// refusals are listed models refused before network I/O, by id.
	refusals map[string]llmdeepseek.CatalogRefusal
	// badges are listed badges of offered models, by id.
	badges map[string]llm.LlmModelBadge
}

// Plugin is the `llm-deepseek-api-key` Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return PackageName }

// Inject implements cordis.Plugin (DSH `inject`).
func (Plugin) Inject() []string { return []string{llm.ServiceName, deepseekauth.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate implements cordis.Plugin (DSH `apply`).
// The kernel validates value against ConfigSchema before activation, so it
// already carries the volatile cells PlainOptions reads.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	// The kernel validates the config before activation; a value read from a
	// YAML file arrives as an ordered session-format object (D12), whose
	// members are already validated (including the volatile cells).
	config, ok := sf.Members(value)
	if !ok {
		validated, err := Config.Validate(value)
		if err != nil {
			return err
		}
		config, _ = sf.Members(validated)
	}
	return apply(ctx, config)
}

func apply(ctx cordis.Context, config map[string]any) error {
	settingsNs := Name
	if l, ok := cordis.Get(ctx, loader.ServiceKey); ok && l != nil {
		// DSH reads the owning entry's own `options.id` (its settings
		// namespace), not the loader uid: an entry nested in an `include`
		// carries an `include:`-prefixed uid, which is not a settings
		// namespace and breaks every settingsNs lookup downstream.
		if id, ok := l.LocateLocalID(ctx.Fiber()); ok {
			settingsNs = id
		}
	}
	auth, ok := cordis.Get(ctx, deepseekauth.Key)
	if !ok || auth == nil {
		return errors.New(Name + ": the deepseekAuth service is unavailable")
	}
	runtime, ok := cordis.Get(ctx, llm.Key)
	if !ok || runtime == nil {
		return errors.New(Name + ": the llm service is unavailable")
	}
	options := func() (*ResolvedDeepSeekOptions, error) {
		return ResolveAdapterOptions(PlainOptions(config), launchenvironment.LaunchEnvironmentOf(ctx))
	}
	if _, err := options(); err != nil {
		return err
	}
	// Every other DeepSeek consumer billed by the API key sends this route's key to this route's deployment.
	// (DSH registers it in a labeled effect; Connect ties it to ctx itself.)
	if _, err := auth.Connect(ctx, deepseekauth.KindAPIKey, Provider, func() (deepseekauth.DeepSeekAuthConnection, error) {
		connection, err := options()
		if err != nil {
			return deepseekauth.DeepSeekAuthConnection{}, err
		}
		return deepseekauth.DeepSeekAuthConnection{BaseURL: connection.BaseURL, Reference: connection.APIKeyEnv, Owner: settingsNs}, nil
	}); err != nil {
		return err
	}
	// resolveAuth releases the key for endpoint from one configuration
	// generation in the header Messages expects; nil when none is configured or
	// endpoint is outside the route's deployment. An unusable key fails as
	// INVALID_CREDENTIAL; store failures propagate.
	resolveAuth := func(signal context.Context, connection *ResolvedDeepSeekOptions, endpoint string) (*llmdeepseek.DeepSeekRequestAuth, error) {
		if signal == nil {
			signal = context.Background()
		}
		authorization, err := auth.Authorize(signal, deepseekauth.DeepSeekAuthRequest{
			Consumer: settingsNs, Accepts: []deepseekauth.DeepSeekAuthKind{deepseekauth.KindAPIKey}, Billing: deepseekauth.KindAPIKey,
			Destination: deepseekauth.DeepSeekAuthDestination{URL: endpoint},
			Connections: map[deepseekauth.DeepSeekAuthKind]deepseekauth.DeepSeekAuthConnection{
				deepseekauth.KindAPIKey: {BaseURL: connection.BaseURL, Reference: connection.APIKeyEnv},
			},
			APIKeyHeaders: []deepseekauth.DeepSeekAPIKeyHeader{"x-api-key"},
		})
		if err != nil {
			var authErr *deepseekauth.DeepSeekAuthError
			if errors.As(err, &authErr) && authErr.Code == deepseekauth.CodeInvalidCredential {
				return nil, llm.NewLlmError(authErr.Message, llm.InvalidCredentialCode, &llm.LlmErrorOptions{Cause: err})
			}
			return nil, err
		}
		if authorization == nil {
			return nil, nil
		}
		return &llmdeepseek.DeepSeekRequestAuth{Headers: authorization.Headers, Revoked: authorization.Revoked}, nil
	}
	missingCredential := func(connection *officialConnection, _ string) error {
		return llm.NewLlmError(fmt.Sprintf("llm-deepseek: no API key for provider route %q; store %s through the credentials"+
			" service (the web Models page writes it), or export %s in the launching environment", Provider, connection.APIKeyEnv, connection.APIKeyEnv),
			"MISSING_CREDENTIAL", nil)
	}
	listings, err := llmdeepseek.CreateModelListingCache(ctx, Name, Provider, llmdeepseek.ModelListingCacheHooks{
		Settings: func() (*llmdeepseek.ListingSettings, error) {
			connection, err := options()
			if err != nil {
				return nil, err
			}
			return connection.Listing, nil
		},
		Credential: func(signal context.Context, url string) (map[string]string, error) {
			connection, err := options()
			if err != nil {
				return nil, err
			}
			authorization, err := resolveAuth(signal, connection, url)
			if err != nil || authorization == nil {
				return nil, err
			}
			return authorization.Headers, nil
		},
		Load: listingLoader,
	})
	if err != nil {
		return err
	}
	var reportedMu sync.Mutex
	var reportedListing *llmdeepseek.ModelListing
	// connectionOf resolves the catalog, reporting each listing's hidden entries and dropped badges once.
	connectionOf := func(connection *ResolvedDeepSeekOptions, view *llmdeepseek.ListingView) (*officialConnection, error) {
		if view == nil {
			return &officialConnection{ResolvedDeepSeekOptions: connection, offered: connection.Models,
				refusals: map[string]llmdeepseek.CatalogRefusal{}, badges: map[string]llm.LlmModelBadge{}}, nil
		}
		var entries []llmdeepseek.ListingEntry
		if view.Listing != nil {
			entries = view.Listing.Entries
			if entries == nil {
				entries = []llmdeepseek.ListingEntry{}
			}
		}
		catalog, err := llmdeepseek.ResolveListedCatalog(llmdeepseek.ListedCatalogInput{
			Listing: entries, Supported: connection.Models, Overrides: map[string]llmdeepseek.ModelOverride{},
			RouteMaxTokens: connection.MaxTokens, ClientVersion: llm.AppIdentityDefault.Version,
		})
		if err != nil {
			return nil, err
		}
		reportedMu.Lock()
		if view.Listing != reportedListing {
			reportedListing = view.Listing
			for _, problem := range catalog.Problems {
				warnLine(logTag + " " + problem)
			}
		}
		reportedMu.Unlock()
		resolved := *connection
		resolved.Models = catalog.Resolution
		return &officialConnection{ResolvedDeepSeekOptions: &resolved, offered: catalog.Offered, refusals: catalog.Refusals, badges: catalog.Badges}, nil
	}
	if _, err := runtime.RegisterConfigurableProviders(ctx, []llm.LlmConfigurableProvider{
		{Provider: Provider, DisplayName: "DeepSeek API", SettingsNs: settingsNs, SettingsPath: []string{}},
	}); err != nil {
		return err
	}
	if err := llmdeepseek.RegisterDeepSeekProvider(ctx, Provider, llmdeepseek.ProviderHooks[*officialConnection]{
		ProviderName: "DeepSeek API",
		HTTPClient:   HTTPClient,
		Options: func() (*officialConnection, error) {
			connection, err := options()
			if err != nil {
				return nil, err
			}
			if connection.Listing == nil {
				return connectionOf(connection, nil)
			}
			view := listings.Current()
			return connectionOf(connection, &view)
		},
		Connect: func(signal context.Context) (*officialConnection, error) {
			connection, err := options()
			if err != nil {
				return nil, err
			}
			if connection.Listing == nil {
				return connectionOf(connection, nil)
			}
			view, err := listings.View(signal, *connection.Listing)
			if err != nil {
				if signal != nil && signal.Err() != nil {
					return nil, err
				}
				// The cache keeps the previous credential's listing when this lookup fails, so gate nothing;
				// resolveAuth reports the failure on the model request, after the turn records the prompt.
				return connectionOf(connection, nil)
			}
			return connectionOf(connection, &view)
		},
		ResolveAuth: func(signal context.Context, connection *officialConnection, endpoint string) (*llmdeepseek.DeepSeekRequestAuth, error) {
			return resolveAuth(signal, connection.ResolvedDeepSeekOptions, endpoint)
		},
		MissingCredential: missingCredential,
		Admit: func(connection *officialConnection, model string) error {
			if refusal, ok := connection.refusals[model]; ok {
				return llmdeepseek.RefuseListedModel(model, &refusal)
			}
			return nil
		},
		DiscoverModels: func(provider string) ([]llm.LlmModelInfo, error) {
			connection, err := options()
			if err != nil {
				return nil, err
			}
			if connection.Listing == nil {
				authorization, err := resolveAuth(context.Background(), connection, connection.BaseURL)
				if err != nil {
					return nil, err
				}
				if authorization == nil {
					return []llm.LlmModelInfo{}, nil
				}
				models := make([]llm.LlmModelInfo, 0, len(connection.Models))
				for _, model := range connection.Models {
					models = append(models, llmdeepseek.CatalogModelInfo(provider, model, nil))
				}
				return models, nil
			}
			view, err := listings.View(context.Background(), *connection.Listing)
			if err != nil {
				return nil, err
			}
			if !view.Authenticated {
				return []llm.LlmModelInfo{}, nil
			}
			official, err := connectionOf(connection, &view)
			if err != nil {
				return nil, err
			}
			models := make([]llm.LlmModelInfo, 0, len(official.offered))
			for _, model := range official.offered {
				var badge *llm.LlmModelBadge
				if value, ok := official.badges[model.ID]; ok {
					badge = &value
				}
				models = append(models, llmdeepseek.CatalogModelInfo(provider, model, badge))
			}
			return models, nil
		},
	}); err != nil {
		return err
	}
	// Starting or stopping to follow the listing discards it, so restoring the built-in
	// catalog after a customization reloads the listing on the next access.
	initial, _ := options()
	var followingMu sync.Mutex
	following := initial != nil && initial.Listing != nil
	_, err = ctx.On("loader/volatile-update", func([]cordis.Value) cordis.EventResult {
		// The transport's own listener reports a configuration the adapter rejects.
		connection, err := options()
		if err != nil {
			return cordis.Continue()
		}
		next := connection.Listing != nil
		followingMu.Lock()
		defer followingMu.Unlock()
		if next != following {
			listings.Invalidate()
		}
		following = next
		return cordis.Continue()
	})
	return err
}
