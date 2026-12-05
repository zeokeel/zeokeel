// Port of DSH packages/experimental/computer-use-cua-driver-native/src/index.ts:
// computer use through the in-process Cua Driver runtime and its own tools.
//
// Go translation notes (also in PARITY.md):
//   - The native npm SDK is replaced by the platform `Backend` in backend.go;
//     the catalog the SDK used to enumerate lives in tool_catalog.go.
//   - DSH's `lifetime` AbortController is a `context.Context` with a cause. The
//     tool-call wrapper fuses it with the caller's signal so unloading interrupts
//     calls and image admission, and restores the caller's signal afterwards.
//   - DSH's generator effect (reservation → native teardown → child fiber) is the
//     kernel's reverse-order effect stack: the abort effect is registered last so
//     it fires first, tools and the prompt section unregister next, then the
//     native runtime shuts down, and only then is computer use released.

package computerusecuadrivernative

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/computer-use/computer-use"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/mcp/mcp-client"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin identity for the native Cua Driver provider.
const Name = "experimental-computer-use-cua-driver-native"

// Inject lists the services required before the native runtime can publish
// tools (DSH `inject`).
var Inject = []string{computeruse.ServiceName, tools.ServiceName, systemprompt.ServiceName}

// ProviderName is the computer-use registration this provider occupies.
const ProviderName = "cua-driver-native"

// GuidanceSection is the system-prompt section name.
const GuidanceSection = "computer-use:cua-driver-native"

// GuidanceRetirement is the retirement notice DSH sends when the section is
// removed.
const GuidanceRetirement = "The instructions for computer-use:cua-driver-native no longer apply."

// Guidance is DSH's fixed computer-use guidance (verbatim).
const Guidance = `Cua Driver native computer-use tools operate the host desktop. Discover the exact app and window, then get a fresh window snapshot before acting. Use element_token from that snapshot, or coordinates from its screenshot. A new snapshot of that window invalidates its earlier element tokens. Select either target or the legacy pid/window_id fields; do not combine them.

Prefer background delivery. A refusal does not authorize a foreground retry. Verify the requested outcome from fresh state after an action; a delivered click alone does not prove the outcome. After cancellation, inspect current state before retrying because completed input is not rolled back. Other sessions and applications may change the same desktop.

On macOS, cursor-overlay operations may return facility_unavailable even when screenshots and input work.`

// toolNamePattern is DeepSeek's function-name alphabet and maximum length
// (protocol constants shared with DSH).
var toolNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// teardownLimit bounds the silent wait during unload (PORTING §7.1 rule 10).
const teardownLimit = 2 * time.Minute

// marshalResult encodes one tool result. The driver's raw result is JSON for
// every real backend; the variable is the seam that proves DSH's
// CUA_DRIVER_INVALID_RESULT classification (DSH parses the SDK's raw JSON
// string, which the SDK could always corrupt).
var marshalResult = json.Marshal

// ConfigSchema is DSH's empty configuration (the runtime uses the platform
// defaults).
var ConfigSchema = schemastery.Object()

// Plugin is the Loader row
// `@deepseek-ai/dsh-experimental-computer-use-cua-driver-native`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.PluginInjector.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate owns one native runtime and exposes its catalog through the MCP
// result adapter. Startup failures roll back every registration. Unload aborts
// calls and image admission, awaits settlement, shuts the runtime down, and
// then releases computer use.
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	registry, ok := cordis.Get(ctx, computeruse.Key)
	if !ok {
		return fmt.Errorf("%s: the computerUse service is unavailable", Name)
	}
	if _, err := registry.Register(ctx, computeruse.NewComputerUseProviderName(ProviderName)); err != nil {
		return err
	}
	backend, err := newBackend()
	if err != nil {
		return err
	}
	runtime := newRuntime(ctx, backend)
	if _, err := ctx.EffectAsyncLabeled(Name+".runtime", func() cordis.AsyncEffect {
		return cordis.AsyncEffect{func(c context.Context) error { return runtime.teardown(c) }}
	}); err != nil {
		return err
	}
	if err := runtime.mount(); err != nil {
		return err
	}
	// Registered last so it runs first at unload: in-flight calls see the
	// lifetime abort before their definitions disappear (DSH aborts at
	// disposal announcement).
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{runtime.abortRuntime}
	}); err != nil {
		return err
	}
	return nil
}

// runtime is one native driver, its lifetime, and the work in flight.
type runtime struct {
	ctx     cordis.Context
	backend Backend
	driver  *driver

	signal context.Context
	abort  context.CancelCauseFunc

	pending sync.WaitGroup

	mu     sync.Mutex
	closed bool
}

// newRuntime builds the runtime and its lifetime.
func newRuntime(ctx cordis.Context, backend Backend) *runtime {
	runtime := &runtime{ctx: ctx, backend: backend, driver: newDriver(backend)}
	runtime.signal, runtime.abort = context.WithCancelCause(context.Background())
	return runtime
}

