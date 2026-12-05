status: done

Ported from DSH packages/ptc-runtime/ptc-runtime-node (host half). The child
half is not re-implemented: DSH's published `lib/process.js`
(@deepseek-ai/dsh-ptc-runtime-node@0.2.3-alpha.3, byte-identical, with its
LICENSE) is embedded with go:embed and run by the user's `node` from PATH
(PORTING §7).

File mapping (src → Go):
- bindings.ts → bindings.go; bootstrap.ts → bootstrap.go (+ embedded lib/);
  config.ts → config.go; configuration.ts → configuration.go;
  environment.ts → environment.go; execution.ts → execution.go;
  index.ts → index.go, package.go; json-wire.ts → json_wire.go;
  launch.ts → launch.go; output-json.ts → output_json.go;
  output-ledger.ts → output_ledger.go; output-stream.ts → output_stream.go
  (+ pipe_linux.go / pipe_other.go); policy-processes.ts → policy_processes.go;
  protocol.ts → protocol.go; rpc.ts → rpc.go (birpc 4.2 wire, NDJSON);
  worker.ts → worker.go.
- Child-side, shipped inside lib/process.js and not ported: evaluators/*,
  imports/*, process.ts, process-entry.ts, persistent-process(-entry).ts.
- TypeScript erasure (`module.stripTypeScriptTypes`) → strip.go, a long-lived
  `node --input-type=module` helper calling the same Node API.

Tests (tests → Go):
- bindings, bootstrap, json-wire, launch, output-json, output-ledger,
  output-stream, execution-mode (resolvePersistentExecution), config
  rejection → unit_test.go
- runtime.spec → runtime_test.go (per-call and scoped persistent, incl.
  read-only / workspace-write confinement when the sandbox probe succeeds)
- persistent.spec → persistent_test.go (repl, scoped-repl, vm-script +
  scriptPersistence)
- Node missing (empty PATH) → unavailable_test.go
- initialization.spec → initialization_test.go (environment initialization:
  once per environment, bindings through retained objects, temporary and
  recreated environments, partial-state discard and retry, source locations,
  shared deadline, shared output budget, untraversed completion, registration
  lifecycle, removal).
- policy-processes.spec → policy_processes_test.go (cleanup starts on the
  committed `sandbox/mode` change, retained future, standing policy for
  escalations, retry after failure, unload and explicit-resource cleanup).
- output.spec (inspected formatting and host-issued image selection) →
  output_test.go over per-call, repl and scoped-repl.
- persistent-sandbox.spec (retained-REPL cases) → persistent_sandbox_test.go
  (read-only retention and denied writes, workspace-write grants and sibling
  refusal, policy reuse refusal, clear-on-policy-switch, one-shot wider policy,
  cancellation after a synchronous policy change).
- host-failures.spec (46 cases: provider admission, sandbox and bootstrap
  failures, hostile or broken control traffic, frame and output budgets,
  overflow beside results, process failures, environment scrubbing) →
  host_failures_test.go.
- persistent-host.spec (~46 cases: Session policy admission across all three
  modes, environment initialization, the retained host protocol, idle process
  failures, retained cleanup and release, sandbox classification) →
  persistent_host_test.go.
- timeout.spec's fake-child cases (expiry during lookup and before readiness,
  retention on interruption, revocation/recovery, duplicate replies) →
  timeout_test.go.
- inspectable-output.spec (binding inspection text, host-issued images in
  inspectable containers, formatter fallbacks, per-mode retention) →
  inspectable_output_test.go.
- runtime-warnings.spec (host-relevant part: the type-stripping helper drops
  the runtime's own experimental warnings and forwards others) →
  runtime_warnings_test.go.
- output.spec's console/overflow remainder (exception after overflow,
  discarded completions, native console capture, raw writes, local console
  declarations, imported-module console output) → output_remainder_test.go,
  over all five execution modes.
- The scripted child double is `fake_child_test.go`: a port of
  tests/fake-child.ts and tests/raw-peer.ts that replaces
  `ctx.subprocess.resolveExecutable`/`spawn` with an in-memory handle (control
  duplex, two programmable output pipes, a controllable exit) and forges
  NDJSON frames. It sits at DSH's own seam on purpose: the specs inject
  handle-level faults (a rejected terminate, a pipe that never ends, a forged
  result envelope) that no real child process can produce.

## 非宿主行为（not host behavior）— 真实不可移植项，逐条

- Child-side specs: evaluators/*, imports/*, process*, rpc child peer,
  scoped-repl*, vm-script, script-process. The TypeScript they exercise is
  shipped verbatim inside the embedded `lib/process.js` and covered by DSH's
  own suite; the Go host never re-implements it.
- `built-lib.e2e.ts`, `embedded-carrier.e2e.ts`, `persistent-built.e2e.ts`:
  they build the npm lib / a carrier binary; ZeoKeel embeds the published
  artifact instead (bootstrap.go), so there is nothing to run.
- runtime-warnings.spec's `process.emitWarning` unit cases
  (`filterRuntimeWarnings` over a structural double, `quietRuntimeCall`
  restoring the emitter): JavaScript-only wrappers with no Go emitter. Their
  host-visible effect is covered by runtime_warnings_test.go; the child-side
  filter runs inside the embedded bundle.
- `PtcImage`/`PtcInspectableValue` prototype-identity cases that read
  JavaScript realm details (e.g. `instanceof` across realms) are covered by the
  child's own specs; the host only validates the Go shapes (json_wire.go).

## 偏差
- Default launch executable is the host `node` located on PATH (DSH:
  `process.execPath`). It must satisfy DSH's engines range
  `^24.22.3 || >=26.13.1`; otherwise, or when absent, `Run` returns
  `PtcRuntimeError(PTC_RUNTIME_UNAVAILABLE)` wrapping `ErrNodeUnavailable`.
  Tests relax only the version gate when the local Node is older.
- The bootstrap is materialized to `<UserCacheDir>/zeokeel/ptc-runtime-node/
  <version>-<sha12>/process.js` (fallback ~/.cache, then the temp dir), not
  /tmp first, because workspace-write confinement gives a private /tmp.
- Go maps are unordered: object keys cross the JSON wire sorted. Lone UTF-16
  surrogates cannot occur in Go strings.
- Output quiescing before finishing approximates Node's setImmediate drain
  with a short FIONREAD/TIOCINQ poll (Linux) or deadline elsewhere.
- Retained workers are keyed by a comparable `StateOwner` held strongly (DSH
  WeakMap); a non-comparable owner is INVALID_ARGUMENT.
- Binding functions receive `spec.Signal` as their context.
- An environment initializer registered while Node is unavailable is erased
  lazily, on first run.
- `registerEnvironmentInitializer`'s disposer is synchronous: Go callers cannot
  run inside DSH's "removal started, cleanup pending" window, so
  `Run`'s `environment initialization cleanup is incomplete` refusal is only
  reachable by a concurrent caller that wins that race (initialization_test.go
  asserts the abort-and-clear outcome instead). Removal still cancels the
  active evaluation and drops the environment before returning.
- **Go-only addition for D9's workflow pre-check** (`script_syntax.go`,
  `script_syntax_test.go`): `(*NodePtcRuntime).CheckScriptSyntax` implements
  `ptcruntime.ScriptSyntaxChecker` — it compiles a program host-side with the
  user's `node` running DSH's own `new vm.Script` call (program on stdin, never
  argv, no temporary file, stderr discarded) instead of DSH's in-process
  compile. `workflow-ptc` uses it to reject an unparseable script before a run
  is published; see that package's PARITY deviation 1. DSH has no counterpart
  member because its host is the JavaScript engine.
- Zero-size state owners share one address in Go, so `StateOwner` identity is
  the usual pointer/interface comparability rule; DSH compares object identity
  (tests use distinct non-zero owners, as DSH's own `{}` owners do per call).
- A run's own policy registration is excluded from its admission wait
  (`PolicyProcesses.Wait(sessionID, own)`): its release callback awaits that
  same admission, so a self-wait deadlocks. DSH cannot reach this interleaving
  because `register` and `wait` run in one event-loop turn before any policy
  event fires; in Go the event can land between them, which `host-failures`
  and `persistent-host` drive deliberately.
- An output pipe that already reported a transport error counts as drained:
  the error is the evaluation's diagnostic, and DSH's stream ends after the
  error. Otherwise the port replaced `stdout closed` with `managed process
  exited but its output did not drain cleanly` (`host-failures`).
- An output-suppression notification whose transport write fails surfaces as
  `worker-exit` with `...; control channel failed: <reason>` rather than DSH's
  synchronous `protocol` failure `failed to send output-discard notification:
  <reason>`: host control writes are queued on a writer goroutine (Node writes
  synchronously into the shared buffer), so the failure reaches the worker on
  the channel-failure path.
- Test adaptations forced by Go's asynchronous delivery (each documented at the
  case): abort/control-closure ordering cases request the cancellation before
  letting the channel close, launch races wait for the abort through the
  helper's context, and the 100 ms deadline cases warm the type-stripping
  helper first (DSH strips in-process; the port starts a Node helper).
