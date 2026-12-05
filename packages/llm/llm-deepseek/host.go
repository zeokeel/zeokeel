// Port of DSH packages/llm/llm-deepseek/src/host.ts.
//
// Shared Host wiring for the DeepSeek protocol adapter.

package llmdeepseek

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/fs/fs"
	anonymoususerid "github.com/zeokeel/zeokeel/packages/identity/anonymous-user-id"
	ext "github.com/zeokeel/zeokeel/packages/llm/deepseek-llm-api-extensions"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/settings/settings"
)

// ModelListingCacheHooks are the host-supplied dependencies of
// CreateModelListingCache; Load defaults to RequestModelListing.
type ModelListingCacheHooks struct {
	Settings   func() (*ListingSettings, error)
	Credential func(ctx context.Context, url string) (map[string]string, error)
	Load       ListingLoader
}

// listingStderr is where listing diagnostics go (ACP reserves stdout).
var listingStderr = func(line string) { fmt.Fprintln(os.Stderr, line) }

// CreateModelListingCache owns a route's listing refreshes, stderr
// diagnostics, and catalog-change notifications; the cache is disposed with
// the provider after its active work settles.
func CreateModelListingCache(ctx cordis.Context, owner, provider string, hooks ModelListingCacheHooks) (*ModelListingCache, error) {
	tag := "[" + owner + "]"
	load := hooks.Load
	if load == nil {
		load = RequestModelListing
	}
	cache := NewModelListingCache(ListingCacheDependencies{
		Settings:   hooks.Settings,
		Credential: hooks.Credential,
		Load:       load,
		Now:        func() float64 { return float64(time.Now().UnixMilli()) },
		Info:       func(message string) { listingStderr(tag + " " + message) },
		Warn:       func(message string) { listingStderr(tag + " " + message) },
		Changed:    func() { ctx.Emit(llm.EventModelsUpdated, provider) },
	})
	if _, err := ctx.EffectLabeled(owner+": model listing", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(cache.Dispose)}
	}); err != nil {
		return nil, err
	}
	return cache, nil
}

// ProviderHooks are the provider-owned discovery, credential, and
// configuration callbacks of RegisterDeepSeekProvider.
type ProviderHooks[C Connection] struct {
	Options           func() (C, error)
	ResolveAuth       func(signal context.Context, connection C, endpoint string) (*DeepSeekRequestAuth, error)
	MissingCredential func(connection C, provider string) error
	ProviderName      string
	DiscoverModels    func(provider string) ([]llm.LlmModelInfo, error)
	Connect           func(signal context.Context) (C, error)
	Admit             func(connection C, model string) error
	// HTTPClient is the Messages transport (Go-only test seam; nil = default).
	HTTPClient HTTPDoer
}

// onceSet records first occurrences of keys.
type onceSet struct {
	mu   sync.Mutex
	seen map[string]bool
}

func (s *onceSet) first(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seen == nil {
		s.seen = map[string]bool{}
	}
	if s.seen[key] {
		return false
	}
	s.seen[key] = true
	return true
}

