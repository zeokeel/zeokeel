# WIRE-AUDIT：DSH ↔ ZeoKeel 线协议审计

> **生成物，勿手改。** 生成命令：`go run ./tools/wireaudit`（或 `make wire-audit`）。
> DSH 侧依据 `frontend/node_modules/@deepseek-ai/<pkg>/lib/typert.remote-client.js` 与 `typert.host.js`
> 里的 `createTypertRemoteInfo` 描述符（docs/PORTING.md §5 规定的线格式最终依据）：
> 参数顺序与 wire 名、结果 JSON Schema 都从描述符原文读出；描述符没有 `jsonSchema` 时
> （生成器写了 `jsonSchemaError`）改读同一文件里该值对应的 zod schema 常量。
> Go 侧是 `packages/**` 里 `gateway.Unary` / `gateway.Stream` 的注册与参数/结果结构体（ast 静态扫描，不构建、不运行）。

证据写法：DSH 列是相对包目录的 `lib/…:行`（方法是该 endpoint 在描述符里的行），Go 列是仓库相对路径 `文件:行`（注册调用所在行）。

## 结论

| 项 | 数量 |
| --- | --- |
| DSH 包（含 Typert 描述符） | 47 |
| DSH Remote 方法（client 与 host 合并后） | 297 |
| 其中结果/参数形状取自 zod（无 jsonSchema） | 97 |
| Go 包（有注册） | 47 |
| Go Remote 注册 | 288 |
| 两边都有（按 `命名空间/方法` 配对） | 288 |
| **两边都有但线格式不同（门槛拦截）** | **0** |
| 仅提示的差异（不拦截，见下文） | 2 |
| 仅 DSH 有 | 9 |
| ├ 包根本没有 Go 实现（未移植） | 0 |
| └ 包已移植、缺这些方法 | 9 |
| 仅 Go 有 | 0 |
| 比对了参数的 Go 注册（累计参数个数） | 288 个方法 / 394 个参数 |
| 形状无法完整比对（一侧静态不可知） | 103 |
| DSH 方法结果形状非结构化（联合/opaque/无 schema） | 65 |
| Go 注册结果形状无法静态解析（`any`/接口/自定义 `MarshalJSON`） | 35 |

退出码：拦截项 > 0 时返回 1；`-strict` 时提示项也返回 1。扫描/解析错误返回 2。

## 拦截项：线格式不同（共 0）

无。所有两边都有的方法，参数顺序/wire 名与结果字段都能对上。

## 提示项：不改变校验结果的差异（共 2）

这些是「多一个键」「少一个可选键」：浏览器侧的 zod 校验仍然通过，但两边并不逐字段一致，
补实现或补字段之前先看这里的清单。

| # | 包 | endpoint | 差异 | 结论 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | dsh-agent-preset-registry | `agentPresets/list` | presets.[]：仅 Go 有字段：order | 已知非差异：DSH 运行时确实发送 `order`（描述符里可缺省只是 zod 更宽松） | `lib/typert.remote-client.js:41` | `packages/preset/agent-preset-registry/index.go:868` |
| 2 | dsh-deepseek-account | `account/getProfile` | value.avatarUrl：DSH 可缺省，Go 总是发送 | 已知非差异：DSH 运行时确实发送 `avatarUrl`（无图片时为 `null`） | `lib/typert.remote-client.js:414` | `packages/account/deepseek-account/remote.go:88` |

## 已核对（运行时抓包）：2 条提示项均为已知非差异

方法：起真实 web profile（DSH 0.2.3-alpha.3 与 ZeoKeel 各一份，独立 home），用令牌登录后直接
`POST /api/<方法>` 取原始报文；`account/getProfile` 另用 `.credentials.yaml` 的 grant + 本机回环
platform 桩提供有/无头像两种资料。下面是抓到的报文（已省略 rpcId 外壳）。

### `agentPresets/list`

已知非差异：DSH 运行时确实发送 `order`（描述符里可缺省只是 zod 更宽松）

```text
POST /api/agentPresets/list  {"args":{}}
DSH     {"presets":[{"id":"standard","order":1,"isDefault":true},{"id":"ptc","order":2,"isDefault":false},{"id":"minimal","order":3,"isDefault":false},{"id":"cordis","order":4,"isDefault":false}]}
ZeoKeel {"presets":[{"id":"standard","order":1,"isDefault":true},{"id":"ptc","order":2,"isDefault":false},{"id":"minimal","order":3,"isDefault":false},{"id":"cordis","order":4,"isDefault":false}]}
结论：空 home 首屏轨迹与本次两侧回环调用逐字节一致，order 与 isDefault 都对得上；提示项来自 zod 描述符的可选标记，实现并不会省略该字段。
旁证：testdata/dsh/boot-empty-home.ndjson:17/42/44（DSH 参考轨迹）也带 order。
原始报文：testdata/dsh/wire-live-capture-2026-12-03.json。
```

### `account/getProfile`

已知非差异：DSH 运行时确实发送 `avatarUrl`（无图片时为 `null`）

```text
POST /api/account/getProfile  {"client":{"version":"0.0.0-capture","locale":"en-US","timezoneOffsetSeconds":28800}}
有图片（stub 返回 id_profile.picture="https://img.example.test/a.png"）：
DSH     {"status":"ready","value":{"id":"u-1","avatarUrl":"https://img.example.test/a.png","name":"Alice","contact":"13800000000"}}
ZeoKeel {"status":"ready","value":{"id":"u-1","name":"Alice","contact":"13800000000","avatarUrl":"https://img.example.test/a.png"}}
无图片（id_profile 只有 name）：
DSH     {"status":"ready","value":{"id":"u-1","avatarUrl":null,"name":"Alice","contact":"13800000000"}}
ZeoKeel {"status":"ready","value":{"id":"u-1","name":"Alice","contact":"13800000000","avatarUrl":null}}
未登录（空 home，无 grant）：两边都是 {"ok":true,"value":null}，逐字节一致。
结论：字段集合与取值一致，只有 JSON 对象键顺序不同（前端不依赖顺序；写盘顺序不涉及 Remote 结果）。DSH 源码 details.ts:32 是 avatarUrl: identity?.picture || null，恒定发送。
原始报文：testdata/dsh/wire-live-capture-2026-12-03.json。
```

## 仅 DSH 有的方法（9，按包归并）

分类依据是 `docs/PARITY.md` 的包状态：`不做` 是已定决策 D5/D6（动态 Cordis、插件市场/生成器、
experimental 与 IM 类），按设计不移植；其余是已移植包内缺的方法或尚未开始的包，属于真缺口。

### 按设计不做（D5/D6）：1 包 / 9 方法

| 包 | 状态 | 方法（`命名空间/方法`） |
| --- | --- | --- |
| dsh-cordis-host-runner | 不做（D5 动态 Cordis 运行器（该包 partial 只因非 D5 部分已补齐）） | `dynamicCordisRunner/getClientCode`、`dynamicCordisRunner/invoke`、`dynamicCordisRunner/reportClientGuardFailure`、`dynamicCordisRunner/reportRenderFailure`、`dynamicCordisRunner/resolveRequestRun`、`dynamicCordisRunner/runHostHalf`、`dynamicCordisRunner/settleUserRun`、`dynamicCordisRunner/stopFromPanel`、`dynamicCordisRunner/undefineFromPanel` |

### 已移植包内缺的方法（真缺口）：0 包 / 0 方法

无。

### 未开始 / 状态未知（真缺口）：0 包 / 0 方法

无。

## 按包对照

### `@deepseek-ai/dsh-action-cards`

Go 实现：`packages/interaction/action-cards/`

部分一致、部分无法静态比对（1）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `actionCards/act` | （DSH union(4) vs Go unresolved(自定义 MarshalJSON：ActionCardResult)） | `lib/typert.remote-client.js:44` | `packages/interaction/action-cards/index.go:625` |

### `@deepseek-ai/dsh-agent-preset-registry`

