status: done

# PARITY — packages/sdk/client

DSH: `packages/sdk/client` (`@deepseek-ai/dsh-sdk-client` v0.2.3-alpha.3). Library package: no Loader
row. It spawns a runtime subprocess and drives it over the SDK wire protocol.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `package.go` (package doc + `PackageName`; the re-export list has no Go equivalent) |
| `src/types.ts` | `types.go` |
| `src/client.ts` | `client.go` |
| `src/api.ts` | `api.go` |
| `src/launch.ts` | `launch.go` |
| `src/dispose.ts` | `dispose.go` + `signal_unix.go` / `signal_windows.go` |
| `tests/sdk-client.spec.ts`, `tests/launch.spec.ts` | `client_test.go` + `client_spec_test.go` (a real subprocess: the test binary re-executed as the scripted runtime serving the real protocol) |
| `tests/run.spec.ts` | `run_test.go` |
| `tests/dispose.spec.ts` | `dispose_spec_test.go` (the ladder against a scriptable fake child, plus the real-subprocess case in `client_test.go`) |
| `tests/fake-runtime.ts` | `fake_runtime_dsh_test.go` (the env-driven script vocabulary) |
| `tests/fixtures/query.ts` | `query_fixture_test.go` (stateful routing fixture with `test/state` / `test/release` / `test/disconnect`) |
| `tests/fixtures/*` | inlined in the fixtures above |
| `tests/user-questions.spec.ts` | `user_questions_test.go` (all 8 cases over the real fake-runtime subprocess: capability advertisement, answer, dismissal, unsupported/malformed envelopes, duplicate identity, runtime cancellation, close-aborts, coexistence with the approval handler) |
| `tests/sdk-client.spec.ts` "a timed-out request leaves no pending transport state" | `spec_more_test.go` (`TestATimedOutRequestLeavesNoPendingTransportState`): three bounded requests against a hung method each reject with the timeout, every request reached the runtime, and a live request answers immediately afterwards. The transport's private pending map stays private (deviation 3); the map's own assertion is `packages/sdk/protocol/transport_test.go`'s "the abandonment removed the pending entry". |
| `tests/sdk-client.spec.ts` "preserves both initialize and SDK-owned cleanup failures" | `spec_more_test.go` (`TestPreservesBothInitializeAndCleanupFailures`): both causes are joined in order and the failed client is retained. Uses the package's `Harness.closeClient` test seam (nil in production) exactly where DSH stubs `HarnessClient.prototype.close`. |
| `tests/cot-translation-projection.spec.ts` | `cot_projection_test.go` against `testdata/cot-translation-projection.json` (audit records kept verbatim in events and notifications, no surface metadata, main response unchanged) |

## Exported surface

`Client` (`Start`/`Initialize`/`Prompt`/`ResumeSession`/`GetWorkingDirectory`/`SetWorkingDirectory`/
`Request`/`Subscribe`/`SubscribeSessionTree`/`OnRequest`/`Close`), `NewClient`,
`NewClientWithRuntime`, `Harness` (`Start`/`Session`/`ResumeSession`/`Run`/`Close`/`Client`),
`NewHarness`, `NewHarnessWithRuntime`, `Session` (`ID`/`GetWorkingDirectory`/`SetWorkingDirectory`/`Run`),
`RunResult`, `RunOptions`, `Notification`, `NotificationFilter`, `NotificationSubscription`
(`Next`/`TryNext`/`Close`), `TransportClosedError`, `RequestTimeoutError`, `SdkProtocolError`,
`FinalResponse`, `RuntimeProcessOptions`, `ResolveDshLaunch`, `DisposeRuntimeProcess`.

## Deviations

1. **`AsyncIterable` → `Next(ctx)`.** `NotificationSubscription.Next` takes a cancellation context;
   DSH's async iterator has no analogue without goroutine leaks.
2. **Launch resolution.** DSH resolves `@deepseek-ai/dsh` through `import.meta.resolve`, checks the
   client and runtime versions match, and falls back to a tsx source launch. Go binaries have no module
   resolver, so `ResolveDshLaunch` spawns this build's own executable (or `Options.DshBin`) with the
   same `--profile <name> --patch <path>` grammar; the version-equality check has no counterpart (the
   SDK app bundle is built from the same tree), and the tsx source-launch branch is unnecessary. The
   child's home variable is exported as `ZEOKEEL_HOME` (HANDOFF D15: no `DSH_*` reads).
