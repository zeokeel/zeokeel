status: done

# PARITY — packages/team/agent-team

DSH: `packages/team/agent-team` (`@deepseek-ai/dsh-agent-team` v0.2.3-alpha.3). Loader row →
`&Plugin{}` (name `agentTeams`, inject `agents`, `sessions`, `sessionPersistence`,
`sessionProjections`, `subagents`): registers the `agentTeam` session projection (stateVersion 7,
wire view `{enabled, tasks, failure?}`), provides `ctx.agentTeams`, and registers the one Remote
method `agentTeams/setEnabled` (`{agentId, enabled}` + trailing cancellation signal, void result).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`Plugin`, `TeamService`, `Config`, `ConfigSchema`, `SetEnabled`, task methods, Remote registration) |
| `src/types.ts` | `types.go` (identities, snapshots, views, projection, requests, event payloads) |
| `src/error.ts` | `error.go` (`TeamError` + stable codes) |
| `src/validation.ts` | `validation.go` (`requiredText`, `writeScope`) |
| `src/task-graph.ts` | `task_graph.go` (`AssertTaskGraphCandidate`) |
| `src/task-view.ts` | `task_view.go` (`TaskReady`, `ProjectTaskView`) |
| `src/projection.ts` | `projection.go` (state, strict decode, fold, wire view, definition) |
| `src/journal.ts` | `journal.go` (`TeamJournal`, per-Lead FIFO transactions, append+flush) |
| `src/task-board.ts` | `task_board.go` (`TeamTaskBoard`: limits, authorization, transitions) |
| `src/client.ts` | — (browser re-exports; not ported) |
| `tests/*.spec.ts` | `projection_test.go`, `board_test.go`, `e2e_test.go` |

## Deviations

1. Brands are identity: `TeamId = SessionId`, `TeamTaskId`/`TeamMessageId = string` with
   `NewTeamID`/`NewTeamTaskID`/`NewTeamMessageID` constructors (DSH `brandString`).
2. DSH represents the optional saved selection as `enabled?: boolean`; Go carries
   `Enabled bool` + `EnabledSet bool` so "never selected" stays distinct from `false`, and
   `MarshalJSON` writes the persisted row in DSH member order
   (`inheritedEventCount`, `id`, `tasks`, `nextTaskNumber`, `enabled?`, `failure?`).
3. The client-view identity cache (DSH `WeakMap` keyed by the `tasks` array) is a per-state
   holder compared on the tasks slice identity + length and the configured `enabled`; the
   observable behavior (a stable view while tasks and mode are unchanged, a rebuild on a failure
   state) is the same.
4. The `signal` parameter is `context.Context`; an already-cancelled signal returns
   `context.Canceled` (DSH rethrows the abort reason). Task mutations are serialized per Lead by a
   FIFO queue of mutex holders keyed by the root Session id.
5. `ctx.subagents.rootOf(...)` throws `SubagentError UNAUTHORIZED` for a Session that is not a live
   tree member; Go propagates that error unchanged, which is how `TEAM_TASK_UNAUTHORIZED`-adjacent
   authority checks (`listTasks` on a forged Agent) keep DSH's `UNAUTHORIZED` code.
6. `TeamTaskID` string comparison replaces DSH's branded `===`; the projection selector compares
   `teamId` as a string, exactly as DSH does.
7. `models`: none — the Team domain has no model call.
8. Checkpoint `stateSchema` strictness is hand-written (encoding/json + unknown-member rejection)
   because Go has no zod; the accepted/rejected shapes and the `persisted Agent Teams <type>
   payload is invalid` messages are DSH's.

## 未移植

（空）

## 未移植（非宿主行为）

- `src/client.ts`：浏览器端类型重导出（前端用 DSH 已发布产物）。
- `tests/built-lib.e2e.ts`、`tests/session-mode-fixture.ts`、`tests/test-session-query.ts`、
  `tests/historical-records-fixture.ts`、`tests/enable-team-fixture.ts`：测试夹具/构建产物检查。
- `tests/team.spec.ts` 中依赖 `vi.spyOn` 的重入交错用例（在 `flush`/`listDescendants` 中途挂起
  并改变模式）没有逐条以 Go 形式复刻；对应的"入队操作在开始执行时读取当前模式、已准入操作
  执行完"语义由 `transact` 队列 + `state()` 在操作开始时读取保证，并有并发提交用例覆盖。
- `tests/team.spec.ts` 的 commands 行检查（`ctx.commands.list` 里没有 `team` 命令）：本包不注册
  任何 command，Go 侧无需断言。