Go 实现：`packages/preset/agent-preset-registry/`

**提示项（1）**

| endpoint | 差异 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `agentPresets/list` | presets.[]：仅 Go 有字段：order | `lib/typert.remote-client.js:41` | `packages/preset/agent-preset-registry/index.go:868` |

一致（2）：`agentPresets/read`、`agentPresets/select`

### `@deepseek-ai/dsh-agent-team`

Go 实现：`packages/team/agent-team/`

一致（1）：`agentTeams/setEnabled`

### `@deepseek-ai/dsh-api-job-controller`

Go 实现：`packages/api/job-controller/`

一致（2）：`job/kill`、`job/list`

部分一致、部分无法静态比对（1）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `job/follow` | （DSH union(3) vs Go unresolved(接口类型)） | `lib/typert.remote-client.js:119` | `packages/api/job-controller/index.go:153` |

### `@deepseek-ai/dsh-api-remote-access`

Go 实现：`packages/api/remote-access/`

部分一致、部分无法静态比对（1）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `remoteAccess/follow` | （DSH union(4) vs Go unresolved(接口类型)） | `lib/typert.remote-client.js:55` | `packages/api/remote-access/index.go:538` |

### `@deepseek-ai/dsh-api-session-controller`

Go 实现：`packages/api/session-controller/`

一致（15）：`fileReferences/list`、`session/attachment`、`session/canOpenWorkspacePath`、`session/cancel`、`session/create`、`session/fork`、`session/initializeDefaultModel`、`session/openWorkspacePath`、`session/prompt`、`session/rename`、`session/search`、`session/selectModel`、`session/updateQueue`、`session/workspacePathApplications`、`skills/list`

部分一致、部分无法静态比对（12）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `session/control` | （DSH union(2) vs Go unresolved(接口类型)） | `lib/typert.remote-client.js:2452` | `packages/api/session-controller/surface.go:105` |
| `session/events` | records.[].event（{type, seq, time, data, ignorable?, sourceEventSeqs?, surfaceOp?} vs unresolved(自定义 MarshalJSON：session.SessionEvent)） | `lib/typert.remote-client.js:2501` | `packages/api/session-controller/surface.go:81` |
| `session/follow` | （DSH union(3) vs Go opaque） | `lib/typert.remote-client.js:2534` | `packages/api/session-controller/surface.go:102` |
| `session/list` | items.[].projections.values（{subagent?, inbox?, modelSelection?, workingDirectory?, agentPreset?, agentTeam?, subagentCatalog?, subagentTiming?, title?, sessionListMetadata?, permissions?, conversationContinuation?, tokenUsage?, userQuestions?, forgeChangeRequests?, forgeWorktree?, worktree?, forkLineage?, goal?, plan?, timeline?} vs unresolved(自定义 MarshalJSON：SessionProjectionValues)） | `lib/typert.remote-client.js:2615` | `packages/api/session-controller/surface.go:45` |
| `session/modelCatalog` | groups.[].models.[].reasoning.efforts.[]（unresolved(zod 表达式无法解析) vs {id, name, description?}）；groups.[].models.[].badge.text（DSH union(2) vs Go unresolved(自定义 MarshalJSON：packagemanifest.LocalizedText)）；groups.[].models.[].badge.tone（DSH union(4) vs Go string） | `lib/typert.remote-client.js:2648` | `packages/api/session-controller/surface.go:108` |
| `session/observeEvent` | （DSH union(2) vs Go unresolved(自定义 MarshalJSON：SessionEventFrame)） | `lib/typert.remote-client.js:2663` | `packages/api/session-controller/surface.go:84` |
| `session/observeProjections` | （DSH union(2) vs Go unresolved(自定义 MarshalJSON：SessionProjectionFrame)） | `lib/typert.remote-client.js:2697` | `packages/api/session-controller/surface.go:87` |
| `session/observeState` | queue.[].content.[]（opaque vs opaque） | `lib/typert.remote-client.js:2731` | `packages/api/session-controller/surface.go:96` |
| `session/page` | records.[].event（{type, seq, time, data, ignorable?, sourceEventSeqs?, surfaceOp?} vs unresolved(自定义 MarshalJSON：session.SessionEvent)） | `lib/typert.remote-client.js:2798` | `packages/api/session-controller/surface.go:78` |
| `session/projections` | （DSH union(3) vs Go opaque） | `lib/typert.remote-client.js:2831` | `packages/api/session-controller/surface.go:90` |
| `session/state` | queue.[].content.[]（opaque vs opaque） | `lib/typert.remote-client.js:2994` | `packages/api/session-controller/surface.go:93` |
| `session/wait` | state.queue.[].content.[]（opaque vs opaque）；output.records.[].event（{type, seq, time, data, ignorable?, sourceEventSeqs?, surfaceOp?} vs unresolved(自定义 MarshalJSON：session.SessionEvent)） | `lib/typert.remote-client.js:3059` | `packages/api/session-controller/surface.go:99` |

### `@deepseek-ai/dsh-api-settings-controller`

Go 实现：`packages/api/settings-controller/`

一致（3）：`credentials/set`、`credentials/unset`、`settings/openSettingsDocument`

部分一致、部分无法静态比对（5）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `credentials/describe` | （opaque vs opaque） | `lib/typert.remote-client.js:155` | `packages/api/settings-controller/credentials.go:253` |
| `settings/describe` | namespaces.[].schema（opaque vs unresolved(外部类型 encoding/json.RawMessage)）；namespaces.[].value（opaque vs opaque）；namespaces.[].base（opaque vs opaque）；namespaces.[].user（opaque vs opaque） | `lib/typert.remote-client.js:266` | `packages/api/settings-controller/index.go:365` |
| `settings/mutate` | schema（opaque vs unresolved(外部类型 encoding/json.RawMessage)）；value（opaque vs opaque）；base（opaque vs opaque）；user（opaque vs opaque） | `lib/typert.remote-client.js:281` | `packages/api/settings-controller/index.go:374` |
| `settings/replace` | schema（opaque vs unresolved(外部类型 encoding/json.RawMessage)）；value（opaque vs opaque）；base（opaque vs opaque）；user（opaque vs opaque） | `lib/typert.remote-client.js:364` | `packages/api/settings-controller/index.go:371` |
| `settings/update` | schema（opaque vs unresolved(外部类型 encoding/json.RawMessage)）；value（opaque vs opaque）；base（opaque vs opaque）；user（opaque vs opaque） | `lib/typert.remote-client.js:431` | `packages/api/settings-controller/index.go:368` |

### `@deepseek-ai/dsh-api-terminal-controller`

Go 实现：`packages/api/terminal-controller/`

一致（8）：`terminal/close`、`terminal/create`、`terminal/environment`、`terminal/list`、`terminal/rename`、`terminal/retain`、`terminal/shells`、`terminal/watch`

部分一致、部分无法静态比对（1）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `terminal/attach` | （DSH union(4) vs Go unresolved(接口类型)） | `lib/typert.remote-client.js:230` | `packages/api/terminal-controller/index.go:262` |

### `@deepseek-ai/dsh-api-workspace-controller`

Go 实现：`packages/api/workspace-controller/`

一致（9）：`directoryPicker/createDirectory`、`directoryPicker/list`、`directoryPicker/pick`、`workspace/archiveSession`、`workspace/delete`、`workspace/insertBefore`、`workspace/pinSession`、`workspace/unarchiveSession`、`workspace/unpinSession`

