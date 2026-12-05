// Port of DSH packages/ptc-runtime/ptc-runtime-node/src/environment.ts (host half).
//
// The child half (clearProgramEnvironment, filterRuntimeWarnings) runs inside
// the embedded bootstrap; quietRuntimeCall's host use (type stripping) lives
// in the Node strip helper (strip.go).

package ptcruntimenode

// STARTUP_ENVIRONMENT_NAMES are the native executable search, Windows system
// paths, and sandbox temporary paths retained in the OS environment
// (compared upper-cased).
var STARTUP_ENVIRONMENT_NAMES = map[string]bool{
	"PATH": true, "PATHEXT": true, "SYSTEMROOT": true, "WINDIR": true, "TEMP": true, "TMP": true,
}

// RUNTIME_WARNINGS are the warnings that the runtime's own use of
// experimental Node features emits once per process.
var RUNTIME_WARNINGS = map[string]bool{
	"vm.USE_MAIN_CONTEXT_DEFAULT_LOADER is an experimental feature and might change at any time": true,
	"stripTypeScriptTypes is an experimental feature and might change at any time":               true,
}
