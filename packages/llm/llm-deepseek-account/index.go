// Port of DSH packages/llm/llm-deepseek-account/src/index.ts.
//
// Account-token authentication, the account model listing, and version
// gating for the DeepSeek account route.

package llmdeepseekaccount

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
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
const Name = "llm-deepseek-account"

// Provider is the route this plugin owns.
const Provider = "deepseek-account"

// logTag is the console tag of listing diagnostics; product profiles mount
// no console exporter for the logger.
const logTag = "[" + Name + "]"

// HTTPClient is the Messages/listing transport seam for tests (nil = default).
var HTTPClient llmdeepseek.HTTPDoer

// listingLoader overrides the `/models` request (tests; nil = the request).
var listingLoader llmdeepseek.ListingLoader

// warnLine writes one console.warn line.
var warnLine = func(line string) { fmt.Fprintln(os.Stderr, line) }

// accountConnection is the connection facts of one account operation:
// protocol settings plus the catalog resolved with them.
type accountConnection struct {
	llmdeepseek.ResolvedDeepSeekOptions
	catalog llmdeepseek.ListedCatalog
}

// Plugin is the `llm-deepseek-account` Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return PackageName }

// Inject implements cordis.Plugin (DSH `inject`).
func (Plugin) Inject() []string { return []string{llm.ServiceName, deepseekauth.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate implements cordis.Plugin (DSH `apply`). The kernel validates
// value against ConfigSchema before activation, so it already carries the
// volatile cells PlainAccountOptions reads.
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
	environment := launchenvironment.LaunchEnvironmentOf(ctx)
	settings := func() (*ResolvedAccountOptions, error) {
		return ResolveAccountOptions(PlainAccountOptions(config), environment)
	}
	if _, err := settings(); err != nil {
		return err
	}
	auth, ok := cordis.Get(ctx, deepseekauth.Key)
	if !ok || auth == nil {
		return errors.New(Name + ": the deepseekAuth service is unavailable")
	}
	runtime, ok := cordis.Get(ctx, llm.Key)
	if !ok || runtime == nil {
		return errors.New(Name + ": the llm service is unavailable")
	}
	// Every other DeepSeek consumer billed by the account sends the sign-in to this route's deployment.
	if _, err := auth.Connect(ctx, deepseekauth.KindAccount, Provider, func() (deepseekauth.DeepSeekAuthConnection, error) {
		resolved, err := settings()
		if err != nil {
			return deepseekauth.DeepSeekAuthConnection{}, err
		}
		return deepseekauth.DeepSeekAuthConnection{BaseURL: resolved.Protocol.BaseURL}, nil
	}); err != nil {
		return err
	}
	supportedOptions, err := llmdeepseek.ResolveAdapterOptions(llmdeepseek.Options{}, nil)
	if err != nil {
		return err
	}
	supported := supportedOptions.Models
	// requestCredential is the account sign-in deepseekAuth releases for one
	// destination under the deployment at baseURL; nil without an allowed
	// signed-in account or without the account service.
	requestCredential := func(signal context.Context, baseURL, endpoint string) (*deepseekauth.DeepSeekAuthorization, error) {
		if signal == nil {
			signal = context.Background()
		}
		return auth.Authorize(signal, deepseekauth.DeepSeekAuthRequest{
			Consumer: Name, Accepts: []deepseekauth.DeepSeekAuthKind{deepseekauth.KindAccount}, Billing: deepseekauth.KindAccount,
			Destination: deepseekauth.DeepSeekAuthDestination{URL: endpoint},
			Connections: map[deepseekauth.DeepSeekAuthKind]deepseekauth.DeepSeekAuthConnection{deepseekauth.KindAccount: {BaseURL: baseURL}},
		})
	}
	// signedOutMidRequest is the failure of a request whose account signed out
	// before it finished: the code a request made after the sign-out fails with.
	signedOutMidRequest := func(cause error) error {
		return llm.NewLlmError("The DeepSeek account signed out before this request finished. Sign in to DeepSeek to use the account provider.",
			"ACCOUNT_SIGN_IN_REQUIRED", &llm.LlmErrorOptions{Cause: cause})
	}
	resolveAuth := func(signal context.Context, connection *llmdeepseek.ResolvedDeepSeekOptions, endpoint string) (*llmdeepseek.DeepSeekRequestAuth, error) {
		credential, err := requestCredential(signal, connection.BaseURL, endpoint)
		if err != nil || credential == nil {
			return nil, err
		}
		revoked := func() bool { return credential.Revoked != nil && credential.Revoked.Err() != nil }
		return &llmdeepseek.DeepSeekRequestAuth{
			Headers: credential.Headers,
			Revoked: credential.Revoked,
			OnRequestError: func(failure error) (mapped error, failed error) {
				// A request can outlive this plugin and the sign-out listener it mounts. Once the credential it carried is
				// signed out, by the user or by the rejection below, the request ends this route's tasks itself.
				defer func() {
					if revoked() {
						CancelAccountTasks(ctx, Provider)
					}
				}()
				// A sign-out ends the requests that carry its token, so it is the failure of any request that fails after it.
				if revoked() {
					return signedOutMidRequest(failure), nil
				}
				classified, ok := failure.(*llm.LlmError)
				if !ok {
					return failure, nil
				}
				if classified.Failure.Code == llm.QuotaExceededCode {
					return relabeled(classified, llm.AccountQuotaExceededCode), nil
				}
				if classified.Failure.Status == nil || *classified.Failure.Status != 401 {
					return failure, nil
				}
				rejected := relabeled(classified, "ACCOUNT_TOKEN_INVALID")
				if credential.Reject != nil {
					credential.Reject()
				}
				return rejected, nil
			},
		}, nil
	}
	missingCredential := func(*accountConnection, string) error {
		return llm.NewLlmError("Sign in to DeepSeek to use the account provider. The request destination must allow account authentication.",
			"ACCOUNT_SIGN_IN_REQUIRED", nil)
	}
	catalog, err := llmdeepseek.CreateModelListingCache(ctx, Name, Provider, llmdeepseek.ModelListingCacheHooks{
		Settings: func() (*llmdeepseek.ListingSettings, error) {
			resolved, err := settings()
			if err != nil {
				return nil, err
			}
			return &resolved.Catalog, nil
		},
		Credential: func(signal context.Context, url string) (map[string]string, error) {
			resolved, err := settings()
			if err != nil {
				return nil, err
			}
			credential, err := requestCredential(signal, resolved.Protocol.BaseURL, url)
			if err != nil || credential == nil {
				return nil, err
			}
			return credential.Headers, nil
		},
		Load: listingLoader,
	})
	if err != nil {
		return err
	}
	var loggedMu sync.Mutex
	var loggedListing *llmdeepseek.ModelListing
	// connectionOf resolves the catalog, reporting each listing's hidden
	// entries and dropped badges once.
	connectionOf := func(view llmdeepseek.ListingView) (*accountConnection, error) {
		resolved, err := settings()
		if err != nil {
			return nil, err
		}
		var entries []llmdeepseek.ListingEntry
		if view.Listing != nil {
			entries = view.Listing.Entries
			if entries == nil {
				entries = []llmdeepseek.ListingEntry{}
			}
		}
		result, err := llmdeepseek.ResolveListedCatalog(llmdeepseek.ListedCatalogInput{
			Listing: entries, Supported: supported, Overrides: resolved.ModelOverrides,
			RouteMaxTokens: resolved.Protocol.MaxTokens, ClientVersion: llm.AppIdentityDefault.Version,
		})
		if err != nil {
			return nil, err
		}
		loggedMu.Lock()
		if view.Listing != loggedListing {
			loggedListing = view.Listing
			for _, problem := range result.Problems {
				warnLine(logTag + " " + problem)
			}
		}
		loggedMu.Unlock()
		connection := &accountConnection{ResolvedDeepSeekOptions: *resolved.Protocol, catalog: result}
		connection.Models = result.Resolution
		return connection, nil
	}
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
	entry := llm.LlmConfigurableProvider{Provider: Provider, DisplayName: "DeepSeek Account", SettingsNs: settingsNs, SettingsPath: []string{}}
	directory, err := runtime.RegisterConfigurableProviders(ctx, []llm.LlmConfigurableProvider{entry})
	if err != nil {
		return err
	}
	var reportedMu sync.Mutex
	reportedError := ""
	// discovered publishes override diagnostics on the provider directory.
	discovered := func(view llmdeepseek.ListingView) (*accountConnection, error) {
		connection, err := connectionOf(view)
		if err != nil {
			return nil, err
		}
		message := strings.Join(connection.catalog.OverrideErrors, "; ")
		reportedMu.Lock()
		defer reportedMu.Unlock()
		if message != reportedError {
			reportedError = message
			next := entry
			next.Error = message
			if err := directory.Replace([]llm.LlmConfigurableProvider{next}); err != nil {
				return nil, err
			}
		}
		return connection, nil
	}
	if err := llmdeepseek.RegisterDeepSeekProvider(ctx, Provider, llmdeepseek.ProviderHooks[*accountConnection]{
		ProviderName: "DeepSeek Account",
		HTTPClient:   HTTPClient,
		Options:      func() (*accountConnection, error) { return connectionOf(catalog.Current()) },
		Connect: func(signal context.Context) (*accountConnection, error) {
			resolved, err := settings()
			if err != nil {
				return nil, err
			}
			view, err := catalog.View(signal, resolved.Catalog)
			if err != nil {
				return nil, err
			}
			return connectionOf(view)
		},
		ResolveAuth: func(signal context.Context, connection *accountConnection, endpoint string) (*llmdeepseek.DeepSeekRequestAuth, error) {
			return resolveAuth(signal, &connection.ResolvedDeepSeekOptions, endpoint)
		},
		MissingCredential: missingCredential,
		Admit: func(connection *accountConnection, model string) error {
			if refusal, ok := connection.catalog.Refusals[model]; ok {
				return llmdeepseek.RefuseListedModel(model, &refusal)
			}
			return nil
		},
		DiscoverModels: func(provider string) ([]llm.LlmModelInfo, error) {
			resolved, err := settings()
			if err != nil {
				return nil, err
			}
			view, err := catalog.View(context.Background(), resolved.Catalog)
			if err != nil {
				return nil, err
			}
			if !view.Authenticated {
				return []llm.LlmModelInfo{}, nil
			}
			connection, err := discovered(view)
			if err != nil {
				return nil, err
			}
			models := make([]llm.LlmModelInfo, 0, len(connection.catalog.Offered))
			for _, model := range connection.catalog.Offered {
				var badge *llm.LlmModelBadge
				if value, ok := connection.catalog.Badges[model.ID]; ok {
					badge = &value
				}
				models = append(models, llmdeepseek.CatalogModelInfo(provider, model, badge))
			}
			return models, nil
		},
	}); err != nil {
		return err
	}
	return InstallAccountTaskCancellation(ctx, Provider)
}

// relabeled is `new LlmError(error.message, code, { ...error.failure, cause: error })`.
func relabeled(source *llm.LlmError, code string) *llm.LlmError {
	failure := source.Failure
	failure.Code = code
	return llm.LlmErrorFromFailure(failure, source)
}