部分一致、部分无法静态比对（5）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `workspace/create` | workspace（{workspaceId, path, title, sessionIds, createdAt, updatedAt} vs unresolved(自定义 MarshalJSON：WorkspaceView)） | `lib/typert.remote-client.js:376` | `packages/api/workspace-controller/index.go:252` |
| `workspace/follow` | （DSH union(7) vs Go unresolved(自定义 MarshalJSON：WorkspaceFollowFrame)） | `lib/typert.remote-client.js:440` | `packages/api/workspace-controller/index.go:282` |
| `workspace/initializeDefault` | （DSH union(2) vs Go opaque） | `lib/typert.remote-client.js:457` | `packages/api/workspace-controller/index.go:255` |
| `workspace/insertSessionBefore` | workspace（{workspaceId, path, title, sessionIds, createdAt, updatedAt} vs unresolved(自定义 MarshalJSON：WorkspaceView)） | `lib/typert.remote-client.js:505` | `packages/api/workspace-controller/index.go:267` |
| `workspace/rename` | workspace（{workspaceId, path, title, sessionIds, createdAt, updatedAt} vs unresolved(自定义 MarshalJSON：WorkspaceView)） | `lib/typert.remote-client.js:569` | `packages/api/workspace-controller/index.go:258` |

### `@deepseek-ai/dsh-api-workspace-files`

Go 实现：`packages/api/workspace-files/`

一致（4）：`workspaceFiles/list`、`workspaceFiles/read`、`workspaceFiles/search`、`workspaceFiles/stat`

部分一致、部分无法静态比对（2）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `workspaceFiles/changes` | （DSH 联合类型，按分支覆盖检查）；change（DSH 联合类型，按分支覆盖检查）；change.absent（opaque vs boolean） | `lib/typert.remote-client.js:187` | `packages/api/workspace-files/index.go:746` |
| `workspaceFiles/readBytes` | data（opaque vs unresolved(自定义 MarshalJSON：gateway.Bytes)） | `lib/typert.remote-client.js:361` | `packages/api/workspace-files/index.go:734` |

### `@deepseek-ai/dsh-client-file-upload`

Go 实现：`packages/client/file-upload/`

一致（1）：`fileUploads/upload`

### `@deepseek-ai/dsh-client-hmr`

Go 实现：`packages/client/hmr/`

部分一致、部分无法静态比对（1）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `pluginEvents/follow` | （DSH union(3) vs Go unresolved(自定义 MarshalJSON：PluginsEventFrame)） | `lib/typert.remote-client.js:66` | `packages/client/hmr/plugin_events.go:211` |

### `@deepseek-ai/dsh-client-product-analytics`

Go 实现：`packages/client/product-analytics/`

一致（3）：`productAnalytics/enabled`、`productAnalytics/report`、`productAnalytics/watchPolicy`

### `@deepseek-ai/dsh-client-remote-connection`

Go 实现：`packages/client/remote-connection/`

一致（6）：`remoteConnection/cancel`、`remoteConnection/create`、`remoteConnection/decidePairing`、`remoteConnection/loginUrl`、`remoteConnection/pairingRequests`、`remoteConnection/status`

### `@deepseek-ai/dsh-client-ui-connector-account`

Go 实现：`packages/client/ui-connector-account/`

一致（2）：`connectorAccounts/cancel`、`connectorAccounts/start`

部分一致、部分无法静态比对（1）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `connectorAccounts/watch` | accounts.[].copy.title（DSH union(2) vs Go opaque）；accounts.[].copy.hint（DSH union(2) vs Go opaque）；accounts.[].copy.activation.title（DSH union(2) vs Go opaque）；accounts.[].copy.activation.body（DSH union(2) vs Go opaque）；accounts.[].copy.activation.connect（DSH union(2) vs Go opaque）；accounts.[].display.status（DSH union(2) vs Go opaque）；accounts.[].display.badge（DSH union(2) vs Go opaque）；accounts.[].display.buttons.[].label（DSH union(2) vs Go opaque）；accounts.[].display.buttons.[].command（DSH 联合类型，按分支覆盖检查）；accounts.[].display.buttons.[].variant（DSH union(2) vs Go string）；accounts.[].display.buttons.[].confirm.title（unresolved(zod 表达式无法解析) vs opaque）；accounts.[].display.buttons.[].confirm.body（unresolved(zod 表达式无法解析) vs opaque）；accounts.[].display.buttons.[].confirm.label（unresolved(zod 表达式无法解析) vs opaque）；accounts.[].display.detail（DSH union(2) vs Go opaque）；accounts.[].display.notes.[].text（DSH union(2) vs Go opaque）；accounts.[].display.notes.[].button.label（unresolved(zod 表达式无法解析) vs opaque）；accounts.[].display.notes.[].button.command（unresolved(zod 表达式无法解析) vs {kind, operation}）；accounts.[].display.notes.[].button.variant（unresolved(zod 表达式无法解析) vs string）；accounts.[].display.notes.[].button.confirm（unresolved(zod 表达式无法解析) vs {title, body, label}）；accounts.[].display.failure.text（DSH union(2) vs Go opaque）；accounts.[].result.notice（DSH union(2) vs Go opaque） | `lib/typert.remote-client.js:241` | `packages/client/ui-connector-account/index.go:279` |

### `@deepseek-ai/dsh-client-ui-connectors`

Go 实现：`packages/experimental/client-ui-connectors/`

一致（3）：`connectors/removeServer`、`connectors/saveServer`、`connectors/setServerEnabled`

部分一致、部分无法静态比对（1）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `connectors/watchServers` | （DSH union(2) vs Go unresolved(自定义 MarshalJSON：CustomServersList)） | `lib/typert.remote-client.js:296` | `packages/experimental/client-ui-connectors/index.go:1017` |

### `@deepseek-ai/dsh-client-ui-office-frame-forwarding`

Go 实现：`packages/experimental/client-ui-office-frame-forwarding/`

一致（11）：`officePreview/availability`、`officePreview/command`、`officePreview/info`、`officePreview/input`、`officePreview/paint`、`officePreview/part`、`officePreview/presentation`、`officePreview/release`、`officePreview/selection`、`officePreview/values`、`officePreview/viewport`

部分一致、部分无法静态比对（5）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `officePreview/events` | event（DSH union(3) vs Go unresolved(自定义 MarshalJSON：OfficeEngineEvent)） | `lib/typert.remote-client.js:572` | `packages/experimental/client-ui-office-frame-forwarding/index.go:1634` |
| `officePreview/open` | （DSH union(2) vs Go unresolved(自定义 MarshalJSON：OfficeOpenProgress)） | `lib/typert.remote-client.js:670` | `packages/experimental/client-ui-office-frame-forwarding/index.go:1631` |
| `officePreview/pagePreview` | rgba（opaque vs unresolved(自定义 MarshalJSON：gateway.Bytes)） | `lib/typert.remote-client.js:723` | `packages/experimental/client-ui-office-frame-forwarding/index.go:1652` |
| `officePreview/reconnect` | （DSH union(3) vs Go unresolved(自定义 MarshalJSON：OfficeReconnectResult)） | `lib/typert.remote-client.js:921` | `packages/experimental/client-ui-office-frame-forwarding/index.go:1670` |
| `officePreview/retain` | presentation（{kind, part, ended} vs unresolved(自定义 MarshalJSON：OfficeEngineEvent)） | `lib/typert.remote-client.js:1002` | `packages/experimental/client-ui-office-frame-forwarding/index.go:1637` |

### `@deepseek-ai/dsh-client-ui-plugin-manager`

Go 实现：`packages/client/ui-plugin-manager/`

一致（1）：`pluginRegistryProbe/fastest`

### `@deepseek-ai/dsh-client-ui-session-status`

Go 实现：`packages/client/ui-session-status/`

一致（1）：`sessionStatus/mark`

部分一致、部分无法静态比对（1）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `sessionStatus/follow` | （DSH union(2) vs Go unresolved(自定义 MarshalJSON：SessionReadFrame)） | `lib/typert.remote-client.js:50` | `packages/client/ui-session-status/index.go:359` |

### `@deepseek-ai/dsh-client-ui-trajectory`

Go 实现：`packages/client/ui-trajectory/`

部分一致、部分无法静态比对（1）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `toolResults/watch` | （DSH union(2) vs Go unresolved(自定义 MarshalJSON：SessionToolResultValue)） | `lib/typert.remote-client.js:27` | `packages/client/ui-trajectory/index.go:323` |

### `@deepseek-ai/dsh-command-feedback`

