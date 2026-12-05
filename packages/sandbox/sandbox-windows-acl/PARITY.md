status: done

# PARITY — packages/sandbox/sandbox-windows-acl

DSH: `packages/sandbox/sandbox-windows-acl` (`@deepseek-ai/dsh-sandbox-windows-acl` v0.2.3-alpha.3).
Library package (no Loader row); consumed by `sandbox-local` (`packages/sandbox/sandbox-local/hidden.go`, `index.go`). koffi and the
lazy-require are replaced by direct `golang.org/x/sys/windows` calls (plus `NewProc` for
`CreateRestrictedToken`, `SetEntriesInAclW`, `InitializeAcl`, `AddMandatoryAce`,
`SetConsoleCtrlHandler`, `GetStartupInfoW`, which x/sys does not wrap). Process creation reuses
`packages/subprocess/win32-process` (`SpawnInheritedJobProcess`, `SpawnPipedProcess`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (options, constructor validation, types) + `index_windows.go` (Init/Spawn/Dispose); `platform_other.go` off Windows |
| `src/acl.ts` | `acl_walk.go` (pure: ACE walks, skip/label decisions, lock path), `grant_plan.go` (pure: the exact EXPLICIT_ACCESS_W / mandatory-label records), `acl_windows.go` (materializes the plan) |
| `src/token.ts` | `acl_walk.go` (`restrictingSidList`) + `token_windows.go` |
| `src/grant.ts` | `grant_windows.go` (`AclWriteGrant`); stub in `platform_other.go` |
| `src/ffi.ts` | `ffi.go` (pure: temp-path decode, CRT descriptor decode) + `ffi_windows.go` |
| `src/win32-abi.ts` | `abi.go` |
| `src/spawn.ts` | folded into `index_windows.go` (thin adapters over win32-process) |
| `src/path-boundary.ts` | `path_boundary.go` + `realpath_windows.go` / `realpath_other.go` |
| `src/workspace-sid.ts` | `workspace_sid.go` |
| `src/runner.ts` | `runner.go` (`RunnerMain`, arg parsing/validation) + `runner_windows.go` |
| `src/acl-skill.ts` | `acl_skill.go` (`RegisterAclDiagnosisSkill`; assets embedded) |
| `assets/diagnose-windows-sandbox-acl/**` | `assets/…` (verbatim copy, `go:embed`) |
| `tests/workspace-sid.spec.ts`, `path-boundary.spec.ts`, `acl-skill.spec.ts` | `sandbox_test.go` |
| `tests/ffi.spec.ts` (getTempPath, sameSidAt) | `sandbox_test.go` (pure decoders) |
| `tests/acl-failure-paths.spec.ts` (skip / label / ACL-walk decisions) | `sandbox_test.go` over crafted ACL bytes |
| `tests/token-failure-paths.spec.ts` (restricting lists) | `sandbox_test.go` |
| `tests/acl.spec.ts` / `grant.spec.ts` (the packed grant shape) | `grant_plan_test.go` + `testdata/grant-plan.golden` (entry order, modes, masks, inheritance, label policy) |
| `tests/index-failure-paths.spec.ts` (constructor, spawn preconditions) | `sandbox_test.go` |
| `tests/runner.spec.ts` (runner-side failures) | `sandbox_test.go` (`RunnerMain`) + `runner_plan_test.go` (SID pair, owned temp) |
| `tests/acl.spec.ts`/`grant.spec.ts`/`probe.spec.ts`/`runner.spec.ts` Windows-only halves | `acl_windows_test.go` (`//go:build windows`; run by `.github/workflows/windows-parity.yml`) |
| `verify/abi-probe.cpp` | not needed: x/sys struct layouts (`EXPLICIT_ACCESS`, `SIDAndAttributes`, `Tokenmandatorylabel`) |

## 平台或环境限制（B 类）：Windows 真机与真组合

Windows-only behaviour runs as `//go:build windows` tests in `acl_windows_test.go` on a Windows
runner (`.github/workflows/windows-parity.yml`, `CGO_ENABLED=0 -tags purego`). DSH drives the same
surfaces through koffi; these tests materialize real ACLs on real directories and confine real
children:

| DSH spec | Go Windows test (real Win32) |
| --- | --- |
| `tests/acl.spec.ts`, `tests/grant.spec.ts` — the packed grant shape against a LIVE descriptor | `TestGrantWriteMaterializesThePackedShape` (world `FILE_DELETE_CHILD` deny with `CONTAINER_INHERIT_ACE` BEFORE the capability `GRANT_MASK` allow with `SUB_CONTAINERS_AND_OBJECTS_INHERIT`, the Low `NO_WRITE_UP` label in the SACL, idempotent re-grant, revoke removing only the capability ACE and clearing the label) |
| `tests/grant-failure-paths.spec.ts` (add/dispose halves) | `TestAclWriteGrantKeepsStandingPathsAndRevokesTempOnDispose` (standing workspace ACE survives, revocable temp ACE revoked, unparsable SID fails closed) |
| `tests/probe.spec.ts`, `tests/index-failure-paths.spec.ts` — Init/Spawn confinement | `TestAclSandboxConfinesAWorkspaceWriteChild` (workspace and private-temp writes allowed, out-of-grant write denied with the child's "Access is denied", reads allowed, full-width exit code, `control pipe requires inherited stdio`), `TestAclSandboxReadOnlyModeDeniesEveryWrite` |
| `tests/runner.spec.ts` — argument validation, SID-pair contract, exit mirroring, `TMP`/`TEMP`, owned temp | `TestRunnerMainReportsItsFailures` (12 cases: every `windows-acl-run: <detail>` line with exit 127), `TestRunnerProcessMirrorsTheChildExitCodeAndRewritesTemp` (the real runner in its own process: `dsh-` owned temp created and removed, `TMP`/`TEMP` rewritten, exit code mirrored) |
| `tests/control.spec.ts` — fd-7 control carrier | partially: `TestSpawnInheritedJobProcessInheritsLiveStdioAndTheControlPipe` (win32-process) builds and forwards the CRT block; reading the payload on the child side is not asserted |

The seven Windows-only surfaces this section stands for (B 类：实现存在，只在 Windows 真机上可验证)：

1. 受限令牌构造（`CreateRestrictedToken` + 写限制 SID 列表）；
2. DACL 编辑与强制标签（`SetEntriesInAclW` / `InitializeAcl` / `AddMandatoryAce`）；
3. `LockFileEx` 的逐路径锁；
4. `Init` / `Spawn` / `Dispose` 的真句柄生命周期；
5. `AclWriteGrant` 的真描述符写入与撤销；
6. Windows runner 剩余半边（`SetConsoleCtrlHandler`、`TMP`/`TEMP` 重写、退出码镜像）；
7. DSH 的 Windows-only 行为套件本身（`acl_windows_test.go`）。

**用户可见后果：** 在 Linux/macOS 上 `sandbox-local` 的 `windows-acl` 策略按 DSH 文案拒绝
（"the Windows ACL sandbox requires Windows"），文件工具照常走 POSIX 沙箱；在 Windows 上这条策略
是唯一的写限制执行者，它的证据只能来自真机 —— 本机 Linux 已覆盖全部纯决策与 runner 契约
（`runner_plan_test.go`、`grant_plan_test.go` + golden）。

Split with the platform-neutral work: SID derivation and the `--write-sid`/`--temp-write-sid`
pair-matching plus runner-owned temp creation are exercised on **Linux** by `runner_plan_test.go`
(`planned`, `ownPrivateTempDir`, injected `mkdirTemp`); the grant/revoke shape, the
restricted-token construction, the DACL/label apply, the `LockFileEx` per-path lock and the
`SetConsoleCtrlHandler`/`TMP`/`TEMP`/exit-mirroring runner path need the Windows runner above.

**Status of the evidence:** `acl_windows_test.go` is new (2026-12-04) and passes
`GOOS=windows go vet` on Linux; it has **not yet run on a Windows host**. The first green
`windows-parity` run is the evidence; the workflow fails with `Windows assertion missing` if any of
the named tests does not run and PASS.

Still B (needs both a Windows host and sandbox-local's live composition): `tests/skill-composition.spec.ts`,
`tests/diagnose-script.spec.ts`, `tests/provider-chain.spec.ts` —— the acl diagnosis skill's provider
composition is covered on Linux by `sandbox_test.go`, the end-to-end script run is not. **User-visible
consequence on Linux/macOS:** the Windows sandbox (`sandbox-local`'s `windows-acl` strategy) is refused
with "the Windows ACL sandbox requires Windows"; the diagnosis skill's scripted end-to-end report is
verified only on a Windows runner. `verify/abi-probe.cpp` is not needed: the struct layouts come from
`x/sys/windows`.

### Grant shape golden

`grant_plan.go` is the single source for the records DSH packs inline: grantWrite's
`Deny(world, FILE_DELETE_CHILD, CONTAINER_INHERIT_ACE)` followed by
`Grant(capability, GRANT_MASK, SUB_CONTAINERS_AND_OBJECTS_INHERIT)` in ONE merge, revokeWrite's
`REVOKE_ACCESS` record, and buildLowLabelAcl's `SYSTEM_MANDATORY_LABEL_ACE`
(`NO_WRITE_UP`, `SUB_CONTAINERS_AND_OBJECTS_INHERIT`, ACL revision 2). `testdata/grant-plan.golden`
is the char-by-char sample transcribed from `src/acl.ts` + `src/win32-abi.ts`; the Windows path
consumes the same plan (`explicitAccessEntries`), so the golden pins what the merge actually packs
without a Windows host. `TestGrantWriteMergesTheDenyBeforeTheCapabilityGrant` additionally asserts
the deny inherits to containers only and that the grant mask excludes `WRITE_DAC`/`WRITE_OWNER`.

## Deviations

1. **Memory ownership.** SIDs come from `windows.StringToSid`/`CreateWellKnownSid` (Go heap)
   and `GetNamedSecurityInfo` returns a Go-heap copy (x/sys frees the native descriptor). DSH's
   `LocalFree` of SIDs and of the read descriptor — and their failure reports ("LocalFree …
   descriptor", "write SID", "Low label SID", "world SID", "init SID allocation") — do not exist.
   The label ACL and merged ACLs stay `LocalAlloc`'d native memory, freed and checked as in DSH.
2. **Errors.** Failures are returned, not thrown; `Win32Error` is win32-process's
   (`<API> failed (Win32 <code>): <detail>`). `AggregateError` keeps DSH's messages and exposes
   `Unwrap() []error`. GetLastError after a successful-but-null result is best effort in Go.
3. **API shape.** `tempDir?: string | null` is `TempDirOption` (zero = undefined,
   `NoTempDir()`, `PrivateTempDir(p)`); `manageDacls` is `*bool`; `writeSid` absent is `""`.
   `Spawn` takes `ControlFileDescriptor int` (7) and resolves the handle from the CRT block this
   process inherited (DSH: `uv_get_osfhandle`). Exit codes are `uint32`.
4. **Off Windows** `Init`/`Spawn`/`NewAclWriteGrant`/the runner fail with "the Windows ACL sandbox
   requires Windows" after the same platform-neutral validation (DSH fails loading koffi).
5. **Runner entry.** DSH's prefix is `[node, lib/runner.js]`; the Go runner is
   `RunnerMain(argv, stderr) int`, wired by `packages/sandbox/sandbox-local/hidden.go` as the hidden
   subcommand `__dsh-windows-acl-run` (the argv prefix the sandbox-local port chose). The owned temp
   dir is `os.MkdirTemp(temp, "dsh-")` (random suffix differs from Node's 6 chars).
6. **ACL walks** read a byte view bounded by the ACL's `AclSize`; a SID that would run past it
   reads as "no match" (DSH reads whatever memory follows).
7. **acl-skill** writes the embedded assets (DSH copies from the package directory); the
   provider and the resource directory are two fiber effects disposed provider-first, like DSH's
   generator effect.

## 未移植

无。宿主行为已全部移植；余项都是"只在 Windows 真机上可验证"的环境限制（见上节）与
`verify/abi-probe.cpp` 这类 DSH 自家的 C++ ABI 夹具（Go 由 `abi_contract_test.go` /
`abi_windows_test.go` 钉住），不是能力缺口。
