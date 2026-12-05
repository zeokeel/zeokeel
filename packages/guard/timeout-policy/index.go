// Port of DSH packages/guard/timeout-policy/src/index.ts.
//
// Cooperative tool-call timeout enforcer. A tool declares `timeoutMs` and
// promises to honor exec.Signal; this wrapper arms that deadline and maps its
// own expiry to TOOL_TIMEOUT without racing or abandoning the tool body.

package timeoutpolicy

import (
	"context"
	"strconv"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

// TOOL_TIMEOUT is the code owned by this plugin, used both as the internal
// deadline classification code and as the structured error code on the
// replacement tool result. Scoping timeout.TimeoutOf to it keeps a nested
// outer deadline (another `tools/execute` wrapper's timer that fired first)
// from being misread as this plugin's own timeout.
const TOOL_TIMEOUT = "TOOL_TIMEOUT"

// Name is the Cordis plugin name used by Loader diagnostics.
const Name = "timeout-policy"

// toolTimeoutResult is the structured result substituted when this plugin's
// deadline wins.
func toolTimeoutResult(timeoutMs float64) tools.ToolExecutionResult {
	message := "tool call timed out after " + strconv.FormatFloat(timeoutMs, 'f', -1, 64) + "ms"
	return tools.ToolExecutionResult{
		Content: []llm.ContentBlock{llm.TextBlock("Error: " + message)},
		IsError: true,
		Error:   &tools.ToolFailure{Message: message, Info: &tools.ToolErrorInfo{Name: "ToolTimeoutError", Code: TOOL_TIMEOUT}},
	}
}

// Apply registers the timeout wrapper. It reads the budget of the definition
// the call resolved, temporarily replaces exec.Signal, delegates, restores the
// upstream signal, and replaces the result only when this wrapper's own
// timer fired.
func Apply(ctx cordis.Context) error {
	_, err := tools.OnExecute(ctx, func(_ context.Context, exec *tools.ToolExecution, next func() (tools.ToolExecutionResult, error)) (tools.ToolExecutionResult, error) {
		// A tool that declares no budget: no deadline, delegate unchanged.
		if exec.Definition == nil || exec.Definition.TimeoutMs == 0 {
			return next()
		}
		timeoutMs := exec.Definition.TimeoutMs
		d, err := timeout.NewDeadline(exec.Signal, timeoutMs, TOOL_TIMEOUT)
		if err != nil {
			return tools.ToolExecutionResult{}, err
		}
		defer d.Dispose()
		// Swap the derived deadline onto exec for dispatch, then restore the
		// caller's own signal so post-execute listeners never see this
		// plugin's (possibly already-cancelled) timeout signal.
		upstream := exec.Signal
		exec.Signal = d.Signal
		defer func() { exec.Signal = upstream }()
		result, err := next()
		if err != nil {
			return result, err
		}
		// If OUR timer fired (scoped by code), the tool saw the cancellation
		// and reached quiescence; replace whatever it returned with the
		// structured TOOL_TIMEOUT the model sees.
		if timeout.TimeoutOf(d.Signal, TOOL_TIMEOUT) != nil {
			return toolTimeoutResult(timeoutMs), nil
		}
		return result, nil
	})
	return err
}

// Plugin is the `timeout-policy` Cordis plugin (inject `tools`).
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject is DSH `export const inject = ['tools']`.
func (*Plugin) Inject() []string { return []string{tools.ServiceName} }

// Activate implements cordis.Plugin (DSH `apply`).
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error { return Apply(ctx) }
