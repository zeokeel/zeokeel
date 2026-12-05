// Port of DSH packages/ptc-runtime/ptc-runtime-node/src/configuration.ts
// (the `@deepseek-ai/dsh-ptc-runtime-node/configuration` subpath export).
//
// Pure configuration changes for Node PTC profile editors.

package ptcruntimenode

import (
	"fmt"

	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
)

// Program formats re-exported for this package's mode selection.
const (
	FormatFunctionBody = ptcruntime.FormatFunctionBody
	FormatRepl         = ptcruntime.FormatRepl
	FormatScript       = ptcruntime.FormatScript
	FormatScopedRepl   = ptcruntime.FormatScopedRepl
)

// SCOPED_REPL_BY_DEFAULT is the `replScoped` written for retained function
// bodies and REPL statements; the Node provider also uses it when
// `replScoped` is omitted.
const SCOPED_REPL_BY_DEFAULT = true

// PersistentExecution is the three settings ResolvePersistentExecution returns.
type PersistentExecution struct {
	ExecutionMode     string `json:"executionMode"`
	ScriptPersistence bool   `json:"scriptPersistence"`
	ReplScoped        bool   `json:"replScoped"`
}

// ResolvePersistentExecution selects retained Node execution while
// preserving Script and scoped REPL syntax. programFormat "" selects
// function bodies. The result holds all three settings to merge into the
// profile atomically.
func ResolvePersistentExecution(programFormat ptcruntime.PtcProgramFormat) PersistentExecution {
	switch programFormat {
	case FormatScript:
		return PersistentExecution{ExecutionMode: ExecutionVMScript, ScriptPersistence: true, ReplScoped: false}
	case "", FormatFunctionBody, FormatRepl:
		return PersistentExecution{ExecutionMode: ExecutionPersistentInMemory, ScriptPersistence: false, ReplScoped: SCOPED_REPL_BY_DEFAULT}
	case FormatScopedRepl:
		return PersistentExecution{ExecutionMode: ExecutionPersistentInMemory, ScriptPersistence: false, ReplScoped: true}
	default:
		panic(fmt.Sprintf("unexpected program format: %s", programFormat))
	}
}
