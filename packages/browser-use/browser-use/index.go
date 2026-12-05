// Port of DSH packages/browser-use/browser-use/src/index.ts.
//
// Exclusive named registration for the browser-use capability.

package browseruse

import (
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// ServiceName is the DSH service name.
const ServiceName = "browserUse"

// Key is the `browserUse` service key.
var Key = cordis.NewServiceKey[*BrowserUseRegistry](ServiceName)

// BrowserUseRegistry owns one optional provider registration in the shared
// browser-use service.
type BrowserUseRegistry struct {
	mu           sync.Mutex
	registration *BrowserUseProviderName
}

// Name implements the service's name.
func (*BrowserUseRegistry) Name() string { return ServiceName }

// ProviderName is the registered provider's name, including while its
// resources are closing; ok is false when no provider is registered.
func (r *BrowserUseRegistry) ProviderName() (BrowserUseProviderName, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.registration == nil {
		return "", false
	}
	return *r.registration, true
}

// Register reserves the sole provider slot until the contribution is disposed
// (or ctx's fiber unloads). A second registration fails even when it repeats
// the current name. Providers must stop their tools and await owned work
// before releasing this registration. ctx is the caller's context (DSH:
// the Service's caller-bound `this.ctx`).
func (r *BrowserUseRegistry) Register(ctx cordis.Context, name BrowserUseProviderName) (func(), error) {
	r.mu.Lock()
	if r.registration != nil {
		current := *r.registration
		r.mu.Unlock()
		return nil, fmt.Errorf("browser use provider \"%s\" is already registered", string(current))
	}
	r.mu.Unlock()
	disposer, err := ctx.EffectLabeled("browserUse.register()", func() cordis.Effect {
		r.mu.Lock()
		own := &name
		r.registration = own
		r.mu.Unlock()
		return cordis.Effect{func() {
			r.mu.Lock()
			if r.registration == own {
				r.registration = nil
			}
			r.mu.Unlock()
		}}
	})
	if err != nil {
		return nil, err
	}
	return disposer.Dispose, nil
}

// Plugin is the Loader row `@deepseek-ai/dsh-browser-use` (DSH default
// export BrowserUseRegistry).
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return PackageName }

// Activate provides `browserUse`.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(Key, &BrowserUseRegistry{})
	return err
}
