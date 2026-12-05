// Port of DSH packages/experimental/hook-protocol/src/index.ts.
//
// DSH's index.ts is the library's public re-export surface only. Go has no
// re-export barrel: every symbol below is declared in its own file of this
// package and is exported directly, so this file carries the mapping instead.
//
//	types.ts    → CommandHook, HookDialect, HookOutput, MatcherGroup,
//	              MatcherMode (types.go)
//	errors.ts   → HOOK_BLOCKED, HOOK_DENIED, HOOK_ERROR_NAME (errors.go)
//	matcher.ts  → matcherDiagnostic, matchesMatcher, selectHookGroups
//	              (matcher.go)
//	codec.ts    → parseHookOutput (codec.go)
//	runner.ts   → DEFAULT_HOOK_TIMEOUT_MS, runHook, RunHookOptions,
//	              RunHookResult (runner.go)
//	merge.ts    → mergeHookOutputs, MergedDecision, MergedHookOutcome
//	              (merge.go)
//	events.ts   → appendHookInvoked, appendHookResult,
//	              DEFAULT_STDERR_SUMMARY_MAX_CHARS, summarizeStderr
//	              (events.go)
//	detached.ts → createDetachedRuns, DetachedRuns (detached.go)

package hookprotocol
