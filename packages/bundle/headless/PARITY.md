status: done

# PARITY — packages/bundle/headless

DSH: `packages/bundle/headless` (`@deepseek-ai/dsh-headless` v0.2.3-alpha.3). One-shot direct Agent
driver; the patch rides over dsh-base without Host, HTTP, or browser plugins.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`Plugin` runner: create/adopt Agent, drive to quiescence, stream reasoning, flush, print, exit) |
| `src/startup.ts` | `startup.go` (`StartupPlugin`, `StartupValues`, task/option grammar) |
| `src/json-stream.ts` | `json-stream.go` (`BoundJSONLine`, `ProjectJSONRun`, bounds) |
| `src/startup-internals.ts`, `src/runner-internals.ts` | `StartupHooks`, `IO`/`SetRunnerInternals` |
| `cordis.patch.yml` | `rows.go` (`Rows`, `DisabledRows`, `RowOverrides`, `PersonaPrefix`, sandbox constants) |
| `tests/startup.spec.ts` | `headless_test.go` command-line cases (task join, `--json`, `--session-id`, `--permission-mode`, `--approval-policy`, `--add-dir`, `-`, blank values, help, TTY requirement, JSON flag scan) |
| `tests/json-stream.spec.ts` | `headless_test.go` bound cases (string truncation, structured-field fallback, type-only fallback, tool-argument parsing) |
| `tests/headless.spec.ts` | `headless_spec_test.go` (the bench: real rows around a scripted Agent factory) + `headless_spec_cases_test.go` (every portable case) |
| `tests/terminal-failures.spec.ts` | `terminal_failures_test.go` (observable contract) + `headless_injected_failures_test.go` (the injected summary failures, using the Session append veto at the point DSH spies) |
| `src/json-stream.ts` usage accounting | `json_usage_test.go` (per-attempt stream samples summed per step; an attempt without a sample omits the total) |
| — | `TestProcessSmokeAnswersOneTask` / `TestProcessSmokeJSONStream`: a **real process** (this test binary re-executed as the headless host with a real LLM/session/loop/JSONL tree and a scripted model) run with `exec`, checked for the answer on stdout, the `--json` event stream, and the exit code |

## Exported surface

`Plugin` (runner row), `StartupPlugin` (startup row), `Config`/`ConfigSchema`,
`StartupValues`/`StartupKey`, `IO`/`RunnerInternals`/`SetRunnerInternals`, `ProjectJSONRun`,
`BoundJSONLine`, `BoundValue`, `MaxStringBytes`/`MaxEventBytes`, `Rows`/`DisabledRows`/`RowOverrides`,
`PersonaPrefix`/`PermissionModeEnv`/`DefaultPermissionMode`.

## True defects found while porting

- The runner goroutine used the activation context, which is only valid while `Activate` runs; under
  `-race` it could reach a subscription call while the fiber was already inactive ("cannot create
  effect on inactive context") and report that instead of the run's outcome. `Activate` now waits for
  the fiber to settle and hands `runOnce` the fiber's own context (found by the new terminal-failure
  tests).

## Deviations

1. **No commander.** The headless command is a `cmdline.Program`: it parses the task positional and
   the five options with DSH's validation texts, and reports help/rejections as `CommanderError`.
   Commander's `program.error` override (the `--json` error line) is an `onError` hook that writes the
   same bounded line to stdout before the rejection.
2. **`ctx.get('loader')?.await()`** has no Go counterpart: the Go Loader mounts entries synchronously,
   so there is no post-settlement work to join before creating the Agent.
3. **Session adoption** uses the persistence snapshot for existence + header checks (DSH observes the
   Session through `sessionQuery.observeSession` and reads its preset projection). To keep one
   mechanism, Go accepts a non-subagent Session whose `cwd` matches and whose recorded preset is empty
   (or absent), then re-checks after `agents.resume`, exactly DSH's double check. `sessionQuery` is
   therefore not injected.
4. **`--add-dir`** verifies the requested roots against the resolved `sandboxPolicy` for the created
   Session instead of reading `additionalWritableRoots` off the row config; a profile that does not
   grant them fails with DSH's text.
5. **`@json-stream` `assistant/attempt` usage accumulation** now mirrors DSH exactly: the attempt
   payload's stream is scanned for its last `usage` chunk (`streamUsage`) and summed with the
   committed message's usage; an attempt that reports none makes the step total unknowable and
   `step_end` omits it. (2026-12-03; the earlier note said the payload did not retain the stream —
   it does.)