Go 实现：`packages/feedback/command-feedback/`

部分一致、部分无法静态比对（1）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `sessionFeedback/record` | （DSH 联合类型，按分支覆盖检查） | `lib/typert.remote-client.js:35` | `packages/feedback/command-feedback/index.go:157` |

### `@deepseek-ai/dsh-commands`

Go 实现：`packages/interaction/commands/`

一致（1）：`commands/list`

部分一致、部分无法静态比对（1）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `commands/execute` | （DSH union(2) vs Go opaque） | `lib/typert.remote-client.js:64` | `packages/interaction/commands/index.go:580` |

### `@deepseek-ai/dsh-cordis-host-runner`

Go 实现：`packages/extensions/cordis-host-runner/`

一致（2）：`dynamicCordisRunner/inventory`、`dynamicCordisRunner/resolveInspectQuery`

部分一致、部分无法静态比对（1）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `dynamicCordisRunner/syncInspectManifest` | （null vs unresolved(外部类型 encoding/json.RawMessage)） | `lib/typert.remote-client.js:1075` | `packages/extensions/cordis-host-runner/index.go:192` |

**仅 DSH 有（Go 未实现，9）**

| endpoint | 种类 | 参数 | 结果 | DSH 证据 |
| --- | --- | --- | --- | --- |
| `dynamicCordisRunner/getClientCode` | unary | [lookup agent→agentId, pluginId, pluginRunId] | {code, name, pluginId, packageId, pluginRunId} | `lib/typert.remote-client.js:362` |
| `dynamicCordisRunner/invoke` | unary | [pluginId, pluginRunId, method, args] | union(2) | `lib/typert.remote-client.js:449` |
| `dynamicCordisRunner/reportClientGuardFailure` | unary | [lookup agent→agentId, pluginId, pluginRunId, failure] | null | `lib/typert.remote-client.js:532` |
| `dynamicCordisRunner/reportRenderFailure` | unary | [lookup agent→agentId, pluginId, pluginRunId, failure] | null | `lib/typert.remote-client.js:621` |
| `dynamicCordisRunner/resolveRequestRun` | unary | [requestId, resolution] | {accepted} | `lib/typert.remote-client.js:776` |
| `dynamicCordisRunner/runHostHalf` | unary | [lookup agent→agentId, pluginId, packageId, mode, requestId, approveFutureVersions] | union(2) | `lib/typert.remote-client.js:825` |
| `dynamicCordisRunner/settleUserRun` | unary | [lookup agent→agentId, pluginId, resolution] | union(2) | `lib/typert.remote-client.js:948` |
| `dynamicCordisRunner/stopFromPanel` | unary | [lookup agent→agentId, pluginId] | union(2) | `lib/typert.remote-client.js:1020` |
| `dynamicCordisRunner/undefineFromPanel` | unary | [lookup agent→agentId, pluginId] | union(2) | `lib/typert.remote-client.js:1107` |

### `@deepseek-ai/dsh-cua`

Go 实现：`packages/experimental/cua/`

一致（6）：`cuaAccess/applications`、`cuaAccess/enablePersistentPtc`、`cuaAccess/openSettings`、`cuaAccess/ptcConfiguration`、`cuaAccess/retryApproval`、`cuaAccess/revoke`

部分一致、部分无法静态比对（3）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `cuaAccess/applicationIcons` | （opaque vs opaque） | `lib/typert.remote-client.js:125` | `packages/experimental/cua/access.go:311` |
| `cuaAccess/requestPermission` | （DSH union(2) vs Go opaque） | `lib/typert.remote-client.js:234` | `packages/experimental/cua/access.go:314` |
| `cuaAccess/systemStatus` | （DSH union(2) vs Go opaque） | `lib/typert.remote-client.js:347` | `packages/experimental/cua/access.go:308` |

### `@deepseek-ai/dsh-deepseek-account`

Go 实现：`packages/account/deepseek-account/`

**提示项（1）**

| endpoint | 差异 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `account/getProfile` | value.avatarUrl：DSH 可缺省，Go 总是发送 | `lib/typert.remote-client.js:414` | `packages/account/deepseek-account/remote.go:88` |

一致（8）：`account/cancelSignIn`、`account/getState`、`account/hasRunningAccountTasks`、`account/reportNotificationEvent`、`account/signOut`、`account/startSignIn`、`account/watch`、`account/watchExpiry`

部分一致、部分无法静态比对（3）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `account/getBalance` | （DSH union(3) vs Go unresolved(自定义 MarshalJSON：BalanceOutcome)） | `lib/typert.remote-client.js:301` | `packages/account/deepseek-account/remote.go:91` |
| `account/getNotificationContent` | actions.[].target（DSH 联合类型，按分支覆盖检查）；data（opaque vs unresolved(外部类型 encoding/json.RawMessage)） | `lib/typert.remote-client.js:333` | `packages/account/deepseek-account/remote.go:97` |
| `account/getNotifications` | notifications.[].actions.[].target（DSH 联合类型，按分支覆盖检查）；notifications.[].data（opaque vs unresolved(外部类型 encoding/json.RawMessage)） | `lib/typert.remote-client.js:382` | `packages/account/deepseek-account/remote.go:94` |

### `@deepseek-ai/dsh-deepseek-chat-import`

Go 实现：`packages/experimental/deepseek-chat-import/`

一致（1）：`deepseekChatImport/limits`

### `@deepseek-ai/dsh-experimental-api-speech-to-text`

Go 实现：`packages/experimental/api-speech-to-text/`

一致（4）：`speech/cancelPreparation`、`speech/configure`、`speech/prepare`、`speech/transcribe`

部分一致、部分无法静态比对（2）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `speech/catalog` | providers.[].preparation（DSH union(5) vs Go unresolved(自定义 MarshalJSON：SpeechPreparationState)） | `lib/typert.remote-client.js:246` | `packages/experimental/api-speech-to-text/index.go:213` |
| `speech/follow` | providers.[].preparation（DSH union(5) vs Go unresolved(自定义 MarshalJSON：SpeechPreparationState)） | `lib/typert.remote-client.js:293` | `packages/experimental/api-speech-to-text/index.go:216` |

### `@deepseek-ai/dsh-experimental-client-ui-cot-translation`

Go 实现：`packages/experimental/client-ui-cot-translation/`

一致（2）：`cotTranslation/limits`、`cotTranslation/translate`

### `@deepseek-ai/dsh-experimental-client-ui-forge`

Go 实现：`packages/experimental/client-ui-forge/`

一致（48）：`forgePanel/cancelWorktree`、`forgePanel/changeRequestChecks`、`forgePanel/changeRequestCommits`、`forgePanel/changeRequestReview`、`forgePanel/changeRequestText`、`forgePanel/continueInProject`、`forgePanel/diffBases`、`forgePanel/dismiss`、`forgePanel/extensions`、`forgePanel/hostReadiness`、`forgePanel/localCommits`、`forgePanel/localDiff`、`forgePanel/localText`、`forgePanel/localWrite`、`forgePanel/markReady`、`forgePanel/merge`、`forgePanel/refresh`、`forgePanel/requestReviews`、`forgePanel/requestWorktree`、`forgePanel/rerunChecks`、`forgePanel/restoreWorktree`、`forgePanel/retryWorktree`、`forgePanel/reviewChecks`、`forgePanel/reviewComment`、`forgePanel/reviewCommits`、`forgePanel/reviewCount`、`forgePanel/reviewMarkReady`、`forgePanel/reviewMerge`、`forgePanel/reviewPoll`、`forgePanel/reviewRefresh`、`forgePanel/reviewRequestReviews`、`forgePanel/reviewRerunChecks`、`forgePanel/reviewReviewerCandidates`、`forgePanel/reviewSetAutoMerge`、`forgePanel/reviewSetViewed`、`forgePanel/reviewStage`、`forgePanel/reviewText`、`forgePanel/reviewThreads`、`forgePanel/reviewUpdateBranch`、`forgePanel/reviewerCandidates`、`forgePanel/revisit`、`forgePanel/setAutoMerge`、`forgePanel/setFileViewed`、`forgePanel/stopCreation`、`forgePanel/track`、`forgePanel/updateBranch`、`forgePanel/worktreeBases`、`forgePanel/worktreeCleanup`

