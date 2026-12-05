status: done

# PARITY — packages/core/tools

DSH: `packages/core/tools` (`@deepseek-ai/dsh-tools` v0.2.3-alpha.3, including the `./pipeline`
subpath entry). Loader row `@deepseek-ai/dsh-tools` → `&Plugin{}` (name `tools`, inject `systemPrompt`);
service `tools` (`Key`, `*ToolsService`; `ToolRuntime` alias). Events `tools/pre-execute`,
`tools/execute`, `tools/post-execute`, `tools/result`, `tools/change`. No Remote methods.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go`, `package.go` |
| `src/contracts.ts` | `contracts.go` |
| `src/error-codes.ts` | `error_codes.go` |
| `src/json-schema.ts` | `json_schema.go`, `json_value.go` (Go-only ordered JSON helpers) |
| `src/schema.ts` | `schema.go` |
| `src/presentation.ts` | `presentation.go` |
| `src/entries.ts` | `entries.go` |
| `src/registry.ts` | `registry.go` |
| `src/native-registry.ts` | `native_registry.go` |
| `src/agent-tools.ts` | `agent_tools.go` |
| `src/step.ts` | `step.go` |
| `src/events.ts` | `events.go` |
| `src/pipeline.ts` | `pipeline.go`, `reentry.go` |
| `src/batch.ts` | `batch.go` |
| `tests/json-schema.spec.ts` | `json_schema_test.go` |
| `tests/schema.spec.ts` | `schema_test.go` (selected cases) |
| `tests/tools.spec.ts`, `registry-composition.spec.ts`, `scoped.spec.ts`, `guidance.spec.ts`, `execution-mode.spec.ts` | `tools_test.go` (selected cases) |
| `tests/execution-signal-types.spec.ts`, `gen-tool-catalog.spec.ts`, `properties.spec.ts`, `exports.built.e2e.ts` | not ported (TypeScript type-level / build-artifact checks) |

## Deviations

1. Arguments, canonical values and presentation meta are `json.RawMessage` so object key order survives
   (Go maps lose it); validation decodes through an order-preserving `jsonObject`. Model arguments that
   are not valid JSON are kept as a JSON string; empty arguments are `{}`.
2. DSH `ToolExecution`, `ToolDispatchExecution` and `ToolRunContext` are one `*ToolExecution`; the WeakMap
   state (deferred contexts, concludeTurn, caller signal, finalizers) is an unexported `state` field. The
   canonical-result brand is an unexported token on `ToolExecutionResult`; a struct copy keeps the brand
   (DSH: a spread object loses it).
3. AbortSignal is `context.Context`. Fused tool signals derive from the wrapper signal, follow the
   caller via `context.AfterFunc`, and are cancelled on dispose. `TimeoutMs == 0` means no timeout.
4. Registration methods take the owner `cordis.Context` explicitly and return
   `(*cordis.Disposer, error)`; panics in tool bodies, policies, renderers and guards are recovered and
   handled as thrown errors. Event listeners are registered through `OnPreExecute`, `OnExecute`,
   `OnPostExecute`, `OnResult` and `OnChange`, which filter on the scope carrier (first event argument).
5. Re-entrancy (a root reading `ctx.tools`, inclusion cycles) is detected per goroutine (goroutine id),
   replacing DSH's synchronous re-entry flags.
5a. **Isolation bridge.** The five listener helpers register through `scope.BridgeOptions`: the kernel
   listener is Global (the Go kernel compares isolation maps on dispatch, Cordis does not) while
   `admitCarrier` still applies DSH's admission rule. Without it, a preset row (`isolate` realm) would
   never see `tools/*`; see `packages/core/scope/PARITY.md` 偏差 2.
6. `tools/change` listeners cannot fail the change (the kernel's `Emit` contains listener panics).
7. A guidance section with an unknown `order` fails `Register` with an error (Go `GetSectionOrder`
   panics); guidance `TextFunc` failures are logged and render `""`.
8. A nil render result normalizes to empty content. The root-selection map is a regular map (DSH
   WeakMap). `AgentToolRegistry.Forget` is Go-only (DSH drops the WeakMap entry with the Agent).
9. Value-schema validation recurses instead of DSH's explicit frame stack (2000-deep unions are tested).
10. The system prompt tool provider reports failures via `systemprompt.ToolProviderResult.Err` (added to
    the system-prompt port for this purpose).
11. `ToolDefinition.SchemaProjection` (Go-only, optional) stands in for DSH's enumerable
    `description`/`parameters` getters a registry may install on a definition (the PTC `run_code` entry);
    `ProjectToolSchema` calls it and propagates its error.