6. **`sessions.flush(session)`** is `sessionPersistence`'s durable write (`SessionStore.Flush` needs
   the session and does not own the writer). The row injects `sessionPersistence` instead of
   `sessions` for that reason.
7. **Approval policy** is applied with `userapproval.SetApprovalPolicy(session, policy)` only when
   the approval service's `overrideOf` differs (the same check DSH performs).
8. **Spec bench.** `tests/headless.spec.ts` mounts a scripted Agent factory around real services;
   so does `headless_spec_test.go`: the Session store, projection registry, agent registry,
   default-model, approval, permission-presets, sandbox-policy and the preset registry (with a
   Loader) are the production rows, and only the Agent's behaviour is scripted. Two scripted
   seams stand in for DSH's `vi.spyOn`: `Session.AddAppendVeto` (a refused append) and the
   scripted Agent's own `agent/error` / `agent/assistant-stream` emissions (what the real loop
   emits). The bench's preset for the "auto" case is an ordinary preset because `auto` is a
   reserved integration name in the permission-presets row.

## 未移植

无（余下断言见"按产品决定不做/形状差异"一节：它们钉的是 DSH 的可替换服务或异步 Loader，
Go 侧对应物按偏离 2/3 不同，行为由各组件自己的用例覆盖）。

本轮补齐 `tests/headless.spec.ts` 的两条树观察用例（`headless_tree_work_test.go`，注释注明用例名）：
`waits for later child batches started after settlement wakes the parent`
（两批子工作分别在等待点释放，断言运行中不出输出、模型被唤醒两次、观察三次后才退出）与
`rechecks children after a parent turn completes during the child wait`
（第一次观察漏掉已释放的子工作，父轮在等待中又开一批，循环必须重新观察）。
DSH 靠 `ctx.provide('subagents', {waitForTreeWork})` 替换服务；Go 的键是具体
`*subagent.Runtime`，所以 runner 暴露了同一联合点的**仅测试缝** `treeWorkWait`（`index.go`，
生产恒为 nil，与 `session-persistence-jsonl` 的 seam 同一做法）。

## 剩余断言（形状差异 / 按产品决定不做）

- `waits for parent awakened between idle and child observation`：还需要真子代理树在
  `afterIdle`/`onWhenIdle` 之间启动并清理一次子工作（`subagents.startActivation` + provider 夹具）；
  循环本身的三段语义（wait → 观察 → 序列重查）已由上面两条用例固定。
- `abandons a run when the tree is disposed during Loader settlement`：Go 的 Loader 同步挂行
  （偏离 2），那个 settle 窗口不存在。
- `requires the Session query service …` 三例、`fails with the error that folding an interval
  event threw`：本构建按偏离 3 用 `sessionPersistence.Stat` 观察存储的 Session，fold 走
  `DecodeData` 的错误返回（D1），对应失败形状不可构造；preset 内容断言已由
  `PresetForSession` 的注册表投影覆盖。
- `terminal-failures.spec.ts` 的 `reports the cancelled turn when its plugin is disposed during a
  run`：本 bench 的脚本 Agent 作用域属于创建它的 context，处置 runner 行会一并移除 Agent 自己的
  fold 监听；生产 Agent 的作用域属于 agent loop，本 bench 不挂。

## 未移植（非宿主行为）

- `tests/headless.spec.ts` "validates config: the task and run options are optional" asserts the
  `Config` constructor's returned object; the Go analogue parses the same schemastery schema
  (`TestHeadlessValidatesConfigOptionals`).

## True defects found while porting

- An equal explicit approval override appended a second `approval/policy` event; DSH asks
  `approval.overrideOf` first and skips an equal policy. The runner now checks `OverrideOf`.
- The resume-time adoptability check ran before the task but not after `whenIdle`, so an overlay
  that selects an agent preset in that window was silently adopted as headless. The runner now
  re-checks the held Session before submitting the task (DSH's second `assertAdoptable`).
- Exact Session adoption never required the `agentPresets` registry, so a miscomposed profile
  lost the projection that proves the Session's current preset. Adoption now fails loud, with
  DSH's text.
- A storage failure from `sessionPersistence.Stat` was reported as "session does not exist",
  hiding a corrupt log. Only a nil snapshot is a missing identity; other errors propagate.