部分一致、部分无法静态比对（15）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `forgePanel/changeRequestDiff` | files.[].previousPath（DSH union(2) vs Go string）；localAhead（DSH union(2) vs Go number）；fileUrls（opaque vs opaque） | `lib/typert.remote-client.js:2443` | `packages/experimental/client-ui-forge/remotes.go:1835` |
| `forgePanel/changeRequestReviewWrite` | （DSH 联合类型，按分支覆盖检查） | `lib/typert.remote-client.js:2598` | `packages/experimental/client-ui-forge/remotes.go:1905` |
| `forgePanel/changeRequestStates` | （DSH 联合类型，按分支覆盖检查） | `lib/typert.remote-client.js:2667` | `packages/experimental/client-ui-forge/remotes.go:1598` |
| `forgePanel/changeRequestViewed` | （DSH 联合类型，按分支覆盖检查）；files（opaque vs opaque） | `lib/typert.remote-client.js:2770` | `packages/experimental/client-ui-forge/remotes.go:1877` |
| `forgePanel/changesLens` | （DSH union(2) vs Go unresolved(自定义 MarshalJSON：ForgeLensFrame)） | `lib/typert.remote-client.js:2856` | `packages/experimental/client-ui-forge/remotes.go:1874` |
| `forgePanel/follow` | checkout（DSH union(4) vs Go unresolved(自定义 MarshalJSON：ForgeCheckoutState)）；repository（DSH 联合类型，按分支覆盖检查）；readiness（DSH 联合类型，按分支覆盖检查）；readiness.message（DSH union(2) vs Go string）；readiness.signIn（DSH 联合类型，按分支覆盖检查）；changeRequests.[].forge（DSH 联合类型，按分支覆盖检查）；changeRequests.[].snapshot（DSH 联合类型，按分支覆盖检查）；changeRequests.[].snapshot.ref.repository.forge（unresolved(zod 表达式无法解析) vs string）；changeRequests.[].snapshot.ref.repository.host（unresolved(zod 表达式无法解析) vs string）；changeRequests.[].snapshot.ref.repository.owner（unresolved(zod 表达式无法解析) vs string）；changeRequests.[].snapshot.ref.repository.name（unresolved(zod 表达式无法解析) vs string）；changeRequests.[].snapshot.author（DSH union(2) vs Go string）；changeRequests.[].snapshot.mergeMethods.[]（DSH union(3) vs Go string）；changeRequests.[].snapshot.autoMerge.method（DSH union(4) vs Go string）；changeRequests.[].snapshot.autoMerge.enabledBy（DSH union(2) vs Go string）；changeRequests.[].snapshot.branchUpdates.[]（DSH union(2) vs Go string）；changeRequests.[].snapshot.reviewers.[].kind（unresolved(zod 表达式无法解析) vs string）；changeRequests.[].snapshot.reviewers.[].login（unresolved(zod 表达式无法解析) vs string）；changeRequests.[].snapshot.reviewers.[].avatarUrl（unresolved(zod 表达式无法解析) vs string）；changeRequests.[].snapshot.reviewers.[].requested（unresolved(zod 表达式无法解析) vs boolean）；changeRequests.[].snapshot.reviewers.[].codeOwner（unresolved(zod 表达式无法解析) vs boolean）；changeRequests.[].snapshot.reviewers.[].verdict（unresolved(zod 表达式无法解析) vs string）；changeRequests.[].snapshot.reviewers.[].reviewedSha（unresolved(zod 表达式无法解析) vs string）；changeRequests.[].snapshot.checks.[].name（unresolved(zod 表达式无法解析) vs string）；changeRequests.[].snapshot.checks.[].state（unresolved(zod 表达式无法解析) vs string）；changeRequests.[].snapshot.checks.[].url（unresolved(zod 表达式无法解析) vs string）；changeRequests.[].snapshot.checks.[].workflow（unresolved(zod 表达式无法解析) vs string）；changeRequests.[].snapshot.checks.[].startedAt（unresolved(zod 表达式无法解析) vs string）；changeRequests.[].snapshot.checks.[].completedAt（unresolved(zod 表达式无法解析) vs string）；changeRequests.[].snapshot.checks.[].rerun（unresolved(zod 表达式无法解析) vs string）；changeRequests.[].snapshot.closingIssues.[].repository（unresolved(zod 表达式无法解析) vs {forge, host, owner, name}）；changeRequests.[].snapshot.closingIssues.[].number（unresolved(zod 表达式无法解析) vs number）；changeRequests.[].snapshot.closingIssues.[].title（unresolved(zod 表达式无法解析) vs string）；changeRequests.[].snapshot.closingIssues.[].state（unresolved(zod 表达式无法解析) vs string）；changeRequests.[].snapshot.closingIssues.[].url（unresolved(zod 表达式无法解析) vs string）；changeRequests.[].snapshot.closedAt（DSH union(2) vs Go string）；changeRequests.[].ref（DSH 联合类型，按分支覆盖检查）；changeRequests.[].update（DSH 联合类型，按分支覆盖检查）；changeRequests.[].update.snapshot.ref.repository（unresolved(zod 表达式无法解析) vs {forge, host, owner, name}）；changeRequests.[].update.snapshot.ref.number（unresolved(zod 表达式无法解析) vs number）；changeRequests.[].update.snapshot.state（DSH union(3) vs Go string）；changeRequests.[].update.snapshot.author（DSH union(2) vs Go string）；changeRequests.[].update.snapshot.mergeability（DSH union(3) vs Go string）；changeRequests.[].update.snapshot.mergeMethods.[]（unresolved(zod 表达式无法解析) vs string）；changeRequests.[].update.snapshot.autoMerge.enabled（unresolved(zod 表达式无法解析) vs boolean）；changeRequests.[].update.snapshot.autoMerge.method（unresolved(zod 表达式无法解析) vs string）；changeRequests.[].update.snapshot.autoMerge.enabledBy（unresolved(zod 表达式无法解析) vs string）；changeRequests.[].update.snapshot.autoMerge.canEnable（unresolved(zod 表达式无法解析) vs boolean）；changeRequests.[].update.snapshot.autoMerge.canDisable（unresolved(zod 表达式无法解析) vs boolean）；changeRequests.[].update.snapshot.branchUpdates.[]（unresolved(zod 表达式无法解析) vs string）；changeRequests.[].update.snapshot.reviewDecision（DSH union(4) vs Go string）；changeRequests.[].update.snapshot.reviewers.[]（unresolved(zod 表达式无法解析) vs {kind, login, avatarUrl, requested, codeOwner, verdict, reviewedSha}）；changeRequests.[].update.snapshot.checks.[]（unresolved(zod 表达式无法解析) vs {name, state, url, workflow, startedAt, completedAt, rerun}）；changeRequests.[].update.snapshot.checksRollup（DSH union(4) vs Go string）；changeRequests.[].update.snapshot.closingIssues.[]（unresolved(zod 表达式无法解析) vs {repository, number, title, state, url}）；changeRequests.[].update.snapshot.closedAt（DSH union(2) vs Go string）；changeRequests.[].update.failure.code（DSH union(7) vs Go string）；worktree.blocker（DSH union(4) vs Go string）；worktree.request（DSH 联合类型，按分支覆盖检查）；worktree.request.from（DSH union(2) vs Go string）；worktree.request.name（DSH union(2) vs Go string）；worktree.created（DSH 联合类型，按分支覆盖检查）；worktree.created.from（DSH union(2) vs Go string）；worktree.creation（DSH 联合类型，按分支覆盖检查）；worktree.creation.from（DSH union(2) vs Go string）；worktree.failure（DSH 联合类型，按分支覆盖检查）；worktree.failure.branch（DSH union(2) vs Go string）；worktree.failure.from（DSH union(2) vs Go string）；worktree.missing（DSH 联合类型，按分支覆盖检查）；worktree.missing.branchExists（DSH union(3) vs Go boolean）；worktree.restoration（DSH 联合类型，按分支覆盖检查）；worktree.waiting（DSH union(3) vs Go string）；local（DSH 联合类型，按分支覆盖检查） | `lib/typert.remote-client.js:3080` | `packages/experimental/client-ui-forge/remotes.go:1595` |
| `forgePanel/reviewActivity` | items.[]（DSH 联合类型，按分支覆盖检查） | `lib/typert.remote-client.js:3866` | `packages/experimental/client-ui-forge/remotes.go:1634` |
| `forgePanel/reviewChangeRequest` | forge（DSH 联合类型，按分支覆盖检查）；update（DSH 联合类型，按分支覆盖检查）；update.snapshot.author（DSH union(2) vs Go string）；update.snapshot.autoMerge.method（DSH union(4) vs Go string）；update.snapshot.autoMerge.enabledBy（DSH union(2) vs Go string）；update.snapshot.reviewers.[].kind（DSH union(3) vs Go string）；update.snapshot.reviewers.[].avatarUrl（DSH union(2) vs Go string）；update.snapshot.reviewers.[].verdict（DSH union(5) vs Go string）；update.snapshot.reviewers.[].reviewedSha（DSH union(2) vs Go string）；update.snapshot.checks.[].state（DSH union(6) vs Go string）；update.snapshot.checks.[].url（DSH union(2) vs Go string）；update.snapshot.checks.[].workflow（DSH union(2) vs Go string）；update.snapshot.checks.[].startedAt（DSH union(2) vs Go string）；update.snapshot.checks.[].completedAt（DSH union(2) vs Go string）；update.snapshot.checks.[].rerun（DSH union(2) vs Go string）；update.snapshot.closingIssues.[].repository.forge（unresolved(zod 表达式无法解析) vs string）；update.snapshot.closingIssues.[].repository.host（unresolved(zod 表达式无法解析) vs string）；update.snapshot.closingIssues.[].repository.owner（unresolved(zod 表达式无法解析) vs string）；update.snapshot.closingIssues.[].repository.name（unresolved(zod 表达式无法解析) vs string）；update.snapshot.closingIssues.[].state（DSH union(2) vs Go string）；update.snapshot.closedAt（DSH union(2) vs Go string）；snapshot（DSH 联合类型，按分支覆盖检查）；snapshot.author（DSH union(2) vs Go string）；snapshot.autoMerge.method（DSH union(4) vs Go string）；snapshot.autoMerge.enabledBy（DSH union(2) vs Go string）；snapshot.reviewers.[].avatarUrl（DSH union(2) vs Go string）；snapshot.reviewers.[].verdict（DSH union(5) vs Go string）；snapshot.reviewers.[].reviewedSha（DSH union(2) vs Go string）；snapshot.checks.[].url（DSH union(2) vs Go string）；snapshot.checks.[].workflow（DSH union(2) vs Go string）；snapshot.checks.[].startedAt（DSH union(2) vs Go string）；snapshot.checks.[].completedAt（DSH union(2) vs Go string）；snapshot.checks.[].rerun（DSH union(2) vs Go string）；snapshot.closedAt（DSH union(2) vs Go string） | `lib/typert.remote-client.js:3899` | `packages/experimental/client-ui-forge/remotes.go:1628` |
| `forgePanel/reviewDescription` | labels.[].color（DSH union(2) vs Go string）；images（opaque vs opaque）；imagesExpireAt（DSH union(2) vs Go string） | `lib/typert.remote-client.js:4082` | `packages/experimental/client-ui-forge/remotes.go:1631` |
| `forgePanel/reviewDiff` | files.[].previousPath（DSH union(2) vs Go string）；localAhead（DSH union(2) vs Go number）；fileUrls（opaque vs opaque） | `lib/typert.remote-client.js:4115` | `packages/experimental/client-ui-forge/remotes.go:1668` |
| `forgePanel/reviewLists` | hosts.[].lists（{review-requested?, authored?, involved?} vs opaque） | `lib/typert.remote-client.js:4234` | `packages/experimental/client-ui-forge/remotes.go:1601` |
| `forgePanel/reviewSubmit` | （DSH 联合类型，按分支覆盖检查） | `lib/typert.remote-client.js:4708` | `packages/experimental/client-ui-forge/remotes.go:1661` |
| `forgePanel/reviewThreadWrite` | （DSH 联合类型，按分支覆盖检查） | `lib/typert.remote-client.js:4892` | `packages/experimental/client-ui-forge/remotes.go:1654` |
| `forgePanel/reviewViewed` | （DSH 联合类型，按分支覆盖检查）；files（opaque vs opaque） | `lib/typert.remote-client.js:5008` | `packages/experimental/client-ui-forge/remotes.go:1696` |
| `forgePanel/submitReview` | （DSH 联合类型，按分支覆盖检查） | `lib/typert.remote-client.js:5278` | `packages/experimental/client-ui-forge/remotes.go:1898` |