3. **`ChildProcess` event model → `os/exec` + `processState`.** `exitCode`/`signalCode` probes become
   `state.hasExited()`; `once('exit')` becomes a closed channel; stderr tailing keeps the same
   400-line bound and chunk-accumulation rule. `child.stdin.on('error', () => {})` has no Go
   counterpart because writes return the error instead of emitting.
4. **Windows.** Node maps `SIGTERM` and `SIGKILL` to `TerminateProcess`; Go's `Process.Kill` is the
   equivalent, so the ladder skips the graceful tier there (`signal_windows.go`).
5. **`AsyncDisposable`/`await using`.** `Harness.Close` is the only teardown; Go has no disposal
   sugar.
6. **`AggregateError` → `errors.Join`** for a failed handshake whose cleanup also failed.
7. **Input normalization is typed.** `queryInput` accepts `string` or
   `[]protocol.SdkPromptContentBlock` instead of `string | SdkPromptContentBlock[]`; any other Go value
   is reported as an unsupported input type.
8. **`process.cwd()` fallback.** `processCwd()` uses `os.Getwd`; `Harness` still makes the cwd
   absolute before the handshake (the double-resolve hazard DSH documents).
9. **Dispose ladder seam.** `disposeLadder` reads a `disposalChild` interface (`processState` in
   production) so the `dispose.spec.ts` tiers are scripted exactly as DSH's `FakeChild` is; the
   platform is a parameter. A throwing `kill` is wrapped as `SIGKILL failed: …`; the emitted
   `error` event DSH also accepts has no Go counterpart because `Process.Kill` returns the error.
10. **Fixture error codes.** The fixtures answer through the production transport, whose server
    side writes `-32603` for a handler error; DSH's raw-line fixtures write code `7` verbatim.
    The client preserves whatever code arrives, so only the fixture's scripted code differs.
11. **Runtime output pipes are owned `os.Pipe` ends.** `cmd.StdoutPipe`/`StderrPipe` are closed by
    `cmd.Wait` as soon as the child exits, so a fast exit lost unread output (`read |0: file already
    closed`, seen on macOS). The client now owns both read ends and drains them to EOF, matching Node,
    whose child streams keep delivering after `exit` (`TestClientFlushesAnUnterminatedStderrLine`).

## 按产品决定不做（非宿主行为 / D7）

- `tests/launch.spec.ts`'s resolution cases (installed entry, tsx source fallback, version
  equality, manifest bin forms): Go has no module resolver, so `ResolveDshLaunch` spawns this
  build's own executable with the same `--profile/--patch` grammar (deviation 2). This is the
  D7/HANDOFF decision to ship no npm module tree, not a capability gap; the absolute path and
  environment cases that do apply are ported (`TestClientResolvesARelativeLaunchCwd`; the
  probe-file handshake cases in `client_spec_test.go`).

## 未移植（非宿主行为）

- `run.spec.ts` "exposes run while keeping its routing request helper internal" and the
  `expectTypeOf` assertions: TypeScript type-layer checks. The Go analogue
  (`TestRunExposesRunWhileKeepingRoutingInternal`) asserts the same surface through reflection.
- `sdk-client.spec.ts` "ignores notifications that precede the submitted message receipt": the
  case replaces the whole subscription with a scripted queue. The behaviour is covered over the
  real wire by `TestRunPreservesPromptTextAndObservesActivity` and the fixture's
  `before receipt` message.
- `launch.spec.ts`'s absence/present file-set cases: they assert the Node source-launch layout,
  which this port does not have (deviation 2).

## True defects found while porting

- `commandExecution` accepted a `success` result whose `text` was JSON `null` and ignored
  `sourceEventSeq` entirely; DSH refuses both (a present `text` must be a string, a present
  `sourceEventSeq` a non-negative safe integer). Both now validated, with the sequence retained.
- A failing observer panicked the whole process (DSH's throwing `onNotification` rejects the
  run). `runActivity.record` now recovers and the run rejects with the observer's error, closing
  the tree subscription.
- A malformed root `session.event` inside the run interval was silently dropped; DSH validates
  every root event and rejects the run. `record` now propagates `validatedSessionEvent`'s error.
- `Harness.Start` kept the previous attempt's error after a successful retry, so the second
  `start()` reported the stale handshake failure. The error is now cleared for each attempt.
- `Harness.Start` mutated `started`/`startErr`/`client` unguarded; two concurrent runs on one
  Harness raced (`-race` caught it). The fields are now mutex-guarded and the handshake reads one
  captured client.