// RegisterDeepSeekProvider registers one provider with request-local
// transport services and live retry policy. ctx must have the `llm` service.
func RegisterDeepSeekProvider[C Connection](ctx cordis.Context, provider string, hooks ProviderHooks[C]) error {
	if err := settings.ConfigurePresentation(ctx, settings.Presentation{Auto: settings.Bool(false)}); err != nil {
		return err
	}
	runtime, ok := cordis.Get(ctx, llm.Key)
	if !ok || runtime == nil {
		return fmt.Errorf("llm-deepseek: the llm service is unavailable")
	}
	var userIDOnce sync.Once
	var userID string
	// These conditions repeat on every request of a route; log each first occurrence only.
	var degradedReplays, omittedRoutes, unacceptedRoutes onceSet
	logger := ctx.Logger()
	adapter := NewDeepSeekAdapter(DeepSeekAdapterOptions[C]{
		Options:           hooks.Options,
		ResolveAuth:       hooks.ResolveAuth,
		MissingCredential: hooks.MissingCredential,
		ProviderName:      hooks.ProviderName,
		DiscoverModels:    hooks.DiscoverModels,
		Connect:           hooks.Connect,
		Admit:             hooks.Admit,
		HTTPClient:        hooks.HTTPClient,
		ResolveUserID: func() string {
			userIDOnce.Do(func() { userID = string(anonymoususerid.GetOrCreateAnonymousUserID(anonymoususerid.Options{})) })
			return userID
		},
		OnReplayDegrade: func(detail ReplayDegrade) {
			if !degradedReplays.first(detail.Provider + "/" + detail.Model + "\x00" + detail.Reason) {
				return
			}
			logger.Warn(fmt.Sprintf("llm-deepseek: unusable Messages replay state on assistant history for route %q; sending provider-neutral content (%s)",
				detail.Provider+"/"+detail.Model, detail.Reason), nil)
		},
		OnExtensionsOmitted: func(detail ExtensionsOmitted) {
			route := detail.Provider + "/" + detail.Model
			if !omittedRoutes.first(route) {
				return
			}
			logger.Warn(fmt.Sprintf("llm-deepseek: sending route %q without request extension fields %s because they failed to serialize: %v",
				route, strings.Join(detail.Fields, ", "), detail.Error), nil)
		},
		OnExtensionsUnaccepted: func(detail ExtensionsUnaccepted) {
			route := detail.Provider + "/" + detail.Model
			if !unacceptedRoutes.first(route) {
				return
			}
			logger.Warn(fmt.Sprintf("llm-deepseek: route %q request extension acceptance failed; contributors resend on a later request: %v", route, detail.Error), nil)
		},
		ResolveAttachments: func() attachment.AttachmentStore {
			store, _ := cordis.Get(ctx, attachment.Key)
			return store
		},
		ResolveImageAccess: func(attachments attachment.AttachmentStore, ref llm.ImageAttachmentRef) *llm.ImageAttachmentAccess {
			paths, ok := attachments.(llm.AttachmentHostPaths)
			if !ok {
				return nil
			}
			access, err := llm.ResolveImageAttachmentAccess(paths, func(hostPath string) (string, bool) {
				system, ok := cordis.Get(ctx, fs.Key)
				if !ok || system == nil {
					return "", false
				}
				return system.ProcessPathFromHostPath(hostPath)
			}, ref)
			if err != nil {
				return nil
			}
			return access
		},
		PrepareExtensions: func(request ext.DeepSeekLlmApiExtensionRequest) (*ext.PreparedDeepSeekLlmApiExtensions, error) {
			if registry, ok := cordis.Get(ctx, ext.Key); ok && registry != nil {
				return registry.Prepare(request)
			}
			return &ext.PreparedDeepSeekLlmApiExtensions{Fields: map[string]any{}}, nil
		},
		ResolveHeaders: func(request ext.DeepSeekLlmApiHeaderRequest) map[string]string {
			if registry, ok := cordis.Get(ctx, ext.Key); ok && registry != nil {
				return registry.Headers(request)
			}
			return map[string]string{}
		},
	})
	registration, err := runtime.RegisterAdapter(ctx, []string{provider}, adapter)
	if err != nil {
		return err
	}
	connection, err := hooks.Options()
	if err != nil {
		return err
	}
	var policyMu sync.Mutex
	registeredPolicy := connection.DeepSeek().RetryPolicy
	_, err = ctx.On("loader/volatile-update", func([]cordis.Value) cordis.EventResult {
		next, err := hooks.Options()
		if err != nil {
			logger.Warn(err.Error(), nil)
			return cordis.Continue()
		}
		policy := next.DeepSeek().RetryPolicy
		policyMu.Lock()
		defer policyMu.Unlock()
		if reflect.DeepEqual(policy, registeredPolicy) {
			return cordis.Continue()
		}
		if err := registration.Replace([]string{provider}); err != nil {
			logger.Warn(err.Error(), nil)
			return cordis.Continue()
		}
		registeredPolicy = policy
		return cordis.Continue()
	})
	return err
}