### `@deepseek-ai/dsh-experimental-liveshare`

Go 实现：`packages/experimental/liveshare/`

一致（12）：`liveshareShares/addSessions`、`liveshareShares/create`、`liveshareShares/identity`、`liveshareShares/list`、`liveshareShares/reconnect`、`liveshareShares/relay`、`liveshareShares/setCapabilities`、`liveshareShares/setRelay`、`liveshareShares/stop`、`liveshareShares/testPublish`、`liveshareShares/testRelay`、`liveshareShares/updatePermissions`

部分一致、部分无法静态比对（2）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `liveshareShares/audit` | events.[].detail（opaque vs opaque） | `lib/typert.remote-client.js:298` | `packages/experimental/liveshare/share_remote.go:146` |
| `liveshareShares/capabilities` | capabilities.[].titles（opaque vs opaque）；capabilities.[].descriptions（opaque vs opaque） | `lib/typert.remote-client.js:330` | `packages/experimental/liveshare/share_remote.go:134` |

### `@deepseek-ai/dsh-frame-forwarding`

Go 实现：`packages/experimental/frame-forwarding/`

部分一致、部分无法静态比对（2）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `frameForwarding/events` | （DSH union(3) vs Go unresolved(自定义 MarshalJSON：FrameForwardingEvent)） | `lib/typert.remote-client.js:83` | `packages/experimental/frame-forwarding/index.go:473` |
| `frameForwarding/viewport` | （DSH union(3) vs Go unresolved(自定义 MarshalJSON：FrameViewportResult)） | `lib/typert.remote-client.js:100` | `packages/experimental/frame-forwarding/index.go:470` |

### `@deepseek-ai/dsh-goal`

Go 实现：`packages/goal/goal/`

一致（6）：`goals/clear`、`goals/complete`、`goals/create`、`goals/edit`、`goals/pause`、`goals/resume`

部分一致、部分无法静态比对（1）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `goals/get` | （DSH union(2) vs Go opaque） | `lib/typert.remote-client.js:438` | `packages/goal/goal/index.go:671` |

### `@deepseek-ai/dsh-host-plugin-inventory`

Go 实现：`packages/host/plugin-inventory/`

部分一致、部分无法静态比对（1）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `pluginInventory/list` | entries.[].meta.title（DSH union(2) vs Go unresolved(自定义 MarshalJSON：pm.LocalizedText)）；entries.[].meta.description（DSH union(2) vs Go unresolved(自定义 MarshalJSON：pm.LocalizedText)）；entries.[].fiberPhase（DSH union(6) vs Go string）；agentPresets.[].rows.[].entryId（DSH union(2) vs Go string）；agentPresets.[].rows.[].meta.title（DSH union(2) vs Go unresolved(自定义 MarshalJSON：pm.LocalizedText)）；agentPresets.[].rows.[].meta.description（DSH union(2) vs Go unresolved(自定义 MarshalJSON：pm.LocalizedText)）；agentPresets.[].rows.[].enabled（DSH union(3) vs Go opaque）；agentPresets.[].rows.[].fiberPhase（DSH union(6) vs Go string） | `lib/typert.remote-client.js:54` | `packages/host/plugin-inventory/index.go:251` |