// abortRuntime cancels every owned operation (idempotent).
func (r *runtime) abortRuntime() {
	r.mu.Lock()
	alreadyClosed := r.closed
	r.closed = true
	r.mu.Unlock()
	if !alreadyClosed {
		r.abort(fmt.Errorf("cua-driver-native: the provider unloaded"))
	}
}

// teardown aborts owned work, awaits settlement, and shuts the backend down.
func (r *runtime) teardown(_ context.Context) error {
	r.abortRuntime()
	waitCtx, cancel := context.WithTimeout(context.Background(), teardownLimit)
	defer cancel()
	settled := make(chan struct{})
	go func() {
		r.pending.Wait()
		close(settled)
	}()
	select {
	case <-settled:
	case <-waitCtx.Done():
		return fmt.Errorf("%s: own operations did not settle before native shutdown", Name)
	}
	return r.backend.Shutdown(waitCtx)
}

// mount publishes the catalog as model tools, fuses cancellation for their
// executions, and contributes the provider guidance.
func (r *runtime) mount() error {
	toolsService, ok := cordis.Get(r.ctx, tools.Key)
	if !ok {
		return fmt.Errorf("%s: the tools service is unavailable", Name)
	}
	prompt, ok := cordis.Get(r.ctx, systemprompt.Key)
	if !ok {
		return fmt.Errorf("%s: the systemPrompt service is unavailable", Name)
	}
	if err := validateCatalog(Catalog); err != nil {
		return err
	}
	names := map[string]bool{}
	for _, tool := range Catalog {
		name := publicName(tool.Name)
		names[name] = true
		definition, err := mcpclient.CreateMcpToolDefinition(r.signal, r.ctx, mcpclient.McpToolDefinitionOptions{
			Name:         name,
			RawName:      tool.Name,
			Description:  tool.Description,
			InputSchema:  tool.InputSchema,
			OutputSchema: tool.OutputSchema,
			Call:         r.call(tool.Name),
		})
		if err != nil {
			return err
		}
		if _, err := toolsService.Register(r.ctx, definition); err != nil {
			return err
		}
	}
	if _, err := tools.OnExecute(r.ctx, func(_ context.Context, exec *tools.ToolExecution, next func() (tools.ToolExecutionResult, error)) (tools.ToolExecutionResult, error) {
		if !names[exec.Name] {
			return next()
		}
		upstream := exec.Signal
		fused, cancel := fuseSignals(upstream, r.signal)
		defer cancel()
		exec.Signal = fused
		defer func() { exec.Signal = upstream }()
		r.pending.Add(1)
		defer r.pending.Done()
		return next()
	}); err != nil {
		return err
	}
	retirement := GuidanceRetirement
	_, err := prompt.Section(r.ctx, systemprompt.PromptSection{
		Name:       GuidanceSection,
		Order:      prompt.GetSectionOrder("TOOL_COMPUTER_USE"),
		Text:       Guidance,
		Retirement: &retirement,
	})
	return err
}

// call adapts one driver call to the MCP result seam: cancellation wins over a
// driver failure, a driver failure keeps its class, and a result that cannot be
// encoded is CUA_DRIVER_INVALID_RESULT.
func (r *runtime) call(rawName string) func(ctx context.Context, args json.RawMessage, exec *tools.ToolExecution) (json.RawMessage, error) {
	return func(ctx context.Context, args json.RawMessage, _ *tools.ToolExecution) (json.RawMessage, error) {
		if cause := context.Cause(ctx); cause != nil {
			return nil, cause
		}
		result, err := r.driver.call(ctx, rawName, args)
		if err != nil {
			if cause := context.Cause(ctx); cause != nil {
				return nil, cause
			}
			return nil, err
		}
		if cause := context.Cause(ctx); cause != nil {
			return nil, cause
		}
		encoded, err := marshalResult(result)
		if err != nil {
			return nil, NewCuaDriverError(fmt.Sprintf("Cua Driver tool %q returned a result that is not JSON", rawName), CodeDriverInvalidResult, err)
		}
		return encoded, nil
	}
}

// fuseSignals is `AbortSignal.any([upstream, lifetime])`: the derived context is
// done when either parent is, while the cause is read from the parents (Go
// closes a derived Done asynchronously).
func fuseSignals(upstream, lifetime context.Context) (context.Context, func()) {
	combined, cancel := context.WithCancelCause(context.Background())
	if upstream == nil {
		upstream = context.Background()
	}
	stopUpstream := context.AfterFunc(upstream, func() { cancel(context.Cause(upstream)) })
	stopLifetime := context.AfterFunc(lifetime, func() { cancel(causeOf(lifetime)) })
	return combined, func() {
		stopUpstream()
		stopLifetime()
		cancel(context.Canceled)
	}
}

// causeOf reads a parent's cancellation cause, defaulting to context.Canceled.
func causeOf(ctx context.Context) error {
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	return context.Canceled
}

// IsCancellation reports whether err is an explicit context cancellation.
func IsCancellation(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}
