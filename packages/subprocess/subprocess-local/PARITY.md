status: done

# PARITY — packages/subprocess/subprocess-local

DSH: `packages/subprocess/subprocess-local` (`@deepseek-ai/dsh-subprocess-local` v0.2.3-alpha.3).
Loader row: profile `bundle/base` id `subprocess` → `registry` name `@deepseek-ai/dsh-subprocess-local`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `package.go`, `index.go` |
| `src/spawn.ts` | `spawn.go`, `spawn_unix.go`, `spawn_windows.go`, `promise.go` |
| `src/output.ts` | `output.go`, `utf8.go` |
| `src/managed-owner.ts` | `managed_owner.go` |
| `src/control-spawn.ts` | `control_spawn.go` |
| `src/runner-launch.ts` (env/PATH parts) | `runner_launch.go` |
| `src/windows-job.ts` | `windows_job_windows.go`, `windows_job_other.go` |
| `src/process-inspector.ts` | `process_inspector*.go` |
| `src/windows-inspector.ts` | `windows_inspector*.go` |
| `src/shell-activity.ts` | `shell_activity.go` |
| `src/terminal.ts` | `terminal.go`, `pty_unix.go`, `pty_windows.go` |
| `src/runner-protocol.ts` (Linux launch files only) | `linux_launch_files.go` |
| `src/linux-scope-selector.ts` | `linux_scope_selector.go` |
| `src/linux-scope.ts` | `linux_scope.go`, `linux_scope_native_linux.go` (+ `linux_scope_bootstrap_other.go`) |
| `src/linux-execve.ts`, `src/spawn-runner.ts` (`runLinux`/`execLinuxTarget`/`execLinuxFile`) | `linux_scope_bootstrap_linux.go` |
| `src/runner-protocol.ts` (Windows IPC), `src/spawn-runner.ts` (Windows Job runner), `src/bin.ts` | — (skipped, see 1) |
| `tests/spawn.spec.ts` (env, stdin, stdio, signals, tree cleanup, bounded waits, injected platform/owner seams) | `spawn_injected_test.go`, `spawn_posix_test.go`, `output_test.go` |
| `tests/shell-activity-files.spec.ts` (record freshness, unsupported launches, zsh ZDOTDIR, private files) | `shell_activity_test.go` |
| `tests/terminal.spec.ts` (PTY transport, resize, foreground, signals, termination tiers, host exit, backpressure, activity) | `terminal_handle_test.go` (injected pty + inspector), `terminal_posix_test.go` (real PTY) |
| `tests/linux-scope-selector.spec.ts` (probe triggers, cached verdicts, manager confirmation) | `linux_scope_test.go` (`TestScopeSelector*`) |
| `tests/linux-scope.spec.ts` (scope launch, task counting, empty-range release, kill failures, startup errors) | `linux_scope_test.go` (owner/unit cases), `linux_scope_e2e_test.go` (real `systemd-run --user --scope`) |
| `tests/linux-execve.spec.ts` (descriptor flags, argv/env restoration, PATH search) | `linux_scope_e2e_test.go` (argv literal, env, cwd, cgroup; the execve-only branches run inside the bootstrap) |
| `tests/process-exit.spec.ts`, `tests/control.spec.ts`, `tests/shell-activity.spec.ts` | `spawn_unix_test.go`, `terminal_posix_test.go`, `service_test.go` |
| `tests/process-inspector.spec.ts` (Linux + macOS tables, stdin-wait claims, group liveness, dispatch) | `inspector_probe_test.go`, `inspector_test.go`, `inspector_mac_test.go` |
| `tests/windows-inspector.spec.ts` (injected internals) | `windows_inspector_portable_test.go` |
| `tests/spawn-runner.spec.ts` (resolveWindowsExecutable only) | `inspector_test.go` |

## Deviations

1. **No private Node runner.** DSH launches Windows Job processes through a separate Node runner
   process over IPC; Go creates the kill-on-close Job in-process (win32-process). Runner protocol,
   `bin.ts`, and their specs are dropped.