### `@deepseek-ai/dsh-llm`

Go 实现：`packages/llm/llm/`

一致（2）：`llm/listConfigurableProviders`、`llm/listProviders`

部分一致、部分无法静态比对（1）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `llm/discoverModels` | []（{id, name?, contextWindow?, maxTokens?, inputModalities?} vs unresolved(自定义 MarshalJSON：LlmDiscoveredModel)） | `lib/typert.remote-client.js:56` | `packages/llm/llm/plugin.go:87` |

### `@deepseek-ai/dsh-mcp-manager`

Go 实现：`packages/mcp/mcp-manager/`

一致（1）：`mcpManager/restart`

部分一致、部分无法静态比对（2）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `mcpManager/probe` | （DSH union(2) vs Go unresolved(自定义 MarshalJSON：mcpclient.McpProbeResult)） | `lib/typert.remote-client.js:95` | `packages/mcp/mcp-manager/plugin.go:188` |
| `mcpManager/watch` | []（{authorization?, name, configured, status} vs unresolved(自定义 MarshalJSON：McpManagedServerView)） | `lib/typert.remote-client.js:160` | `packages/mcp/mcp-manager/plugin.go:191` |

### `@deepseek-ai/dsh-message-feedback`

Go 实现：`packages/feedback/message-feedback/`

部分一致、部分无法静态比对（3）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `messageFeedback/delete` | （DSH 联合类型，按分支覆盖检查）；value（{absent} vs unresolved(类型 T)）；error（DSH union(2) vs Go unresolved(自定义 MarshalJSON：MessageFeedbackFailure)） | `lib/typert.remote-client.js:133` | `packages/feedback/message-feedback/index.go:627` |
| `messageFeedback/list` | （DSH 联合类型，按分支覆盖检查）；value（{items} vs unresolved(类型 T)）；error（{code, sessionId} vs unresolved(自定义 MarshalJSON：MessageFeedbackFailure)） | `lib/typert.remote-client.js:165` | `packages/feedback/message-feedback/index.go:621` |
| `messageFeedback/put` | （DSH 联合类型，按分支覆盖检查）；value（{messageId, rating, note?, category?, version, createdAt, updatedAt} vs unresolved(类型 T)）；error（DSH union(5) vs Go unresolved(自定义 MarshalJSON：MessageFeedbackFailure)） | `lib/typert.remote-client.js:197` | `packages/feedback/message-feedback/index.go:624` |

### `@deepseek-ai/dsh-office-kit`

Go 实现：`packages/document/office-kit/`

一致（1）：`officeKit/generation`

部分一致、部分无法静态比对（1）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `officeKit/render` | data（opaque vs unresolved(自定义 MarshalJSON：gateway.Bytes)） | `lib/typert.remote-client.js:88` | `packages/document/office-kit/index.go:1084` |

### `@deepseek-ai/dsh-permission-presets`

Go 实现：`packages/interaction/permission-presets/`

一致（2）：`permissionPresets/catalog`、`permissionPresets/set`

### `@deepseek-ai/dsh-plugin-manager`

Go 实现：`packages/boot/plugin-manager/`

一致（2）：`pluginManager/cancelInstall`、`pluginManager/registries`

部分一致、部分无法静态比对（13）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `pluginManager/inspect` | （DSH union(2) vs Go unresolved(自定义 MarshalJSON：PluginSpecInspection)） | `lib/typert.remote-client.js:686` | `packages/boot/plugin-manager/index.go:217` |
| `pluginManager/installBundle` | error.incompatible.[].requirements（opaque vs opaque）；packageResult.incompatible.[].requirements（opaque vs opaque）；registries.[]（DSH union(2) vs Go string） | `lib/typert.remote-client.js:737` | `packages/boot/plugin-manager/index.go:223` |
| `pluginManager/listBundles` | [].meta.title（DSH union(2) vs Go unresolved(自定义 MarshalJSON：pm.LocalizedText)）；[].meta.description（DSH union(2) vs Go unresolved(自定义 MarshalJSON：pm.LocalizedText)）；[].error.incompatible.[].requirements（opaque vs opaque）；[].rows.[].meta.title（DSH union(2) vs Go unresolved(自定义 MarshalJSON：pm.LocalizedText)）；[].rows.[].meta.description（DSH union(2) vs Go unresolved(自定义 MarshalJSON：pm.LocalizedText)） | `lib/typert.remote-client.js:787` | `packages/boot/plugin-manager/index.go:202` |
| `pluginManager/listPlugins` | []（DSH 联合类型，按分支覆盖检查）；[].meta.title（DSH union(2) vs Go unresolved(自定义 MarshalJSON：pm.LocalizedText)）；[].meta.description（DSH union(2) vs Go unresolved(自定义 MarshalJSON：pm.LocalizedText)）；[].fiberPhase（DSH union(6) vs Go string）；[].readOnlyReason（unresolved(z.never) vs string） | `lib/typert.remote-client.js:802` | `packages/boot/plugin-manager/index.go:196` |
| `pluginManager/listVersionExemptions` | exemptions（opaque vs opaque） | `lib/typert.remote-client.js:817` | `packages/boot/plugin-manager/index.go:211` |
| `pluginManager/listVersions` | （DSH 联合类型，按分支覆盖检查）；registry（DSH union(2) vs Go string）；attempts.[].registry（DSH union(2) vs Go string）；versions.[].incompatible.requirements（opaque vs opaque） | `lib/typert.remote-client.js:832` | `packages/boot/plugin-manager/index.go:220` |
| `pluginManager/readBundleDetail` | （DSH 联合类型，按分支覆盖检查） | `lib/typert.remote-client.js:883` | `packages/boot/plugin-manager/index.go:238` |
| `pluginManager/removeBundle` | error.incompatible.[].requirements（opaque vs opaque）；packageResult.incompatible.[].requirements（opaque vs opaque）；registries.[]（DSH union(2) vs Go string） | `lib/typert.remote-client.js:965` | `packages/boot/plugin-manager/index.go:229` |
| `pluginManager/setBundleEnabled` | error.incompatible.[].requirements（opaque vs opaque）；packageResult.incompatible.[].requirements（opaque vs opaque）；registries.[]（DSH union(2) vs Go string） | `lib/typert.remote-client.js:997` | `packages/boot/plugin-manager/index.go:205` |
| `pluginManager/setPluginEnabled` | error.incompatible.[].requirements（opaque vs opaque）；packageResult.incompatible.[].requirements（opaque vs opaque）；registries.[]（DSH union(2) vs Go string） | `lib/typert.remote-client.js:1046` | `packages/boot/plugin-manager/index.go:199` |
| `pluginManager/setVersionExemption` | error.incompatible.[].requirements（opaque vs opaque）；packageResult.incompatible.[].requirements（opaque vs opaque）；registries.[]（DSH union(2) vs Go string） | `lib/typert.remote-client.js:1095` | `packages/boot/plugin-manager/index.go:214` |
| `pluginManager/updateBundle` | result.error.incompatible.[].requirements（opaque vs opaque）；result.packageResult.incompatible.[].requirements（opaque vs opaque）；result.registries.[]（DSH union(2) vs Go string）；restore.error.incompatible.[].requirements（opaque vs opaque）；restore.packageResult.incompatible.[].requirements（opaque vs opaque）；restore.registries.[]（DSH union(2) vs Go string） | `lib/typert.remote-client.js:1179` | `packages/boot/plugin-manager/index.go:226` |
| `pluginManager/waitForInstall` | （DSH 联合类型，按分支覆盖检查）；error.incompatible.[].requirements（opaque vs opaque）；packageResult.incompatible.[].requirements（opaque vs opaque）；registries.[]（DSH union(2) vs Go string） | `lib/typert.remote-client.js:1246` | `packages/boot/plugin-manager/index.go:232` |

