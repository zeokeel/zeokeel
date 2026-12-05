status: done

# PARITY — packages/experimental/cua-windows

DSH: `packages/experimental/cua-windows` (`@deepseek-ai/dsh-cua-windows` v0.2.3-alpha.3), host half.
Loader row `@deepseek-ai/dsh-cua-windows` → `Plugin{}` (service inject `computerUse`, `tools`,
`systemPrompt`, `subprocess`, `agents`); provider name `cua-windows` with the Windows startup
capabilities (25 methods, window-level accessibility/keyboard, screenshot-pixel coordinates).
The row is enabled only on `process.platform === 'win32'` by the `cua-bundle` patch.

`status: done`: every host behaviour (configuration, Windows/WSL host resolution, WSL preparation and
helper cache, native preparation, pipe/stdio transport, the shared helper lease, per-Agent connections
with cleanup acknowledgement, guidance, provider activation and the Loader composition) is ported and
tested on Linux. What remains needs a real Windows desktop and DSH's signed C# helper; those DSH cases
are listed under the exempt heading below with their reason class (B = needs a real machine /
environment) and the user-visible consequence.

## File mapping

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`Name`, `Inject`, `Capabilities`, `Plugin`, `prepare`, activation seams), `package.go` |
| `Config` in `src/index.ts` | `config.go` (`Config`, `ConfigSchema`, `ParseConfig`) |
| `src/native-build.ts` | `native_build.go` (`NativeHostArchitecture`, `NativeExecutablePath`, `BuildNativeExecutable`, `PrepareNativeExecutable`, `PackageRoot`), `access_windows.go` / `access_other.go` (`access(X_OK)`) |
| `src/native-runtime.ts` | `native_runtime.go` (`WindowsNativeRuntime`, `WindowsClientConfig`, `windowsHelper`, `windowsChannel`, `readFirstFrame`, `withWindowsLog`), `buffer_pipe.go` (`PassThrough`) |
| `src/native-transport.ts` | `native_transport.go` (`ConnectWindowsPipe`, `WindowsConnection`, `WindowsStream`, `Spawner`), `pipe_windows.go` / `pipe_other.go` |
| `src/windows-host.ts` | `windows_host.go` (`WindowsHostOf`, `PrepareWSL`, `RetainWSLHelper`) |
| `src/guidance.ts` | `guidance.go` (`PlatformGuidance`, `GUIDANCE`) |
| Node `fs`/`net` error texts | `node_errors.go` (`NodeErrorCode`, Node-style `CODE: description, syscall 'path'`) |
| `process.platform` / `process.arch` | `native_build.go` (`HostPlatform`, `HostArchitecture`) |

## DSH spec → Go test

| DSH spec (`tests/…`) | Go test file | Cases |
| --- | --- | --- |
| `windows-host.spec.ts` | `windows_host_test.go` | all 10 (`TestDistinguishesWindowsNodeWSLLinuxNodeAndOrdinaryLinux` … `TestPropagatesAReadFailureForAnExistingCacheEntry`) |
| `native-build.spec.ts` | `native_build_test.go` | all 8 (`TestAcceptsTheWindowsRuntime` … `TestRejectsCanceledHelperPreparationBeforeCompilation`) |
| `native-transport.spec.ts` | `native_transport_test.go` | all 4 (+ Go-only `TestReportsAFailedBridgeExitOnTheStream`) |
| `native-runtime.spec.ts` | `native_runtime_test.go` | all 32 (`TestSharesOneHostHelper…` … `TestReportsAnUnjoinedWSLBridgeAfterNativeCleanupWasAcknowledged`), over real Unix-domain sockets exactly as DSH runs them off Windows (+ Go-only `TestAppendsTheWindowsExceptionLogTailOnce`) |
| `provider-lifecycle.spec.ts` | `provider_lifecycle_test.go` | all 7 (DSH `vi.mock` modules → the activation seams in `index.go`) |
| `loader-composition.spec.ts` | `loader_composition_test.go` | the one case (`TestLoadsTheWindowsProviderRejectsInvalidInputAndForwardsApplicationSearches`), through `third_party/loader` + `cordis:include` with `tests/fixtures/provider.yml` and a byte-exact comparison against `provider-prompt.expected.md` (copied to `testdata/`) |
| `protocol.spec.ts` | `protocol_test.go` | `TestResolvesWindowsInputDefaultsWithoutACompilerPathSetting`, `TestPreservesWindowsPhysicalCaptureUnitsAndObservedForegroundChanges` (through `cua.ParseZodJSON` over the exported `cua.NativeScreenshotResult` / `cua.ActionResult`); the C# generator check is listed below |
| `desktop-runtime.spec.ts`, `desktop-tool.spec.ts`, `desktop-toggle-mouse.spec.ts`, `desktop-smoke.mjs` | — | listed below (B) |