2. **Linux user-systemd scope: aligned (2026-12-04).** Linux selects the transient user scope exactly
   as DSH does — `LinuxScopeSelector` over the same four probes (`probeLinuxNative`: literal-argv
   `systemd-run --user --scope` attempt plus the deep bootstrap check; `linuxManagerListener` over
   `/proc/net/unix`; `confirmLinuxManager`; `systemdRunIdentity`), the same decision reasons
   (`probe-available`/`manager-confirmed`/`probe-unavailable`/`manager-unconfirmed`/`no-listener`/
   `same-listener`), the same four probe triggers (`first`, `scope-not-started`, `new-listener`,
   `launcher-changed`), and the same per-launch manager confirmation before every launch under a
   positive verdict. `systemd-run --user --scope --quiet --collect [--expand-environment=no]
   --unit=… -- <bootstrap> -- <argv>` starts each ordinary spawn *and* each terminal, and
   `SystemdScopeOwner` owns the range with `systemctl --user kill --kill-who=all`, the
   `TasksCurrent` parse/poll/backoff, the empty-range `systemctl stop` release, the direct-process
   fallback while establishment is pending, and the host-exit KILL — all with DSH's state machine.
   A failed launch falls back on the next selection only through DSH's own route: the bootstrap that
   exits before consuming its request surfaces `LinuxScopeNotStartedError`, which
   `scopeStartRecorder` records as `ScopeNotStarted(generation)` (a superseded generation is
   ignored) while that outcome is published — Go has no microtask ordering, so the verdict is
   applied inside settlement (the promise's pre-settle observer) to hold the ordering DSH gets from
   attaching `done.catch` at spawn, before any observer of the outcome resumes; an unconfirmable
   manager falls back for that launch only (`manager-unconfirmed`); the
   weaker-containment warning is still issued once when the verdict is a fallback.
   Two Go-only mechanisms replace DSH's private Node runner (deviation 1), and neither changes the
   observable contract: the bootstrap is this executable's reserved `__subprocess-scope-bootstrap
   <launch-request.json> -- <argv>` subcommand (dispatched at this package's `init` —
   `scope_bootstrap_init_linux.go` — so, like DSH's standalone runner, it works from every binary that
   can spawn, including other packages' test binaries; `apps/cli`, `apps/desktop` and `TestMain` keep
   their explicit dispatch; a startup-error revived from the record is a `RunnerError` whose Node `code`
   reaches `subprocess.SpawnErrno`, so `subprocessSpawnFailure` classifies ENOENT/EACCES exactly as DSH
   reads `error.code`) instead of `[node, lib/runner.js]` with the locator in the private
   `DSH_SUBPROCESS_RUNNER` environment variable, and `syscall.Exec` + `fcntl` replace the koffi
   `execve` binding. Everything else is DSH's: the 0700/0600 launch directory and one-shot request
   (`linux_launch_files.go`, strict key/`pipeFds`/`control` validation), the startup-error record
   (`{name,message,code?,syscall?,path?}`) beside it, `FD_CLOEXEC` clearing on fds 0–2 (+7 for a
   control channel), `O_NONBLOCK` clearing only on child-owned pipes, cwd/PATH restoration
   (`/bin/sh` retry on `ENOEXEC`), exit code 127 on a bootstrap failure, and the unit stems
   `dsh-subprocess-<pid>-<hex>` / `dsh-terminal-<pid>-<hex>`.
   One deliberate Go-side difference, matching this port's existing spawn path: an empty `cwd`
   keeps the inherited working directory instead of failing (`os/exec` `Dir: ""`), so a spec that
   the fallback accepts cannot fail only under the scope. Verified on this host (systemd 257) by
   `linux_scope_e2e_test.go`, which skips with an explicit "environment does not support a
   user-systemd scope" reason where no user manager exists.
3. **No host-exit hook.** Node's `process.on('exit')` sweep becomes exported
   `TerminateForHostExit()` and `RemoveEmptySpillDir()` (called on plugin dispose).
4. Control channel (`stdio.control: 'pipe'`) works on POSIX and the Windows Job path; the Windows
   os/exec fallback rejects it.
5. node-pty replaced by `creack/pty` (POSIX) / ConPTY (Windows). Terminal output ends at most 100 ms
   after the shell exits (node-pty end-of-stream timing).
6. `readFrom` → `ReadFromByte` (see the subprocess seam).
7. Windows-only specs (`native-windows`, `native-containment`, `windows-job`) and the Toolhelp32 /
   OpenProcess halves of `windows-inspector` are not ported; Windows code is `GOOS=windows go vet`
   clean only (needs a Windows real machine). The Windows *decision* logic is tested on Linux through
   the injectable internals (`windows_inspector_portable_test.go`).
8. A supplied stdin stream is an os.Pipe (FIFO) where Node's `spawn` hands fd 0 an AF_UNIX socket.
   No POSIX shell program can observe the difference, but the pre-seam type test
   (`test -c /dev/stdin`, `test -S /dev/stdin`) is expressible only for the ignored case
   (`TestGivesFdZeroThePreSeamShape`); the supplied case asserts the FIFO shape instead.
9. Spill filesystem failures reach the collector through a two-method seam (`spillStore`), because
   DSH injects the same faults with `vi.spyOn` on `node:fs`. The default is the real filesystem and
   no public API changes.
10. **The per-process spill directory is removed on teardown, not at process exit.** DSH creates a
    private `dsh-subprocess-*` directory under the OS tmpdir and removes it at a
    JavaScript-observable exit; Go has no exit hook, so the runtime's own cleanup effect calls
    `RemoveEmptySpillDir()` when its `subprocess` service is disposed, and the host's shutdown path
    calls it too. A process that dies before disposing (SIGKILL, a test binary that exits early)
    leaves an empty directory behind. Pinned by
    `TestRuntimeTeardownRemovesThePerProcessSpillDirectory`, and this package's `TestMain` removes
    the directory after the suite so the test binary itself never leaves one.

## Fixes found while completing the specs (2026-12-03, second pass)

1. **A failed spill close leaked its descriptor.** `discardSpill` dropped the handle even when
   `Close` failed, while DSH retains `spillFd` so `seal()` retries the failed close. The handle is
   now retained (path already withdrawn) and `seal()` retries it
   (`TestContainsCleanupFailuresWhileDisablingAnOversizeSpill`).
2. **A panicking managed-owner release could take the host down.** DSH contains a throwing
   `cleanup()` with `void done.finally(...).catch(...)`; the Go port called it bare from a goroutine,
   where a panic is fatal. Both the ordinary handle and the terminal handle now run it through
   `containOwnerCleanup` (`TestContainsAManagedOwnerCleanupFailureAfterSettlement`).

## Second pass coverage (2026-12-03)

59 new cases, all running on Linux against real processes/fakes where DSH does the same:

- Spill/背压: cap-exact output is not truncated and does not spill; ENOTDIR on open; ENOSPC on
  append withdraws the spill; an EEXIST open unlinks nothing; cleanup failures while disabling an
  oversize spill; a failed final close keeps the tail and drops the path.
- Spawn: independent stdout/stderr caps; the pipe-drain bound while a descendant holds a collected
  pipe; escalation cancelled when the range vanishes first; group liveness (live → absent);
  `KillGroup`/`taskkill` containment for unpublished pids; one stderr line for a bare spawn whose
  spill directory is gone; fd-0 pre-seam shape; a late range rejection after an aborted wait;
  a panicking owner release.
- Terminal handle: early exit wait pending through descendant cleanup; same-session descendant
  forked while the shell handles TERM; rescan during TERM; no adoption without a verified root
  identity or after pid recycling; retained descendant after reparenting; escalation-ignoring shell;
  process races while reporting survivors; ownership retained while /proc is unreadable; managed
  range waiting for the node-pty exit event / rejecting without it / Aggregating two failed
  observations; outcome-conversion failure still cleaning once; host exit routing straight to KILL;
  the activity idle gates (completeness, foreground, identity, background members, quiescence) and
  unverified root identities; output not resumed after exit; Windows taskkill tiers, surviving
  shell, skip-after-exit, bare kill without identity, SIGTERM foreground routing.
- Service: one terminal cleanup failure reported unwrapped, several aggregated, failed targets
  retained for host exit, a settled process leaving the live set, a spawn failure racing teardown,
  and no control channel on an ordinary spawn.
- Inspector: macOS `ps` foreground/tree/cycle/incomplete-table/identity-fenced signalling and no
  stdin-wait claim; Linux no-stdin-claim without the table, known-member recheck before
  enumeration, unobservable `/proc` failing closed, zombie-only group quiescence, platform dispatch.
- Shell activity: record freshness/foreign-pid/malformed records and revision advance on input;
  unsupported launches untouched; unset and quoted ZDOTDIR; private files removed on disposal;
  an unusable temporary directory propagating its error.

## Linux scope coverage (2026-12-04)

`linux_scope_test.go` (no user manager needed) and `linux_scope_e2e_test.go` (real user manager,
skipped with an explicit environment reason when absent):

- Selector: first probe → cached `manager-confirmed`, launcher replacement → `launcher-changed`,
  failed probe → `same-listener`/`no-listener`/`new-listener`, unconfirmable manager →
  `manager-unconfirmed` for that launch only, `scope-not-started` re-probe with a superseded
  generation ignored (and no generation on fallback verdicts, as in DSH).
- Launch files: 0700 directory + 0600 request, strict `cwd`/`env`/`pipeFds`/`control` validation
  (six rejections), one-shot consumption, 0600 startup error round trip, cleanup of only the owned
  paths, foreign locators rejected.
- Startup outcome: a published startup error wins; an unconsumed request is
  `LinuxScopeNotStartedError` with DSH's text; a termination this launch requested keeps the
  observed signal; a consumed request is an ordinary outcome.
- Owner: `kill --kill-who=all --signal=…` argv, no direct signalling for an established range,
  empty-range `systemctl stop` release, `TasksCurrent`/`LoadState`/`ActiveState` strict parsing
  (malformed/duplicate/incomplete/`[not set]`/non-numeric), a failed kill reported with DSH's
  diagnostic while a missing unit is not a failure, owner cleanup on settlement.
- Not-started verdict ordering (`linux_scope_verdict_test.go`, scripted `systemd-run`/`systemctl`,
  no user manager needed): a launch that never started its target records its verdict before its
  outcome is observable, so the next launch probes (`scope-not-started`, generation +1) while a
  launch that did start its payload leaves the verdict alone (the following selection stays
  `manager-confirmed` on the same generation).
- Real scope (systemd 257, `/run/user/0`): target argv stays literal (`val$HOME`),
  cwd/env restored, the target's own `/proc/self/cgroup` names `dsh-subprocess-….scope`;
  `SIGTERM`/`SIGKILL` payloads surface as Node's `(code null, signal)`; a `setsid` escapee keeps the
  managed range non-empty (`WaitForExit` false) and `Terminate` reaps it through the cgroup; a
  bootstrap that never consumes its request is a not-started error and the next launch probes again
  (`scope-not-started`, generation 2); a terminal target's cgroup names `dsh-terminal-….scope`; with
  no reachable user manager the provider falls back with no scope decision at all.

## 环境限制与产品决定（非能力缺口）

**A 类（纯测试缺口）= 0**：原先列在这里的三条已补齐，行为全部可在 Linux 上注入验证：

- `terminal.spec.ts` 的 `process-table read amplification` 由
  `TestMacForegroundInspectionReadsTheProcessTableOnce` 覆盖：DSH 数的是 `snapshot()` 捕获次数，Go 侧用注入的
  `ProcessInspectorInternals.Exec` 数 `/bin/ps` 表读取——一次前台巡检恒为 1 次（0/2/10 个后代结果相同）。DSH 在构造
  handle 时也读一次表，spec 在构造后清零计数器，Go 测试同样对齐。
- `shell-activity-files.spec.ts` 的「写启动文件失败时删除已分配的私有目录」由
  `TestPrepareShellActivityRemovesItsPrivateDirectoryWhenAStartupFileFails` 覆盖（注入 `writeStartupFile` 失败，
  bash 与 zsh 两条路径，断言临时根目录无残留）。
- `spawn.spec.ts` 的 EPERM group-probe 分支由 `TestGroupProbeVerdictsIncludeTheEPERMBranch` 覆盖：
  `classifyGroupProbe` 对 nil / ESRCH / EPERM / 包裹的 EPERM / 其它错误给出与 DSH 相同的 alive+definite 判定
  （root 测试机造不出别人的进程组）。

以下是**环境限制（B）**与**产品决定（C）**，不是能力缺口：

1. **B — Windows 真机**：`native-windows.spec.ts`(5)、`native-containment.spec.ts`(4)、`windows-job.spec.ts`(22)，以及
   `windows-inspector.spec.ts` 里 Toolhelp32/OpenProcess/默认 taskkill 的一半（10）。用户可见后果：Windows 上的作业对象
   包含、ConPTY 与受限令牌启动只有 `GOOS=windows` 交叉 vet / `go test -c` 证据（D24：CI 在 Linux），Windows 专属缺陷
   没有回归网；Linux/macOS 的全部行为在同一次测试运行里被真跑。
2. **C — 无私有 Node 运行器**：`spawn-runner.spec.ts`（除 `resolveWindowsExecutable`）与
   `tests/spawn-runner-built.e2e.ts`。DSH 把 spawn 交给私有 Node 运行器进程；Go 在进程内完成同样的包含（Linux 走
   user-systemd scope + 引导子命令，darwin/其它 unix 走 setsid，Windows 走进程内作业对象）。用户可见后果：本构建不产生
   `DSH_SUBPROCESS_RUNNER` 契约，`ssh/ssh-helper-runtime` 的 runner 选择项在此不可达（`node-script` 部署仍可用），
   进程包含强度不变（见「Linux user-systemd scope」）。
3. **C — JS 语言语义**：`local.spec.ts` 的 host-exit finalizer 顺序（`process.on('exit')` 监听器位置）与 node-pty 惰性
   require；`spawn.spec.ts` 的「非 Error 的 managed direct 拒绝」与 `Object` 形状的环境。Go 只有 `error`、没有
   `undefined`，宿主退出收尾是 `HostExitFinalizers` 的固定顺序。用户可见后果：错误文本与分类相同，没有 JS 调用方
   可观察的时序；node-pty 换成 creack/pty/ConPTY（偏差 5）。
4. **C — 内核作用域**：`local.spec.ts` 的重复服务拒绝。DSH 的 cordis 一个 Context 只能有一个 `SubprocessRuntime`；
   Go 内核给每个插件 fiber 自己的服务作用域，第二个 provider 静默加载、第一个继续应答（`root.Get` 仍返回它）。属内核行为
   （HANDOFF D18，需 owner 批准），不在本包修。用户可见后果：同一 Host 挂两个 subprocess 实现时不报错，先加载者胜。

## Fixes found while completing the specs (2026-12-03, first pass)

1. **Terminal teardown reported a phantom survivor.** `Running()` was published only after the
   bounded output drain, so `Terminate()` could observe a shell that had already exited and return
   `terminal cleanup failed; surviving pid: <pid>`. DSH sets `exited` in its `onExit` handler and
   drains output separately; `exited` is now set at the exit event, with the drain + `output.end()`
   after it. Regression: `TestTerminalTerminateEscalatesToKILLAfterTheTrappedTERMGrace`,
   `TestRealTerminalTerminateKillsTheWholeSession`.
2. **PTY backpressure honored only whole chunks.** The high-water check ran before appending, so one
   oversized read bypassed the mark; node-pty pauses once the buffer is full, so the check now runs
   after the append (still the same 16 KiB bound).
3. **Pre-aborted spawn text.** A plain cancellation leaked Go's `context canceled` where DSH renders
   its `aborted` fallback; `context.Canceled` now maps to `aborted`
   (`TestReportsAPreAbortedSpawnAsAbortError`).
4. **`/proc/<pid>/task/<tid>/syscall` arguments are full 64-bit values (Go 特性，兼容).** DSH
   parses the six argument fields as JS Numbers and drops the whole line when any exceeds 2^53-1
   (`Number.isSafeInteger`). Slots a syscall does not use carry stale register values: a CI runner
   showed pwsh blocked in `read(0)` with `0xffffffffffffff58` in the fourth slot, so DSH's bound
   turned a real stdin wait into `inferred_idle`. Go parses `uint64` and rejects only an
   unparsable field (`TestReadSyscallParsesOnlyRunnableBlockedStates`); an address beyond the
   readable range simply fails the `/proc/<pid>/mem` read. User-visible effect: more commands settle
   on `stdin_read` (the prompt) instead of the idle fallback — both are existing settle reasons, so
   the wire and the frontend are unchanged. The readiness probe stays table-tested per kernel
   family (`TestSyscallWaitsOnStdinAcrossTheKernelFamilies`,
   `TestLinuxInspectorReadsTheForegroundGroupAndStdinWaiters`).
5. **A starting systemd scope was read as an exited range.** `systemd-run --scope` registers the
   transient unit as `LoadState=loaded ActiveState=inactive` for a moment before starting it
   (observed on this host by polling `systemctl --user show` during launch). DSH's `rangeActive`
   marks the owner established and returns "exited" for any loaded/inactive unit, so a
   `WaitForExit` poll landing in that window stopped the owner before its payload ran; the
   following `Terminate` was then dropped and the payload ran to completion (subagent-acp's
   "EOF-deaf child" tier waited out its 60 s sleep). Go keeps the range active while establishment
   is pending, systemd-run is alive and the launch request is unconsumed — the same "still placing
   its payload" rule DSH's `absentUnit`/`emptyRange` already apply. Regression:
   `TestScopeOwnerKeepsAStartingScopeActive`. User-visible effect: cancelling a just-started
   command now terminates it instead of occasionally leaving it to run out.

## Timeout, cancellation, and cleanup coverage

The seam owns no timer of its own (DSH: callers own deadlines and classification); what it owns is
tested: abort before spawn (`AbortError` with DSH's text), abort mid-run (TERM then KILL after grace),
`Terminate` idempotence, TERM-trapping trees reclaimed at the KILL tier, detached-group grandchild
cleanup, bounded `WaitForExit` returning false while a survivor lives, whole-range quiescence during
service disposal, and the bounded pipe-drain settle after the leader exits.

8. **Duplicate-service detection is kernel-scoped.** DSH's `local.spec.ts` pins that loading a second
   `SubprocessRuntime` implementation throws (cordis' one-service-per-context rule). The Go kernel
   gives each plugin fiber its own service scope, so a second provider loads silently and the first
   keeps answering (`root.Get` still returns it). Not worked around here: changing the kernel needs
   the owner's approval (HANDOFF D18).

## Windows side of the seam

Everything above is verified on Linux. The Windows paths (Job containment via win32-process, ConPTY,
restricted-token launches) compile and vet for `GOOS=windows` but need a Windows real machine;
`spawn_windows.go`, `windows_job_windows.go`, `windows_inspector_windows.go`, and `pty_windows.go`
carry no behavioural test yet.
