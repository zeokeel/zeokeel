// Go-only extension to the PTC Service Definition (PORTING.md §7, HANDOFF D9).
//
// A DSH host can compile JavaScript in-process, because the DSH host *is* a
// JavaScript engine: consumers reject an unparseable program before doing any
// work (workflow-ptc's `assertBodyParses` runs `new vm.Script`). A Go host has
// no JavaScript parser and the allowed dependency set has none, so the
// capability is declared here as an OPTIONAL runtime member instead of a
// PtcRuntime method: a runtime whose substrate can compile source host-side
// reports the parse result through ScriptSyntaxChecker, and consumers
// type-assert for it. Runtimes that cannot compile stay untouched, and DSH's
// seam contract keeps its exact member set.

package ptcruntime

// ScriptParseError is one JavaScript parse failure exactly as the host engine
// reports it (DSH: the `SyntaxError` thrown by `new vm.Script`).
type ScriptParseError struct {
	// Text is the engine's `String(error)` — `SyntaxError: <message>`, which is
	// what DSH interpolates into its failure message.
	Text string `json:"text"`
	// Name is the error class name (DSH `error.name`, `SyntaxError`).
	Name string `json:"name"`
	// Message is the engine message without the class prefix (DSH
	// `error.message`).
	Message string `json:"message"`
}

// Error renders the failure the way DSH's `String(error)` does.
func (e *ScriptParseError) Error() string { return e.Text }

// ScriptSyntaxChecker is the optional PTC runtime capability of compiling a
// program host-side without executing it.
//
// CheckScriptSyntax returns nil when program parses, the engine's failure when
// it does not, and an error only when the check itself could not run (the
// substrate is unavailable — D9's runtime-unavailable path); a returned error
// never means "the program is invalid".
type ScriptSyntaxChecker interface {
	// CheckScriptSyntax compiles program as a classic script named filename.
	CheckScriptSyntax(program, filename string) (*ScriptParseError, error)
}
