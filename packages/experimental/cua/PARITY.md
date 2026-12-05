status: done

# PARITY — packages/experimental/cua

DSH: `packages/experimental/cua` (`@deepseek-ai/dsh-cua` v0.2.3-alpha.3), host half. Loader row
`@deepseek-ai/dsh-cua` → `Plugin{}` (the DSH `apply(){}` marker; platform providers call
`InstallCua`). Remote service `cuaAccess` (9 methods: `ptcConfiguration`, `enablePersistentPtc`,
`applications`, `systemStatus`, `applicationIcons`, `requestPermission(permission, locale)`,
`openSettings(permission, locale)`, `revoke(id)`, `retryApproval(id)`), service `cuaPrograms`,
tools `cua` / `cua_run_code`, prompt section `computer-use:dsh-cua`, message sources
`cua-held-inputs` / `cua-inputs-released`, computer-use provider name `dsh-cua`.

Status `done`: every host behaviour is ported and the wire surfaces (Remote names, parameters and
results, tool name/description/parameter schema, native request frames and schema document, user
questions, prompt text, error codes and messages) are byte-compatible. The tool parameter schemas
and the native protocol document are golden-tested against the output of DSH's published lib.

## File mapping

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`InstallCua`, `CuaBackend`, `CuaWindowRead`, tool execution), `package.go` (marker plugin) |
| `src/config.ts`, `CuaConfig` of `src/index.ts` | `config.go` (`CuaConfigFields`, `CuaConfigObject`, `CuaConfigSchema`, `CuaConfig`, `ParseCuaConfig`) |
| `src/types.ts`, `src/application-types.ts`, `src/access-types.ts`, `src/remote-types.ts` | `types.go` |
| `src/protocol.ts` | `protocol.go` (+ `zod.go`, a Go re-implementation of the zod v4 subset used) |
| `src/native-schema.ts` | `native_schema.go` (`NativeProtocol`) |
| `src/native-client.ts` | `native_client.go` |
| `src/native-build.ts` | `native_build.go` (`BuildNativeExecutable`, `SourceNativePackage`) |
| `src/native-observation.ts` | `native_observation.go` |
| `src/coordinates.ts` | `coordinates.go` |
| `src/held-inputs.ts` | `held_inputs.go` |
| `src/system-input.ts` | `system_input.go` |
| `src/guidance.ts` | `guidance.go` (generated verbatim) |
| `src/locales.ts`, `src/system-input-locales.ts` | `locales.go`, `system_input_locales.go` (generated verbatim) |
| `src/application-identity.ts` | `application_identity.go` |
| `src/permission-store.ts` | `permission_store.go` |
| `src/application-access.ts` | `application_access.go` |
| `src/access.ts` | `access.go` |
| `src/tool-registration.ts` | `tool_registration.go` |
| `src/bridge.ts`, `src/api.ts` | `bridge.go` + `lib/bridge.js` (DSH's published bundle, verbatim) + `lib/node_modules/zod` (zod 4.6.6 runtime files it imports) |
| AbortSignal helpers | `signals.go` (Go-only; `anySignal` checks its inputs synchronously like `AbortSignal.any`) |
| zod constructors for platform protocol generators | `zod_exports.go` (Go-only exports `ZodSchema`, `ZString`, `ZNumber`, `ZBoolean`, `ZLiteral`, `ZOptional`, `ZRecord`, `ZObject`, `ParseZodJSON`; DSH platform packages import `z` from zod directly) |

## Deviations (wire-compatible)

- Internal structure follows Go idioms (per coordinator instruction): promise chains become
  mutexes / channels / goroutines, `AbortSignal`/`AbortController` become `context.Context` with
  causes (`signals.go`), generic helpers (`withState`, `withApplication`, `Run`, `ReadCached`) are
  package functions because Go methods cannot be generic. Observable ordering (one profile lock per
  operation, per-application lease, serialized permission control channel, selections in order per
  Agent) is unchanged.
- zod is re-implemented in Go (`zod.go`) for the schemas this package uses; messages, issue shapes
  and `z.toJSONSchema` output match zod 4.6.6 (golden tests).
- `CuaConfigFields` is a function returning ordered schemastery fields; `CuaConfigObject(extra...)`
  spells DSH's `Schema.object({ ...CuaConfigFields, ...ext })`. `screenshotTarget`'s
  `Schema.const(undefined)` alternative is `Schema.Const(nil)` (the Go schemastery port does not
  export `undefined`); config validation is identical, only the serialized schema shows `value: null`.
- `standaloneRunCode.runtime` is kept as the validated raw object and forwarded to the dedicated Node
  runtime, as DSH spreads it.
- Native request params are sent with keys in sorted order (`NativeClient.Request` takes a map);
  JSON object order carries no meaning for the helper.
- Persisted permission state keeps DSH's on-disk shape and key order (`orderedMap`).
- The program-side bridge is DSH's published `lib/bridge.js`; both the PTC prompt URL and the
  dedicated runtime's initializer import the same materialized copy
  (`<UserCacheDir>/zeokeel/dsh-cua/<version>-<digest>/bridge.js`), where DSH used `lib/bridge.js` and
  `src/bridge.ts` respectively (same code).
- `CuaWindowRead.Access` is the `*ApplicationAccess`; providers call `ReadCached(access, ...)`.
  Window-read receipts get the raw native reply (`json.RawMessage`).
- `agent/inbox/inserted` is registered without `prepend` (Go emit-mode agent listeners have no
  prepend option); removal of a stale held-input notice is idempotent so order does not matter.
- Errors: `callerCancelled` is an error wrapping `context.Canceled` without identity (DSH
  `AbortError`), so the pipeline records `ABORTED` as in DSH.

- `CuaPermissionStore` carries an unexported, nil-in-production `hooks` field so tests can observe
  `persistent` / `withState` / `withApplication` the way DSH specs spy on them.
- Native-client cleanups registered on one client may run concurrently in Go; a cleanup dispatch
  waits for the previous operation inside `send` instead of failing `NATIVE_BUSY` (DSH is
  single-threaded and never observes the overlap). Screenshot diagnostics are snapshotted when the
  operation settles so a following cleanup cannot clear them.

## Tests

| DSH spec | Go test |
| --- | --- |
| (golden) protocol / native-schema output | `golden_test.go` (`TestToolParametersMatchDSH`, `TestNativeProtocolMatchesDSH` against `testdata/*.json` produced by DSH's published lib) |
| `tests/native-client.spec.ts` | `native_client_test.go` (45 `TestNativeClient*`, fake io.Pipe channel, real short timers) |
| `tests/protocol.spec.ts` | `protocol_test.go` (21 `TestProtocol*`) |
| `tests/coordinates.spec.ts` | `coordinates_test.go` (9) |
| `tests/native-schema.spec.ts` | `native_schema_test.go` (7) |
| `tests/native-build.spec.ts` | `native_build_test.go` (4) |
| `tests/action-schema.spec.ts` | `action_schema_test.go` (8) |
| `tests/application-identity.spec.ts` | `application_identity_test.go` (2, all cases) |
| `tests/permission-store.spec.ts` | `permission_store_test.go` (10) + `access_fixture_test.go` (permission-fixture.ts equivalent) |
| `tests/application-access.spec.ts` | `application_access_test.go` (45, incl. it.each subtests) |
| `tests/access.spec.ts` | `access_test.go` (36; `TestCuaAccessRemoteMethodsThroughTheGateway` drives all 9 `cuaAccess/*` methods through the real gateway) |
| `tests/agent-scopes.spec.ts` | `agent_scopes_test.go` (15 + skipped subtests, see below) |
| `tests/run-code-composition.spec.ts` | `run_code_composition_test.go`, `run_code_composition_more_test.go` (35 tests, real Node programs on the user's `node`; `native_fixture_test.go` ports `snapshots/session/cua-run-code/native-channel.mjs`) |
| `tests/bridge.spec.ts` | `bridge_test.go` `TestBridgeSpec`: the spec runs under node against the materialized embedded bridge (`testdata/node/bridge.spec.ts` + `vitest-shim.mjs`), 7/7 |
| `tests/api.spec.ts` | `bridge_test.go` `TestObjectAPISpec`: same runner, 133/133; `TestBridgeMaterializesWithZod` |

Node-based tests skip when `node` is not on PATH. Equivalent rewrites: `vi.mock`/spies become fake
channels, `tools.OnExecute`/`OnResult` listeners, Session append vetoes and logger exporters;
cross-process storage writers run in-process with the same temp-file + rename.

Skipped (each recorded as a skipped subtest with its reason):

- agent-scopes: "keeps other Agents current when one registration fails as the preset registry
  unloads", "rolls back a partial program publication" (need a spy on `systemPrompt.section`; the Go
  prompt service is a concrete type with no seam); "creates raw Agents at every point of provider
  startup while the private runtime fails" (drives 32 JS microtask turns); "finishes Agent creation
  when optional CUA unloads during private readiness" (spy on `runtime.await`); "creates raw Agents
  even when private initialization registration fails" (spy on the Node runtime prototype);
  "reports a failed live scope update" (spy on `composedPreset`).
- access: "runs scoped REPL programs after enabling persistence for a per-call PTC runtime" — the
  profile edit + Loader reload half is covered by
  `TestCuaAccessEnablesRetentionForEffectiveProgramSemanticsWithOneProfileEdit`; scoped REPL
  execution itself belongs to ptc-runtime-node's tests.
- native-schema: 4 cases that `vi.mock` zod's `toJSONSchema` output (JS module mocking).
- native-client: `stdin-error` (Node Writable async error event; Go write failures cover the path),
  `stdout-close` (same as `stdout-end` in Go), timer-count / Buffer copy assertions (JS runtime
  details).

## 未移植（非宿主行为）

- `tests/*.client.spec.ts(x)` (controller, mount, panel, application-approval): Client half, shipped
  in `frontend/dist`.
- `tests/export-types.spec.ts`, `tests/exports.built.e2e.ts`: TypeScript type / package-export checks.