### `@deepseek-ai/dsh-plugin-market`

Go 实现：`packages/boot/plugin-market/`

一致（1）：`pluginMarket/setIndexes`

部分一致、部分无法静态比对（3）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `pluginMarket/listIndexes` | [].title（DSH union(2) vs Go unresolved(自定义 MarshalJSON：pm.LocalizedText)）；[].description（DSH union(2) vs Go unresolved(自定义 MarshalJSON：pm.LocalizedText)） | `lib/typert.remote-client.js:197` | `packages/boot/plugin-market/index.go:358` |
| `pluginMarket/readEntryDetail` | （DSH 联合类型，按分支覆盖检查） | `lib/typert.remote-client.js:212` | `packages/boot/plugin-market/index.go:361` |
| `pluginMarket/search` | title（DSH union(2) vs Go unresolved(自定义 MarshalJSON：pm.LocalizedText)）；description（DSH union(2) vs Go unresolved(自定义 MarshalJSON：pm.LocalizedText)）；metadata.categories（opaque vs unresolved(自定义 MarshalJSON：Record)）；metadata.labels（opaque vs unresolved(自定义 MarshalJSON：Record)）；metadata.sortKeys（opaque vs unresolved(自定义 MarshalJSON：Record)）；entries.[].versions.[].compatibility（DSH union(2) vs Go unresolved(自定义 MarshalJSON：MarketCompatibility)）；entries.[].versions.[].source（DSH 联合类型，按分支覆盖检查）；entries.[].versions.[].source.type（unresolved(zod 表达式无法解析) vs string）；entries.[].versions.[].source.registry（unresolved(zod 表达式无法解析) vs string）；entries.[].versions.[].source.url（unresolved(zod 表达式无法解析) vs string）；entries.[].versions.[].source.commit（unresolved(zod 表达式无法解析) vs string）；entries.[].versions.[].source.path（unresolved(zod 表达式无法解析) vs string）；entries.[].title（DSH union(2) vs Go unresolved(自定义 MarshalJSON：pm.LocalizedText)）；entries.[].description（DSH union(2) vs Go unresolved(自定义 MarshalJSON：pm.LocalizedText)）；entries.[].metadata.sortKeys（opaque vs unresolved(自定义 MarshalJSON：Record)）；nextOffset（DSH union(2) vs Go number） | `lib/typert.remote-client.js:313` | `packages/boot/plugin-market/index.go:364` |

### `@deepseek-ai/dsh-plugin-recommendations`

Go 实现：`packages/extensions/plugin-recommendations/`

部分一致、部分无法静态比对（1）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `pluginRecommendations/describe` | （DSH 联合类型，按分支覆盖检查）；title（DSH union(2) vs Go unresolved(自定义 MarshalJSON：pm.LocalizedText)）；description（DSH union(2) vs Go unresolved(自定义 MarshalJSON：pm.LocalizedText)）；connector（opaque vs boolean） | `lib/typert.remote-client.js:41` | `packages/extensions/plugin-recommendations/index.go:470` |

### `@deepseek-ai/dsh-read-aloud`

Go 实现：`packages/experimental/read-aloud/`

一致（5）：`readAloud/configure`、`readAloud/follow`、`readAloud/plan`、`readAloud/sample`、`readAloud/synthesize`

### `@deepseek-ai/dsh-schedule`

Go 实现：`packages/schedule/schedule/`

一致（2）：`schedule/deleteInactive`、`schedule/deliveryLimits`

部分一致、部分无法静态比对（7）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `schedule/catalog` | []（DSH 联合类型，按分支覆盖检查）；[].target（DSH 联合类型，按分支覆盖检查） | `lib/typert.remote-client.js:1893` | `packages/schedule/schedule/index.go:1362` |
| `schedule/create` | （DSH union(7) vs Go opaque） | `lib/typert.remote-client.js:1908` | `packages/schedule/schedule/index.go:1346` |
| `schedule/edit` | （DSH union(10) vs Go opaque） | `lib/typert.remote-client.js:1972` | `packages/schedule/schedule/index.go:1386` |
| `schedule/history` | （DSH union(2) vs Go opaque） | `lib/typert.remote-client.js:2006` | `packages/schedule/schedule/index.go:1370` |
| `schedule/list` | items.[]（DSH 联合类型，按分支覆盖检查）；items.[].target（DSH 联合类型，按分支覆盖检查） | `lib/typert.remote-client.js:2039` | `packages/schedule/schedule/index.go:1354` |
| `schedule/run` | （DSH union(9) vs Go opaque） | `lib/typert.remote-client.js:2072` | `packages/schedule/schedule/index.go:1378` |
| `schedule/view` | （DSH union(8) vs Go opaque） | `lib/typert.remote-client.js:2105` | `packages/schedule/schedule/index.go:1366` |

### `@deepseek-ai/dsh-session-reference`

Go 实现：`packages/context/session-reference/`

一致（1）：`sessionReferenceResolver/candidates`

### `@deepseek-ai/dsh-subagent`

Go 实现：`packages/subagent/subagent/`

一致（3）：`subagents/interruptByUser`、`subagents/prompt`、`subagents/selectModelByUser`

### `@deepseek-ai/dsh-user-questions`

Go 实现：`packages/interaction/user-questions/`

一致（2）：`userQuestions/answer`、`userQuestions/attachWait`

### `@deepseek-ai/dsh-web`

Go 实现：`packages/web/web/`

部分一致、部分无法静态比对（1）：

| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |
| --- | --- | --- | --- |
| `web/listProviders` | search.[].description（DSH union(2) vs Go unresolved(自定义 MarshalJSON：packagemanifest.LocalizedText)）；fetch.[].description（DSH union(2) vs Go unresolved(自定义 MarshalJSON：packagemanifest.LocalizedText)） | `lib/typert.remote-client.js:27` | `packages/web/web/index.go:342` |

## 无法静态解析 / 其它提示

无。

## 比对规则

- **配对**：两边都以 `命名空间/方法` 为线身份（与包归属无关），同名的按文件排序逐一配对，多出来的算「仅某一边有」。
  Go 侧把命名空间写成函数参数（`gateway.Unary(service, …)`）时，若同包 DSH 描述符里恰有同名方法，则用它的命名空间补全并记为「推断」，不当作静态事实。
- **种类**：DSH 的 `mode`（unary / stream）必须与 Go 的 `gateway.Unary` / `gateway.Stream` 一致。
- **参数**：按顺序比较 `name` 与 wire 名（Go 的 `wire=` 标签，lookup 参数的 wire 取自 `gateway.LookupDefinition`），并比较是否为 lookup 参数。数量、顺序、任一名称不同都算拦截项。
- **结果**：递归比较字段名集合（JSON 字段顺序不影响线格式）、primitive 类型，以及「必填/可缺省」。`T | null` 按 `T` 比较；`oneOf` 只有一个非 null 分支时同样按该分支比较。
  - 拦截项：DSH 必有而 Go 没有的字段、Go 标了 `omitempty` 的必填字段、DSH `additionalProperties:false` 时多出的 Go 字段、种类或 primitive 类型不同、DSH 联合类型某一分支的必有字段 Go 未覆盖。
  - 提示项：DSH 可缺省而 Go 总是发送、Go 多出的字段（DSH 结构允许额外键）、DSH 联合分支里可缺省的字段 Go 未覆盖、联合分支内的「必填但 Go 标 omitempty」。
- **不判差异**：任一侧形状静态不可知（`any`、`json.RawMessage`、外部类型、自定义 `MarshalJSON`、递归类型、嵌套深于 14 层、`z.record`/`z.instanceof` 等）时，该分支只记录到「无法静态解析」，绝不当作「没有字段」。
- 本工具只读：不构建、不运行、不写产品代码，唯一输出是本文件。

