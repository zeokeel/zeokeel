// Port of DSH packages/computer-use/computer-use/src/index.ts.
//
// Exclusive named registration for the computer-use capability.

package computeruse

import (
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// ServiceName is the DSH service name.
const ServiceName = "computerUse"

// Key is the `computerUse` service key.
var Key = cordis.NewServiceKey[*ComputerUseRegistry](ServiceName)

// ComputerUseRegistry owns one optional provider registration in the shared
// computer-use service.
type ComputerUseRegistry struct {
	mu           sync.Mutex
	registration *ComputerUseProviderName
}

// Name implements the service's name.
func (*ComputerUseRegistry) Name() string { return ServiceName }

// ProviderName is the registered provider's name, including while its
// resources are closing; ok is false when no provider is registered.
func (r *ComputerUseRegistry) ProviderName() (ComputerUseProviderName, bool) {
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
func (r *ComputerUseRegistry) Register(ctx cordis.Context, name ComputerUseProviderName) (func(), error) {
	r.mu.Lock()
	if r.registration != nil {
		current := *r.registration
		r.mu.Unlock()
		return nil, fmt.Errorf("computer use provider \"%s\" is already registered", string(current))
	}
	r.mu.Unlock()
	disposer, err := ctx.EffectLabeled("computerUse.register()", func() cordis.Effect {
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

// Plugin is the Loader row `@deepseek-ai/dsh-computer-use` (DSH default
// export ComputerUseRegistry).
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return PackageName }

// Activate provides `computerUse`.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(Key, &ComputerUseRegistry{})
	return err
}
