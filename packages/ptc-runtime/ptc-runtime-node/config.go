// Port of DSH packages/ptc-runtime/ptc-runtime-node/src/config.ts.
//
// Execution mode and resource limits for the Node PTC provider.

package ptcruntimenode

import (
	"errors"
	"fmt"
	"math"

	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Execution modes (DSH `Config.executionMode`).
const (
	ExecutionPerCall            = "per-call"
	ExecutionPersistentInMemory = "persistent-in-memory"
	ExecutionVMScript           = "vm-script"
)

// Config holds deployment-varying runtime bounds and launch choices (DSH
// `Config`). Numeric fields are DSH numbers.
type Config struct {
	// Launch is the worker invocation in the subprocess world; nil selects
	// the local carrier (the user's `node` on PATH running the embedded
	// bootstrap).
	Launch *LaunchConfig `json:"launch,omitempty"`
	// ExecutionMode is persistent-in-memory (the default, a REPL retained
	// per owner), per-call (fresh async function bodies) or vm-script (VM
	// contexts).
	ExecutionMode string `json:"executionMode"`
	// ScriptPersistence retains a Script process and context per stateOwner;
	// only supported with executionMode vm-script.
	ScriptPersistence bool `json:"scriptPersistence"`
	// ReplScoped runs persistent-in-memory programs as scoped REPL
	// statements; nil resolves through ResolveReplScoped.
	ReplScoped *bool `json:"replScoped,omitempty"`
	// TimeoutMs is the default elapsed deadline, including nested tool and approval waits.
	TimeoutMs float64 `json:"timeoutMs"`
	// MaxTimeoutMs is the maximum numeric elapsed budget accepted by Resolve.
	MaxTimeoutMs float64 `json:"maxTimeoutMs"`
	// MaxOutputBytes is the combined serialized output and completion or
	// diagnostic cap; terminal data takes priority over captured output.
	MaxOutputBytes float64 `json:"maxOutputBytes"`
	// MaxOldGenerationSizeMb is the V8 old-generation heap limit in MiB.
	MaxOldGenerationSizeMb float64 `json:"maxOldGenerationSizeMb"`
	// MaxMessageBytes is the maximum control message, outstanding
	// binding-argument and queued control-output bytes.
	MaxMessageBytes float64 `json:"maxMessageBytes"`
	// MaxPendingCalls is the maximum simultaneous host binding calls accepted from a program.
	MaxPendingCalls float64 `json:"maxPendingCalls"`
	// StopGraceMs is the time to wait for cooperative stop acknowledgment
	// before terminating the process.
	StopGraceMs float64 `json:"stopGraceMs"`
	// GraceMs is the managed process termination and output-drain grace.
	GraceMs float64 `json:"graceMs"`
}

// ResolvedConfig is the configuration after Loader defaults and executable
// selection (DSH `Required<Config>`).
type ResolvedConfig struct {
	Config
	// Scoped is the resolved scoped REPL setting (DSH `replScoped` after
	// ResolveReplScoped).
	Scoped bool
	// ResolvedLaunch is the selected worker invocation.
	ResolvedLaunch LaunchConfig
	// DefaultLaunch is true when Launch was omitted (the local carrier,
	// resolved against the user's `node` at run time).
	DefaultLaunch bool
}

// NodeConfig is DSH `NodeConfig`: the Loader defaults for the Node PTC provider.
var NodeConfig = schemastery.Object(
	schemastery.Field("executionMode", schemastery.Union(schemastery.Const("per-call"), schemastery.Const("persistent-in-memory"), schemastery.Const("vm-script")).Default("persistent-in-memory")),
	schemastery.Field("scriptPersistence", schemastery.Boolean().Default(false)),
	schemastery.Field("replScoped", schemastery.Boolean()),
	schemastery.Field("timeoutMs", schemastery.Number().Default(120_000)),
	schemastery.Field("maxTimeoutMs", schemastery.Number().Default(600_000)),
	schemastery.Field("maxOutputBytes", schemastery.Number().Default(67_108_864)),
	schemastery.Field("maxOldGenerationSizeMb", schemastery.Number().Default(512)),
	schemastery.Field("maxMessageBytes", schemastery.Number().Default(134_217_728)),
	schemastery.Field("maxPendingCalls", schemastery.Number().Default(128)),
	schemastery.Field("stopGraceMs", schemastery.Number().Default(3_000)),
	schemastery.Field("graceMs", schemastery.Number().Default(3_000)),
	schemastery.Field("launch", schemastery.Union(
		schemastery.Object(
			schemastery.Field("kind", schemastery.Const("node-script").Required()),
			schemastery.Field("executable", schemastery.String().Required()),
			schemastery.Field("bootstrapPath", schemastery.String()),
		),
		schemastery.Object(
			schemastery.Field("kind", schemastery.Const("embedded").Required()),
			schemastery.Field("executable", schemastery.String().Required()),
		),
	)),
)

// ResolveReplScoped selects the scoped REPL setting for the configured
// execution mode: the explicit setting; when omitted, the setting that
// ResolvePersistentExecution writes for function bodies with
// persistent-in-memory, and false in other modes.
func ResolveReplScoped(config Config) bool {
	if config.ReplScoped != nil {
		return *config.ReplScoped
	}
	return config.ExecutionMode == ExecutionPersistentInMemory && ResolvePersistentExecution(FormatFunctionBody).ReplScoped
}

// ValidateConfig validates resolved Node limits and paths.
func ValidateConfig(config *ResolvedConfig) error {
	if config.ScriptPersistence && config.ExecutionMode != ExecutionVMScript {
		return errors.New("ptc-runtime-node: scriptPersistence requires executionMode: vm-script")
	}
	if config.Scoped && config.ExecutionMode != ExecutionPersistentInMemory {
		return errors.New("ptc-runtime-node: replScoped requires executionMode: persistent-in-memory")
	}
	// DSH iterates Object.entries of the defaulted config in schema order.
	numbers := []struct {
		key   string
		value float64
	}{
		{"timeoutMs", config.TimeoutMs}, {"maxTimeoutMs", config.MaxTimeoutMs}, {"maxOutputBytes", config.MaxOutputBytes},
		{"maxOldGenerationSizeMb", config.MaxOldGenerationSizeMb}, {"maxMessageBytes", config.MaxMessageBytes},
		{"maxPendingCalls", config.MaxPendingCalls}, {"stopGraceMs", config.StopGraceMs}, {"graceMs", config.GraceMs},
	}
	for _, entry := range numbers {
		if math.IsNaN(entry.value) || math.IsInf(entry.value, 0) || entry.value <= 0 {
			return fmt.Errorf("ptc-runtime-node: %s must be positive and finite", entry.key)
		}
	}
	for _, entry := range []struct {
		key   string
		value float64
	}{{"timeoutMs", config.TimeoutMs}, {"maxTimeoutMs", config.MaxTimeoutMs}, {"graceMs", config.GraceMs}, {"stopGraceMs", config.StopGraceMs}} {
		if entry.value > timeout.MaxTimerDelayMs {
			return fmt.Errorf("ptc-runtime-node: %s exceeds the supported timer range", entry.key)
		}
	}
	if !isSafeInteger(config.MaxOutputBytes) || config.MaxOutputBytes < 4 {
		return errors.New("ptc-runtime-node: maxOutputBytes must be an integer of at least 4")
	}
	if !isSafeInteger(config.MaxMessageBytes) {
		return errors.New("ptc-runtime-node: maxMessageBytes must be an integer")
	}
	if !isSafeInteger(config.MaxPendingCalls) {
		return errors.New("ptc-runtime-node: maxPendingCalls must be an integer")
	}
	if !isSafeInteger(config.MaxOldGenerationSizeMb) {
		return errors.New("ptc-runtime-node: maxOldGenerationSizeMb must be an integer")
	}
	return nil
}

const maxSafeInteger = 9_007_199_254_740_991

func isSafeInteger(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value == math.Trunc(value) && math.Abs(value) <= maxSafeInteger
}
