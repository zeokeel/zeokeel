status: done

# PARITY — packages/subprocess/win32-process

DSH: `packages/subprocess/win32-process` (`@deepseek-ai/dsh-win32-process` v0.2.3-alpha.3).

| DSH file | Go file |
| --- | --- |
| `src/abi.ts`, `src/ffi.ts`, `src/koffi.ts` | `abi.go` + `golang.org/x/sys/windows` (no koffi) |
| `src/errors.ts` | `errors.go` (incl. `TrimSystemMessage`, DSH's `errorText` trim) |
| `src/process.ts` | `process_windows.go`, `quote.go` |
| `src/control-stdio.ts` | `control_stdio.go` |
| `src/index.ts` | `package.go` |
| `tests/quote.spec.ts`, `tests/ffi.spec.ts` (portable parts) | `win32process_test.go`, `portable_contract_test.go` |
| `tests/ffi.spec.ts` ABI table (portable half) | `abi_contract_test.go` (constants, offsets, flags) |
| `tests/ffi.spec.ts` ABI sizes / `tests/process.spec.ts` native parts | `abi_windows_test.go`, `process_windows_test.go` (`//go:build windows`; run by `.github/workflows/windows-parity.yml`, cross-vetted on Linux) |

## Deviations

1. FFI via koffi replaced by `x/sys/windows` syscalls. The behaviour is covered by
   `//go:build windows` tests that run on a Windows runner
   (`.github/workflows/windows-parity.yml`), not by mocked bindings.
2. Restricted-token spawning (`RestrictedProcessSpawnOptions`, `CreateProcessAsUser`) is implemented in
   `SpawnInheritedJobProcess` / `SpawnPipedProcess` and used by sandbox-windows-acl. The tests mint a
   restricted version of the caller's own primary token (`CreateRestrictedToken` +
   `DISABLE_MAX_PRIVILEGE`), the one shape `CreateProcessAsUserW` accepts without
   `SE_ASSIGNPRIMARYTOKEN`/`SE_INCREASE_QUOTA`; the write-restricted SID list belongs to
   sandbox-windows-acl's own suite.
3. Go-only addition: `PseudoConsoleProcess` (ConPTY) replaces node-pty for subprocess-local terminals.
4. `errorText` is not exported: it becomes the default detail of every `win32Failure`
   (`detail ?? errorText(...)`), so an API failure without a subject renders DSH's
   `<API> failed (Win32 <code>): <system text>` instead of dropping the system text.
5. `EncodeWindowsEnvironment` tie-breaks names that fold together by raw key. DSH keeps the
   JavaScript object's insertion order, which a Go map cannot reproduce; a Windows process
   environment cannot hold two names that differ only in case, so this only pins determinism for
   arbitrary data passed to the helper.
6. `STD_INPUT_HANDLE` / `STD_OUTPUT_HANDLE` / `STD_ERROR_HANDLE` and the two
   `FORMAT_MESSAGE_*` flags are not re-declared here: the Go call sites use
   `golang.org/x/sys/windows`, which exports the same values. `abi_contract_test.go` pins every
   constant this package does own against DSH's `abi.ts` table on every host.

## 平台或环境限制（B 类）：Windows runner 上的真 Win32

`portable_contract_test.go` covers the whole portable contract on every host: the quoting table and
its exact `CreateProcessW` command line, the UTF-16 environment block (order, double NUL, surrogate
pairs, `=C:` drive entries), the CRT descriptor table (counts, per-descriptor flags, `invalidHandle`
slots, the non-pipe control rejection), `TrimSystemMessage`, and the `Win32Error` message shape.
`abi_contract_test.go` pins the whole `abi.ts` constant table (flags, Win32 codes, Job record sizes
and offsets, `STARTINFOW`/`PROCESS_INFORMATION` sizes), the flag combinations a launch fills, the CRT
descriptor flags for every `GetFileType` answer, and the ECMAScript whitespace set `errorText` trims
— a wrong constant fails Linux CI instead of waiting for a Windows runner.

