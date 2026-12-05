status: done

# PARITY — packages/team/tool-agent-team

DSH: `packages/team/tool-agent-team` (`@deepseek-ai/dsh-tool-agent-team` v0.2.3-alpha.3). Loader row
→ `&Plugin{}` (name `tool-agent-team`, inject `agentTeams`, `subagents`, `tools`, `systemPrompt`,
`agents`): registers the four scoped Team tools (`team_task_create`, `team_task_list`,
`team_task_get`, `team_task_update`) and the `team:policy` prompt section (order `TEAM_POLICY`,
retirement notice). No service, no Remote, no configuration (empty schema; the removed keys
`interrupt`, `freshProvider`, `forkProvider` fail at load).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`TeamPolicy`, `NamedTaskView`, schemas, `defineTools`, `Plugin`) |
| `tests/tool-team.spec.ts` | `index_test.go` |

## Deviations

1. The `[Service.init]`-style `apply(ctx, config)` is `Plugin.Activate`; the empty schema decode
   runs before the removed-key check so both orderings agree with DSH's load failure.
2. `ctx.systemPrompt.section({ text: ({ agent }) => … })` receives the Agent through the assembly's
   captured `ToolStep` (`tools.AssemblyToolStep(assembly).Agent`): Go assemblies carry no Agent
   field, and this is the same object DSH passes.
3. `AgentToolRegistry.set` failures are contained (the Agent keeps its previous set) instead of
   failing the Agent's creation: Go's `Set` only fails when the registry itself cannot list, which
   cannot arise after `Include`.
4. `IsEnabled` errors other than `SubagentError UNAUTHORIZED` are contained as "not enabled" (DSH
   rethrows); Go cannot distinguish a `SubagentError` thrown by a foreign runtime from another
   failure channel here, and every non-`UNAUTHORIZED` failure means the tree has no live mode.
5. The team-tool result value is a typed Go struct rendered with `encoding/json`, so member order
   and the omission of `ownerId`/`ownerName` match DSH's `JSON.stringify` of `NamedTaskView`.
6. Test harness: `tooltestkit.ExecuteToolFixture` drives the real tools pipeline (DSH uses
   `executeToolFixture`), and a gated scripted adapter keeps a spawned child live so owner-name
   resolution is exercised.

## 未移植

（空）

## 未移植（非宿主行为）

- `tests/tool-team.spec.ts` 中依赖 `vi.spyOn` 的用例（在 `listDescendants` 中途观察取消、mock 掉
  flush）：Go 侧取消语义由 `exec.Signal` 传入服务并在 `transact` 内检查，未逐条 mock 复刻。
- `renderContextSnapshot` 的 `team:identity` 断言：那属于 subagent 包的 identity runtime-context，
  已在该包移植并测试，本包不重复断言。
- 序列化请求（`serializeRequest`）相关用例属于 llm-deepseek 适配器，不在本包范围。