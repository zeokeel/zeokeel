status: done

Ported from DSH packages/ptc-runtime/ptc-runtime (src/index.ts, types.ts, image.ts, inspectable-value.ts; tests/reserved.spec.ts, service.spec.ts).

Pure Service Definition (`ptcRuntime`); no Loader row. Per PORTING §7, actual
program execution (user `node` running DSH's published runtime scripts, and the
"runtime unavailable" path) belongs to the backend package
`@deepseek-ai/dsh-ptc-runtime-node`, not here.

## 偏差
- The abstract class is a Go interface `PtcRuntime`; DSH's non-abstract
  defaults (programFormat `function-body`, retainsState false, release no-op,
  registerEnvironmentInitializer throwing, executionInstructions "",
  sandboxMode/timeout undefined) are supplied by embeddable `BasePtcRuntime`.
- `timeoutMs: null` is `NoTimeout bool`; unset is `TimeoutMs == nil`.
- `PtcRunResult.value` presence is `HasValue`; `signal` is a `context.Context`.
- Reserved sets are `map[string]bool`, with `_ORDER` slices preserving DSH order.
- Go-only optional capability `ScriptSyntaxChecker` / `ScriptParseError`
  (`script_syntax.go`): a runtime whose substrate can compile source host-side
  reports parse failures through it, so consumers keep DSH's synchronous
  pre-checks without a JavaScript parser in Go. It is deliberately not a
  `PtcRuntime` member (DSH's seam contract stays unchanged, runtimes without
  the capability are unaffected); `ptc-runtime-node` implements it and
  `workflow-ptc` consumes it.