The Windows-only half runs as `//go:build windows` tests in `process_windows_test.go` on a Windows
runner (`.github/workflows/windows-parity.yml`, `CGO_ENABLED=0 -tags purego`). DSH injects mocked
koffi bindings; the Go port calls Win32 directly, so these tests spawn real children:

| DSH spec | Go Windows test (real Win32) |
| --- | --- |
| `tests/process.spec.ts` — suspended create, Job assign, resume, pipe EOF | `TestKillOnCloseJobEndsItsMembers`, `TestSpawnPipedProcessCapturesBothStreamsThroughEOF`, `TestSpawnInheritedJobProcessInheritsLiveStdioAndTheControlPipe` |
| `tests/ordinary-process.spec.ts` — current-token Job process, poll, Job accounting, terminate, checked close | `TestTerminateJobPollsAndAccountsForTheJobsMembers`, `TestCloseHandleCheckedReportsARealFailure` |
| `tests/process-failure-paths.spec.ts` — API name + numeric code on a real failure | `TestSpawnCurrentTokenJobProcessReportsARealCreateProcessFailure` (`CreateProcessW failed (Win32 2)` + `command:`/`cwd:` detail), `TestCloseHandleCheckedReportsARealFailure` (Win32 6) |
| `tests/ffi.spec.ts` native half — live struct layouts, `FormatMessageW` text | `TestAbiStructureLayoutsMatchTheVerifiedSizes`, `TestFormatMessageProducesTheExactWin32Text` |
| `tests/quote.spec.ts` native half — `CommandLineToArgvW` round-trip | `TestCommandLineToArgvWRoundTripsTheQuotedCommandLine` (shell32 in the loop) |
| CRT descriptor table over live handle types | `TestEncodeInheritedControlStdioReadsLiveHandleTypes` (FDEV/FPIPE flags, descriptor-7 slot, non-pipe rejection) |
| (Go-only) ConPTY, DSH gets this from node-pty | `TestConPtyRunsACommandAndResizes` |

**Status of the evidence:** these tests are new (2026-12-04) and pass `GOOS=windows go vet` on Linux;
they have **not yet run on a Windows host**. The first green `windows-parity` run is the evidence, and
the workflow fails with `Windows assertion missing` if any of the named tests does not run and PASS.

**用户可见后果：** 在 Linux/macOS 上本包只有 portable 半边（引号表、环境块、CRT 描述符表、常量表
全部每主机验证），`process_windows.go` 的 Win32 调用不参与构建；Windows 上的作业对象/管道/退出码/
受限令牌/ConPTY 行为需要真机证据，本机只做到 `GOOS=windows go vet` 干净。能力本身已实现，缺的是
一次真机绿。

## 未移植

无。宿主行为已全部移植；余项只有 koffi 槽位账本（Go 没有这个机制，见下节）与 DSH 自家的测试夹具
（非宿主行为，见末节）。

## 按产品决定不做（C 类）

- **`tests/process-allocation-failure.spec.ts`（5 例）· koffi 槽位账本。** DSH 用 koffi 在 JS 侧
  管一块固定大小的原生槽位表，"槽位耗尽 / 释放后复用"是它自己要断言的机制。Go 用 `x/sys/windows`
  + GC 直接调 Win32，没有槽位表可耗尽，也没有句柄泄漏面需要 JS 侧回收。
  **用户可见后果：无** —— 作业对象、管道、退出码、受限令牌与 ConPTY 行为逐项相同；差别只在
  "有没有一块 JS 侧的原生槽位表可以数"，而那是 DSH 实现手段的产物，不是用户能力。

## 未移植（非宿主行为）

- `tests/fixtures/console-state.ts`、`verify/abi-probe.cpp`：DSH 自家夹具与它的 C++ ABI probe
  （测试机制，本就不移植）。Go 的 ABI 由 `abi_contract_test.go` / `abi_windows_test.go` 钉住。