## 偏差

1. **Installation root**: DSH resolves the package with `import.meta.url`; Go uses
   `ZEOKEEL_CUA_WINDOWS_ROOT` or the executable's directory, and still recognizes a DSH source checkout
   for `dotnet publish`. *Consequence*: an installation must place `dsh-cua-windows.exe` under
   `<root>/native/bin/win-<arch>/` or set the variable; a missing helper fails activation with DSH's
   own text (`ENOENT: no such file or directory, access '<path>'`, code ENOENT).
2. **Named pipe**: Node dials `net.Socket#connect(path)`; Go opens the pipe with `CreateFile`
   (`FILE_FLAG_OVERLAPPED`, busy instances retried) wrapped in `os.NewFile`, and off Windows dials the
   same Unix-domain socket Node would. *Consequence*: same bytes; connection failures keep Node's text
   (`connect ENOENT <path>`) and code.
3. **Connection admission is synchronous in Go**: `ConnectWindowsPipe` returns the dial failure instead
   of a rejected `connected` promise, and the stream is a `WindowsStream` with `Destroy(err)` instead of a
   Node socket's `error`/`close` events. *Consequence*: none on the wire; the same failures reach the
   client with the same codes.
4. **Readiness schema failures** (DSH's zod rejection of a `ready` frame with missing/typed-wrong
   members) are reported as `NATIVE_IO: Invalid readiness frame: <member issue>` rather than zod's JSON
   issue list. Malformed JSON, invalid UTF-8, oversized frames and identity mismatches keep DSH's exact
   codes and texts. *Consequence*: only the diagnostic wording of that one schema case differs.
5. **Concurrency**: the helper lease, each Agent connection and runtime disposal run on goroutines with
   mutex-guarded phase state; DSH's synchronous checks (for example "is the lease ended?" before replacing
   it) are made under one lock so a lease is never replaced without being joined. Two WSL bridges started
   together may be accepted by the helper in either order (DSH's event loop orders them); each Agent still
   keeps its own pipe. *Consequence*: identical results; the helper's per-connection numbering may differ
   between Agents started at the same moment.
6. **Exception-log idempotence**: DSH marks an error with a private symbol once the log tail is appended;
   Go recognizes the appended `Windows CUA exception log (` marker. *Consequence*: none.
7. **WSL helper cache** uses the ported atomic-write helper and Node-style fs error texts.
   *Consequence*: identical content-addressed path and mismatch refusal.

## 未移植用例（非宿主行为 / 环境与测试机制）

- `desktop-runtime.spec.ts` — B (needs a Windows desktop and the signed helper via
  `DSH_CUA_DESKTOP_TEST_HELPER`/`_FIXTURE`; DSH skips it otherwise): real `getCapabilities`/`listApps`/
  `findApps`/`getActionSchema` replies, UIA permission attributes, `WINDOW_CHANGED`, UIA diff notifications.
  The host path those requests take is covered by `native_runtime_test.go`. *User-visible consequence*:
  helper-side answers are DSH's own C# behaviour and are not re-verified here.
- `desktop-tool.spec.ts` — B (real screenshots through the tool and attachment store on a Windows
  desktop). *Consequence*: image capture is the helper's; the host's screenshot admission is tested in
  `packages/experimental/cua`.
- `desktop-toggle-mouse.spec.ts` — B (real Windows input injection against a private fixture window).
  *Consequence*: held-input dispatch is DSH's helper behaviour; the host's held-input tracking is tested in
  `packages/experimental/cua`.
- `desktop-smoke.mjs` — B (manual desktop smoke script for a Windows session).
- `protocol.spec.ts` "keeps the C# admission schema current with the Windows generator" — B / not host:
  runs `native/generate-protocol.ts --check` over the C# sources, which Go does not ship (it consumes the
  built helper).
- Real named-pipe transport (`\\.\pipe\…`), WSL `powershell.exe`/`wslpath` interoperation and Windows
  application-control/helper signing — B: exercised only with fakes and Unix-domain sockets on Linux;
  `GOOS=windows go vet` checks the Windows build. *Consequence*: the first real Windows run is the
  verification of `pipe_windows.go`.
- `native/**` (C# sources, `protocol.schema.json`, solution files, README), `locale/**`, `icon.svg` —
  native helper and plugin-manager assets published by DSH, not host code.

## Tests

`go test -tags purego ./packages/experimental/cua-windows/` (also `-race`); cross-platform:
`GOOS=windows go vet -tags purego` and `GOOS=darwin go vet -tags purego`. `native_runtime_test.go` is
`!windows` (its helper fixture serves Unix-domain sockets).
