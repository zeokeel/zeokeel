status: done

# PARITY — packages/schedule/tool-schedule

DSH: `packages/schedule/tool-schedule` (`@deepseek-ai/dsh-tool-schedule` v0.2.3-alpha.3). Row registered
(`@deepseek-ai/dsh-tool-schedule` → `Plugin`，`name = "tool-schedule"`，`inject = ['tools','systemPrompt']`)。

## 文件对照

| DSH | Go | 说明 |
| --- | --- | --- |
| `src/index.ts` | `index.go` | `apply` → `Apply`（按 scope `ctx.inject(['schedule'])`）、四个工具、共享 guidance 段 `tool:schedule`/`TOOL_SCHEDULE`、`targetFor`、`runForCaller`、`modelTask`（隐藏 Host bookkeeping）、全部参数/输出 JSON Schema |
| `tests/tool-schedule.spec.ts` | `index_test.go` | 工具注册与 guidance、create 报告形状、declared code 直通、view/list/delete 流、delete 附字段拒绝、update/conflict、list 非法分页 |
| `tests/harness.ts` | `index_test.go` | `setup`：真 storage/domain/schedule + 真 tools/native registry + `agenttest` stub 作为调用者（DSH 用 `agentFor` 假 Agent） |

## 对外 Go API

- `PackageName`、`Name = "tool-schedule"`、`Plugin`、`Apply(ctx)`、`RegisterScheduleTools(ctx)`。
- 导出常量/描述：`ManagementAuthorization`（共享 section 原文）、`TitleHelp`、`RRuleHelp`、`TargetChoices`、
  `PatchFields`、`CallerErrors`/`CreateErrors`/`ListErrors`/`EditErrors`（错误码集合，与 DSH 同序）。

## 偏离

1. **工具注册落在 `Apply` 的 scope**：DSH `apply` 里 `ctx.inject(['schedule'], registerScheduleTools)`；
   Go 相同，测试里要对调用 Agent 的 scope 挂载（`Apply(agent.Ctx())`），否则工具只在 Global 层可见——
   与 DSH 一致的语义，这里记录以免误用。
2. **输出值改用 JSON shape**：`tools` 的输出校验器接受"平铺 Go JSON 形状"或 raw JSON，不接受结构体树。
   `reportTask` 因此返回 `jsonShape(modelTask)`（marshal→unmarshal），内容与 DSH 的 `JSON.stringify(value)`
   完全一致；`ListPageView.Items` 是 `[]any`。
3. **`ScheduleTiming` 构造**：DSH 直接写字面量；Go 用 `createTiming(rrule)`。字段与语义相同。
4. **`present` 卡片文本**：`GenericCallView{Title,Kind,RawInput}` 与 DSH `present()` 一致；`schedule_edit` 的
   title 依 action 在 `Delete/Edit scheduled task` 之间切换。

## 未移植

无。

本轮补齐 DSH `tests/tool-schedule.spec.ts` 余下的用例（`scope_test.go`，每条注释注明用例名）：
`registers the four tools only in the mounting Agent scope`（含 `isConcurrencySafe` 分类与
"无关 Agent 看不到"）、`unregisters every tool when the mounting scope is disposed`、
`renders one shared authorization instruction in ptc mode` 与
`keeps the RRULE example copyable as a quoted string in the PTC SDK`（用 `promptRuntime`
驱动的 PTC 根注册表）、`refuses every call dispatched without a caller Agent`、
`refuses every call from a registered delegated child whose scope mounts the tools`、
`rejects a target outside the model choices before the service runs`、
`lists one page of tasks from every Session`（含三种分页越界与未声明参数）、
`withholds failures that the tool does not declare`（声明码直通、其余 internal_error）、
`presents each call as a generic card`、`withholds storage failures and keeps the stored tasks`
（存储后端写失败注入，DSH 的 `MemoryMediaPool.failNextWrites`）。`mountToolSchedule` 的 Go 对等物是
`scope.CreateScope(ctx, agent)` + 在该 scope 里挂 `Plugin`。

仍有三个用例需要**真实 preset 名册**（`setupWithPreset`：`agentPresets.composedPreset` 返回
`research`、编辑者返回 `editor-preset`）：`reserves one new Session with the caller directory and
composed preset for new_once`、`preserves an omitted target and replaces an explicit target with
the editing Session context`、`targets a new Session per delivery for new, omitting creation values
the caller lacks`。Go 的 `agentpresetregistry.Key` 是具体类型 `*AgentPresetRegistry`（偏离 4 同族），
测试要真组一棵 preset 树；`targetFor` 的 cwd/preset 取值本身由 `schedule` 包的
`TestSubagentOwnership`/`targets_test.go` 与 `schedule_create` 的 `create.cwd` 断言覆盖，
缺的是这三条夹具式断言。

## 未移植（非宿主行为）

- TypeScript 类型断言、`InferArgs` 之类编译期类型。

## 验证

`gofmt -l` 干净；`CGO_ENABLED=0 go vet -tags purego` 干净；`go test -tags purego` 与 `-race` 全绿。