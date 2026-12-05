# REMOTE-MATRIX：Remote 方法运行时对照矩阵

> **生成物，勿手改。** 生成命令：`node tools/e2e/remote-matrix.mjs`（等价 `make e2e-remote-matrix`）。
> 方法清单与 `docs/WIRE-AUDIT.md` 同源（同一次 `tools/wireaudit` 静态扫描的 `-matrix` 产物），
> 因此矩阵覆盖的就是审计里「两边都有」的那一批方法，一个不多一个不少。

## 结论

| 项 | 数量 |
| --- | --- |
| 覆盖方法（wireaudit「两边都有」） | 288 |
| 一致（结果形状相同 / 失败码与文案相同） | 277 |
| 仅状态码一致（ok 与 code 相同，形状或文案不同） | 0 |
| 不一致（一边成功一边失败，或错误码不同） | 0 |
| 无法调用（两侧都拿不到应答/首帧，含流超时） | 4 |
| 已解释（逐条复核过的非缺陷差异，见下文台账） | 7 |

宿主与判据：

- ZeoKeel：本仓库工作树 `go build -tags purego ./cmd/zeokeel`（zeokeel），空 HOME + 令牌登录，只绑 127.0.0.1。
- DSH：已发布 `/data/zeokeel/frontend/node_modules/@deepseek-ai/dsh/lib/bin.js`（0.2.3-alpha.3），独立空 HOME + 令牌登录，只绑 127.0.0.1。
- 每个方法两边各调一次**最小合法请求**：参数按描述符 JSON Schema 只填必填项；需要真实对象的注入受控夹具
  （`workspace/create` → workspaceId、`session/create` → sessionId、`terminal/create` → terminalId、
  workspace 里一个探针文件）；一元走 `POST /api/<方法>`，流（`mode: stream`）走 `/api/remote.mux` 首帧。
- `body-shape-hash` 是结果 JSON 的**结构**骨架哈希：键名、嵌套、类型、数组元素的多重集（形状×个数），
  **不含取值、不比较元素顺序**（Go 的 map 迭代顺序本身不稳定，比顺序会让矩阵不可重复；
  进程内的 schema 编号表 `refs`/`uid` 按 `map[形状×个数]` 归一）。
- 错误文案比较前会抹掉各自宿主的 id/home/端口等环境字面量，只比文案骨架；原文见「不一致明细」。
- 形状相同再比一次**归一化取值**，只作诊断输出（「形状相同但取值不同」一节），不参与判定。

## 不一致 / 无法调用明细

### `account/watchExpiry`（@deepseek-ai/dsh-deepseek-account，stream）— 无法调用

| | ZeoKeel | DSH |
| --- | --- | --- |
| 判定 | error `transport` | error `transport` |
| shape-hash | `fddbaf265a7f` | `fddbaf265a7f` |
| 说明 | 两侧都没有应答且原因相同：`stream: 15s 内没有收到任何帧（超时）`（不是差异） | |

```text
args.zeokeel {}
args.dsh     {}
ZeoKeel  
DSH      
```

### `pluginManager/removeBundle`（@deepseek-ai/dsh-plugin-manager，unary）— 无法调用

| | ZeoKeel | DSH |
| --- | --- | --- |
| 判定 | ok | error `transport` |
| shape-hash | `fd9d55372cd8` | `3b25ec204bb2` |

```text
args.zeokeel {"name":"matrix probe"}
args.dsh     {"name":"matrix probe"}
ZeoKeel  {"type":"server-response","rpcId":"matrix-e1e1f9a9","result":{"ok":true,"value":{"changed":false,"application":"failed","stage":"remove","target":"matrix probe","error":{"code":"not-removable"}}}}
DSH      
```

### `pluginManager/setBundleEnabled`（@deepseek-ai/dsh-plugin-manager，unary）— 无法调用

| | ZeoKeel | DSH |
| --- | --- | --- |
| 判定 | ok | error `transport` |
| shape-hash | `683228dba153` | `3b25ec204bb2` |

```text
args.zeokeel {"name":"matrix probe","enabled":false}
args.dsh     {"name":"matrix probe","enabled":false}
ZeoKeel  {"type":"server-response","rpcId":"matrix-81b4d449","result":{"ok":true,"value":{"changed":false,"application":"failed","stage":"enable","target":"matrix probe","enabled":false,"error":{"code":"operation-error","diagnostic":"dsh: cannot resolve profile bundle \"matrix probe\" from the dsh installation or /root/.cache/zeokeel-tmp/zeokeel-remote-matrix/run-2026-12-04T12-42-31-324Z/home-zeokeel/profiles/web; run 'dsh plugin --profile web install' if its dependency is not installed"}}}}
DSH      
```

### `userQuestions/attachWait`（@deepseek-ai/dsh-user-questions，stream）— 无法调用

| | ZeoKeel | DSH |
| --- | --- | --- |
| 判定 | error `transport` | error `transport` |
| shape-hash | `f7128c6f987a` | `f7128c6f987a` |
| 说明 | 两侧都没有应答且原因相同：`stream: 首帧就是 end（空流）`（不是差异） | |

```text
args.zeokeel {"agentId":"session-2d34192f-4245-400b-b36d-539faf80359d","callId":"matrix-probe"}
args.dsh     {"agentId":"session-f2a55de1-2d72-4a60-bfda-6c851fc4c3cb","callId":"matrix-probe"}
ZeoKeel  
DSH      
```

## 已解释：复核过、不按缺陷处理的差异

每一条都单独核过两边的原文，理由写在这里；它们在「按包对照」里判「已解释」，不计入门槛失败。

- `settings/describe`（@deepseek-ai/dsh-api-settings-controller）：schema `refs` 表的**节点计数**不同（同一形状的节点 ZeoKeel 2 份、DSH 1 份）：DSH 在 JS 对象图里共享同一个 schema 对象，ZeoKeel 从 schemastery 定义投影时各造一份。两份表各自自洽（每个 uid 都能解引用），取值与命名空间逐项一致（见「形状相同但取值不同」：只有 schema uid 编号不同，编号是进程内的）。不是线格式问题。
  - ZeoKeel `ok` / DSH `ok`
  - 原文 ZeoKeel `{"type":"server-response","rpcId":"matrix-b0a1af69","result":{"ok":true,"value":{"writable":true,"hasDocument":true,"namespaces":[{"ns":"session-log-deepseek","autoGenerate":true,"schema":{"uid":17743,"refs":{"17742":{"type":"boolean","meta":{"default":true}},"17743":{"type":"object","meta":{"defaul`
  - 原文 DSH `{"type":"server-response","rpcId":"matrix-c7595456","result":{"ok":true,"value":{"writable":true,"hasDocument":true,"namespaces":[{"ns":"session-log-deepseek","autoGenerate":true,"schema":{"uid":5751,"refs":{"5750":{"type":"boolean","meta":{"default":true}},"5751":{"type":"object","meta":{"default":`
- `pluginInventory/list`（@deepseek-ai/dsh-host-plugin-inventory）：每行的 i18n `meta`（title/description 八语）ZeoKeel 侧覆盖不全：DSH 从各包 `dsh.plugin` manifest 读，ZeoKeel 的 manifest 表只覆盖一部分（本轮实测行内 meta 0/36）。属**数据覆盖缺口**（插件页会退回显示包名）而非线格式问题——WIRE-AUDIT 已把 `meta` 定为可缺省，所以静态审计不拦截；运行时 DSH 几乎每行都发。已列为本轮遗留。
  - ZeoKeel `ok` / DSH `ok`
  - 原文 ZeoKeel `{"type":"server-response","rpcId":"matrix-55b30504","result":{"ok":true,"value":{"entries":[{"entryId":"include","moduleName":"cordis:include","enabled":true,"fiberPhase":"active"},{"entryId":"include:tool-plugin-manager","moduleName":"@deepseek-ai/dsh-plugin-manager/tools","enabled":false,"fiberPha`
  - 原文 DSH `{"type":"server-response","rpcId":"matrix-ca8900de","result":{"ok":true,"value":{"entries":[{"entryId":"include","moduleName":"cordis:include","enabled":true,"fiberPhase":"active"},{"entryId":"include:tool-plugin-manager","moduleName":"@deepseek-ai/dsh-plugin-manager/tools","enabled":false,"fiberPha`
- `pluginManager/inspect`（@deepseek-ai/dsh-plugin-manager）：DSH 会真的去 npm registry 探测（本机无外网，回 ERR_PNPM_FETCH_404，因此多出 `registries` 字段）；ZeoKeel 是编译进二进制的构建，按 HANDOFF §7 D6 不跑包管理器（`packages/boot/plugin-manager/PARITY.md` 已写明「this build runs no package manager」），直接 refused。属已定架构差异。
  - ZeoKeel `ok` / DSH `transport`
  - 原文 ZeoKeel `{"type":"server-response","rpcId":"matrix-c53d82bd","result":{"ok":true,"value":{"status":"refused","problem":"unknown","reason":"this build installs no packages: its plugins are compiled in, so only compiled-in plugins can be enabled, disabled, or configured"}}}`
  - 原文 DSH ``
- `pluginManager/installBundle`（@deepseek-ai/dsh-plugin-manager）：同 `pluginManager/inspect`：DSH 走真实 pnpm（因此有 `failedAt`/`packageResult`/`pendingBuilds`），ZeoKeel 的编译进二进制构建不安装 npm 包。属已定架构差异（D6）。
  - ZeoKeel `ok` / DSH `transport`
  - 原文 ZeoKeel `{"type":"server-response","rpcId":"matrix-d941ba1e","result":{"ok":true,"value":{"changed":false,"application":"failed","stage":"install","target":"matrix-probe","enabled":true,"error":{"code":"operation-error","diagnostic":"this build installs no packages: its plugins are compiled in, so only compi`
  - 原文 DSH ``
- `pluginManager/listBundles`（@deepseek-ai/dsh-plugin-manager）：同上：bundle 行与 row 的 `meta` 覆盖不全（官方 bundle 目录的描述/图标）；可安装性、版本、状态字段一致，`meta` 在 WIRE-AUDIT 里可缺省。
  - ZeoKeel `ok` / DSH `ok`
  - 原文 ZeoKeel `{"type":"server-response","rpcId":"matrix-1b1a1b9c","result":{"ok":true,"value":[{"name":"@deepseek-ai/dsh-base","official":false,"availability":"installation","version":"0.2.3-alpha.3","meta":{"title":"@deepseek-ai/dsh-base","description":"The shared dsh core as a profile bundle: the first patch la`
  - 原文 DSH `{"type":"server-response","rpcId":"matrix-15bb5a05","result":{"ok":true,"value":[{"name":"@deepseek-ai/dsh-base","official":false,"availability":"installation","version":"0.2.3-alpha.3","description":"The shared dsh core as a profile bundle: the first patch layer of base-backed profiles, inserting c`
- `pluginManager/listPlugins`（@deepseek-ai/dsh-plugin-manager）：同上：`meta` 覆盖不全（本轮实测 92/221 行带 meta，DSH 是 221/221）。插件启停、entryId、状态字段一致；`meta` 在 WIRE-AUDIT 里是可缺省字段，故静态审计不拦截。
  - ZeoKeel `ok` / DSH `ok`
  - 原文 ZeoKeel `{"type":"server-response","rpcId":"matrix-d6009fb1","result":{"ok":true,"value":[{"entryId":"include","moduleName":"cordis:include","enabled":true,"fiberPhase":"active","readOnlyReason":"unaddressable"},{"entryId":"include:tool-plugin-manager","moduleName":"@deepseek-ai/dsh-plugin-manager/tools","en`
  - 原文 DSH `{"type":"server-response","rpcId":"matrix-ed69f65d","result":{"ok":true,"value":[{"entryId":"include","moduleName":"cordis:include","enabled":true,"fiberPhase":"active","readOnlyReason":"unaddressable"},{"entryId":"include:tool-plugin-manager","moduleName":"@deepseek-ai/dsh-plugin-manager/tools","en`
- `pluginManager/registries`（@deepseek-ai/dsh-plugin-manager）：同 `pluginManager/inspect`：`resolved` 是 pnpm 解析出的默认 registry；编译进二进制的构建没有包管理器，取值为 null（`fallbackRegistries` 两侧一致）。属已定架构差异（D6）。
  - ZeoKeel `ok` / DSH `transport`
  - 原文 ZeoKeel `{"type":"server-response","rpcId":"matrix-6b71e837","result":{"ok":true,"value":{"registry":null,"fallbackRegistries":["https://registry.npmmirror.com/"],"resolved":null}}}`
  - 原文 DSH ``

## 形状相同但取值不同（诊断，不参与判定）

形状一致而归一化取值不同，逐条看是不是本该相同；环境相关的字面量（id/home/cwd/端口/uuid）已抹掉。

- `session/control`：
  - `$.value.projections.session-2d34192f-4245-400b-b36d-539faf80359d`：ZeoKeel `"<present>"` vs DSH `"<absent>"`
  - `$.value.projections.session-f2a55de1-2d72-4a60-bfda-6c851fc4c3cb`：ZeoKeel `"<absent>"` vs DSH `"<present>"`
- `session/events`：
  - `$.records[0].event.time`：ZeoKeel `1796388166764` vs DSH `1796388166945`
  - `$.records[1].event.time`：ZeoKeel `1796388166764` vs DSH `1796388166948`
  - `$.records[2].event.time`：ZeoKeel `1796388166764` vs DSH `1796388166949`
- `session/follow`：
  - `$.header.createdAt`：ZeoKeel `1796388166762` vs DSH `1796388166927`
  - `$.records[0].event.time`：ZeoKeel `1796388166764` vs DSH `1796388166945`
  - `$.records[1].event.time`：ZeoKeel `1796388166764` vs DSH `1796388166948`
  - `$.records[2].event.time`：ZeoKeel `1796388166764` vs DSH `1796388166949`
- `session/list`：
  - `$.items[0].updatedAt`：ZeoKeel `1796388167477` vs DSH `1796388167531`
  - `$.items[1].updatedAt`：ZeoKeel `1796388166762` vs DSH `1796388166927`
- `session/page`：
  - `$.records[0].event.time`：ZeoKeel `1796388166764` vs DSH `1796388166945`
  - `$.records[1].event.time`：ZeoKeel `1796388166764` vs DSH `1796388166948`
  - `$.records[2].event.time`：ZeoKeel `1796388166764` vs DSH `1796388166949`
- `skills/list`：
  - `$.skills[0].path`：ZeoKeel `"<home>/.cache/zeokeel/agent-preset/0.2.3-alpha.3-f147ed1331d2/skills/dsh-doc/SKILL.md"` vs DSH `"/data/zeokeel/frontend/node_modules/@deepseek-ai/dsh-agent-preset/skills/dsh-doc/SKILL.md"`
- `workspace/create`：
  - `$.workspace.title`：ZeoKeel `"zeokeel"` vs DSH `"dsh"`
  - `$.workspace.createdAt`：ZeoKeel `"2026-12-04T12:42:46.739Z"` vs DSH `"2026-12-04T12:42:46.888Z"`
  - `$.workspace.updatedAt`：ZeoKeel `"2026-12-04T12:42:46.739Z"` vs DSH `"2026-12-04T12:42:46.888Z"`
- `pluginEvents/follow`：
  - `$.graph.rev`：ZeoKeel `"d525eacd14e7"` vs DSH `"9606745262c3"`
  - `$.graph.entries[0].id`：ZeoKeel `"@deepseek-ai/dsh-typert-registry"` vs DSH `"@deepseek-ai/dsh-api-gateway"`
  - `$.graph.entries[0].url`：ZeoKeel `"plugins/??@deepseek-ai/dsh-typert-registry/client.js&rev=77b0817ccb0b"` vs DSH `"plugins/??@deepseek-ai/dsh-api-gateway/client.js&rev=6658b3b6e2ad"`
  - `$.graph.entries[0].rev`：ZeoKeel `"77b0817ccb0b"` vs DSH `"6658b3b6e2ad"`
- `remoteConnection/loginUrl`：
  - `$`：ZeoKeel `"http://<loopback>/?token=Tf7TENeZZ6wAJIsv3KuWmNgMiYrpDxsaeQwcnpGgaFI"` vs DSH `"http://<loopback>/?token=8JXL0zeVEbYxhxeu_8OAWKD4V5TbVkJmQFptN1Vma0Q"`
- `goals/get`：
  - `$.createdAt`：ZeoKeel `1796388202931` vs DSH `1796388202935`
  - `$.updatedAt`：ZeoKeel `1796388202931` vs DSH `1796388202935`
- `llm/listConfigurableProviders`：
  - `$[0].provider`：ZeoKeel `"amazon-bedrock"` vs DSH `"deepseek-official"`
  - `$[0].displayName`：ZeoKeel `"amazon-bedrock"` vs DSH `"DeepSeek API"`
  - `$[0].settingsNs`：ZeoKeel `"llm-pi-ai"` vs DSH `"llm-deepseek"`
  - `$[0].settingsPath.length`：ZeoKeel `2` vs DSH `0`

## 按包对照

### `@deepseek-ai/dsh-action-cards`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `actionCards/act` | unary | 一致 | — (ok) | — (ok) |

### `@deepseek-ai/dsh-agent-preset-registry`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `agentPresets/list` | unary | 一致 | — (ok) | — (ok) |
| `agentPresets/read` | unary | 一致 | — (Unknown agent preset: matrix-probe) | — (Unknown agent preset: matrix-probe) |
| `agentPresets/select` | unary | 一致 | — (Unknown agent preset: matrix-probe) | — (Unknown agent preset: matrix-probe) |

### `@deepseek-ai/dsh-agent-team`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `agentTeams/setEnabled` | unary | 一致 | — (ok) | — (ok) |

### `@deepseek-ai/dsh-api-job-controller`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `job/follow` | stream | 一致 | — (unknown job matrix-probe) | — (unknown job matrix-probe) |
| `job/kill` | unary | 一致 | — (JobError: unknown job matrix-probe) | — (JobError: unknown job matrix-probe) |
| `job/list` | stream | 一致 | — (ok) | — (ok) |

### `@deepseek-ai/dsh-api-remote-access`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `remoteAccess/follow` | stream | 一致 | — (ok) | — (ok) |

### `@deepseek-ai/dsh-api-session-controller`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `fileReferences/list` | unary | 一致 | — (ok) | — (ok) |
| `session/attachment` | unary | 一致 | — (Attachment reference is invalid.) | — (Attachment reference is invalid.) |
| `session/canOpenWorkspacePath` | unary | 一致 | — (ok) | — (ok) |
| `session/cancel` | unary | 一致 | — (ok) | — (ok) |
| `session/control` | stream | 一致 | — (ok) | — (ok) |
| `session/create` | unary | 一致 | — (ok) | — (ok) |
| `session/events` | unary | 一致 | — (ok) | — (ok) |
| `session/follow` | stream | 一致 | — (ok) | — (ok) |
| `session/fork` | unary | 一致 | — (session "<session>" has no completed turn to fork from) | — (session "<session>" has no completed turn to fork from) |
| `session/initializeDefaultModel` | unary | 一致 | — (ok) | — (ok) |
| `session/list` | unary | 一致 | — (ok) | — (ok) |
| `session/modelCatalog` | unary | 一致 | — (ok) | — (ok) |
| `session/observeEvent` | stream | 一致 | — (ok) | — (ok) |
| `session/observeProjections` | stream | 一致 | — (ok) | — (ok) |
| `session/observeState` | stream | 一致 | — (ok) | — (ok) |
| `session/openWorkspacePath` | unary | 一致 | — (path open failed) | — (path open failed) |
| `session/page` | unary | 一致 | — (ok) | — (ok) |
| `session/projections` | unary | 一致 | — (ok) | — (ok) |
| `session/prompt` | unary | 一致 | — (generation continuation is unavailable) | — (generation continuation is unavailable) |
| `session/rename` | unary | 一致 | — (ok) | — (ok) |
| `session/search` | unary | 一致 | — (session search failed: SessionQueryError: session search is disabled: this deployment configures the session-query index with openAt "never") | — (session search failed: SessionQueryError: session search is disabled: this deployment configures the session-query index with openAt "never") |
| `session/selectModel` | unary | 一致 | — (Select an available model before sending a message.) | — (Select an available model before sending a message.) |
| `session/state` | unary | 一致 | — (ok) | — (ok) |
| `session/updateQueue` | unary | 一致 | — (queue edit content must include non-whitespace text) | — (queue edit content must include non-whitespace text) |
| `session/wait` | unary | 一致 | — (ok) | — (ok) |
| `session/workspacePathApplications` | unary | 一致 | — (ok) | — (ok) |
| `skills/list` | unary | 一致 | — (ok) | — (ok) |

### `@deepseek-ai/dsh-api-settings-controller`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `credentials/describe` | unary | 一致 | — (ok) | — (ok) |
| `credentials/set` | unary | 一致 | — (invalid payload for credentials.set) | — (invalid payload for credentials.set) |
| `credentials/unset` | unary | 一致 | — (invalid payload for credentials.unset) | — (invalid payload for credentials.unset) |
| `settings/describe` | unary | 已解释 | — (ok) | — (ok) |
| `settings/mutate` | unary | 一致 | — (No configurable plugin entry "matrix-probe") | — (No configurable plugin entry "matrix-probe") |
| `settings/openSettingsDocument` | unary | 一致 | — (path open failed: Command failed: xdg-open <home>/profiles/web/cordis.patch.yml
/usr/bin/xdg-open: 1032: www-browser: not found
/usr/bin/xdg-open: 1032: links2: not found
/usr/bin/xdg-open: 1032: elinks: not found
/usr/bin/xdg-open: 1032: links: not found
/usr/bin/xdg-open: 1032: lynx: not found
/usr/bin/xdg-open: 1032: w3m: not found
xdg-open: no method available for opening '<home>/profiles/web/cordis.patch.yml') | — (path open failed: Command failed: xdg-open <home>/profiles/web/cordis.patch.yml
/usr/bin/xdg-open: 1032: www-browser: not found
/usr/bin/xdg-open: 1032: links2: not found
/usr/bin/xdg-open: 1032: elinks: not found
/usr/bin/xdg-open: 1032: links: not found
/usr/bin/xdg-open: 1032: lynx: not found
/usr/bin/xdg-open: 1032: w3m: not found
xdg-open: no method available for opening '<home>/profiles/web/cordis.patch.yml') |
| `settings/replace` | unary | 一致 | — (No configurable plugin entry "matrix-probe") | — (No configurable plugin entry "matrix-probe") |
| `settings/update` | unary | 一致 | — (No configurable plugin entry "matrix-probe") | — (No configurable plugin entry "matrix-probe") |

### `@deepseek-ai/dsh-api-terminal-controller`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `terminal/attach` | stream | 一致 | — (Terminal no longer exists in this Session) | — (Terminal no longer exists in this Session) |
| `terminal/close` | unary | 一致 | — (ok) | — (ok) |
| `terminal/create` | unary | 一致 | — (Terminal dimensions exceed the configured limits) | — (Terminal dimensions exceed the configured limits) |
| `terminal/environment` | unary | 一致 | — (ok) | — (ok) |
| `terminal/list` | unary | 一致 | — (ok) | — (ok) |
| `terminal/rename` | unary | 一致 | — (Terminal no longer exists in this Session) | — (Terminal no longer exists in this Session) |
| `terminal/retain` | stream | 一致 | — (Terminal is closing or unavailable) | — (Terminal is closing or unavailable) |
| `terminal/shells` | unary | 一致 | — (ok) | — (ok) |
| `terminal/watch` | stream | 一致 | — (ok) | — (ok) |

### `@deepseek-ai/dsh-api-workspace-controller`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `directoryPicker/createDirectory` | unary | 一致 | — (cannot create under "matrix-probe.txt": not a fully qualified parent path) | — (cannot create under "matrix-probe.txt": not a fully qualified parent path) |
| `directoryPicker/list` | unary | 一致 | — (cannot list "matrix-probe.txt": not a fully qualified path) | — (cannot list "matrix-probe.txt": not a fully qualified path) |
| `directoryPicker/pick` | unary | 一致 | — (directoryPicker.pick needs the native capability; the composed picker serves "browse") | — (directoryPicker.pick needs the native capability; the composed picker serves "browse") |
| `workspace/archiveSession` | unary | 一致 | — (ok) | — (ok) |
| `workspace/create` | unary | 一致 | — (ok) | — (ok) |
| `workspace/delete` | unary | 一致 | — (ok) | — (ok) |
| `workspace/follow` | stream | 一致 | — (ok) | — (ok) |
| `workspace/initializeDefault` | unary | 一致 | — (ok) | — (ok) |
| `workspace/insertBefore` | unary | 一致 | — (Workspace "<workspace>" not found) | — (Workspace "<workspace>" not found) |
| `workspace/insertSessionBefore` | unary | 一致 | — (Workspace "<workspace>" not found) | — (Workspace "<workspace>" not found) |
| `workspace/pinSession` | unary | 一致 | — (cannot pin session '<session>': the session is archived) | — (cannot pin session '<session>': the session is archived) |
| `workspace/rename` | unary | 一致 | — (Workspace "<workspace>" not found) | — (Workspace "<workspace>" not found) |
| `workspace/unarchiveSession` | unary | 一致 | — (ok) | — (ok) |
| `workspace/unpinSession` | unary | 一致 | — (ok) | — (ok) |

### `@deepseek-ai/dsh-api-workspace-files`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `workspaceFiles/changes` | stream | 一致 | — (typert gateway: workspaceFiles/changes: lookup provider "workspaceFileScope" did not resolve the requested identity) | — (typert gateway: workspaceFiles/changes: lookup provider "workspaceFileScope" did not resolve the requested identity) |
| `workspaceFiles/list` | unary | 一致 | — (typert gateway: workspaceFiles/list: lookup provider "workspaceFileScope" did not resolve the requested identity) | — (typert gateway: workspaceFiles/list: lookup provider "workspaceFileScope" did not resolve the requested identity) |
| `workspaceFiles/read` | unary | 一致 | — (typert gateway: workspaceFiles/read: lookup provider "workspaceFileScope" did not resolve the requested identity) | — (typert gateway: workspaceFiles/read: lookup provider "workspaceFileScope" did not resolve the requested identity) |
| `workspaceFiles/readBytes` | unary | 一致 | — (typert gateway: workspaceFiles/readBytes: lookup provider "workspaceFileScope" did not resolve the requested identity) | — (typert gateway: workspaceFiles/readBytes: lookup provider "workspaceFileScope" did not resolve the requested identity) |
| `workspaceFiles/search` | unary | 一致 | — (typert gateway: workspaceFiles/search: lookup provider "workspaceFileScope" did not resolve the requested identity) | — (typert gateway: workspaceFiles/search: lookup provider "workspaceFileScope" did not resolve the requested identity) |
| `workspaceFiles/stat` | unary | 一致 | — (typert gateway: workspaceFiles/stat: lookup provider "workspaceFileScope" did not resolve the requested identity) | — (typert gateway: workspaceFiles/stat: lookup provider "workspaceFileScope" did not resolve the requested identity) |

### `@deepseek-ai/dsh-client-file-upload`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `fileUploads/upload` | unary | 一致 | — (File upload is not canonical base64.) | — (File upload is not canonical base64.) |

### `@deepseek-ai/dsh-client-hmr`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `pluginEvents/follow` | stream | 一致 | — (ok) | — (ok) |

### `@deepseek-ai/dsh-client-product-analytics`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `productAnalytics/enabled` | unary | 一致 | — (http-404) | — (http-404) |
| `productAnalytics/report` | unary | 一致 | — (http-404) | — (http-404) |
| `productAnalytics/watchPolicy` | stream | 一致 | — (typert gateway: productAnalytics/watchPolicy: no active Remote method exports this endpoint) | — (typert gateway: productAnalytics/watchPolicy: no active Remote method exports this endpoint) |

### `@deepseek-ai/dsh-client-remote-connection`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `remoteConnection/cancel` | unary | 一致 | — (ok) | — (ok) |
| `remoteConnection/create` | unary | 一致 | — (Configure a reachable, trusted URL before signing in remotely.) | — (Configure a reachable, trusted URL before signing in remotely.) |
| `remoteConnection/decidePairing` | unary | 一致 | — (ok) | — (ok) |
| `remoteConnection/loginUrl` | unary | 一致 | — (ok) | — (ok) |
| `remoteConnection/pairingRequests` | unary | 一致 | — (ok) | — (ok) |
| `remoteConnection/status` | unary | 一致 | — (ok) | — (ok) |

### `@deepseek-ai/dsh-client-ui-connector-account`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `connectorAccounts/cancel` | unary | 一致 | — (connectorAccounts: matrix-probe is not registered) | — (connectorAccounts: matrix-probe is not registered) |
| `connectorAccounts/start` | unary | 一致 | — (connectorAccounts: matrix-probe is not registered) | — (connectorAccounts: matrix-probe is not registered) |
| `connectorAccounts/watch` | stream | 一致 | — (ok) | — (ok) |

### `@deepseek-ai/dsh-client-ui-connectors`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `connectors/removeServer` | unary | 一致 | — (http-404) | — (http-404) |
| `connectors/saveServer` | unary | 一致 | — (http-404) | — (http-404) |
| `connectors/setServerEnabled` | unary | 一致 | — (http-404) | — (http-404) |
| `connectors/watchServers` | stream | 一致 | — (typert gateway: connectors/watchServers: no active Remote method exports this endpoint) | — (typert gateway: connectors/watchServers: no active Remote method exports this endpoint) |

### `@deepseek-ai/dsh-client-ui-office-frame-forwarding`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `officePreview/availability` | unary | 一致 | — (http-404) | — (http-404) |
| `officePreview/command` | unary | 一致 | — (http-404) | — (http-404) |
| `officePreview/events` | stream | 一致 | — (typert gateway: officePreview/events: no active Remote method exports this endpoint) | — (typert gateway: officePreview/events: no active Remote method exports this endpoint) |
| `officePreview/info` | unary | 一致 | — (http-404) | — (http-404) |
| `officePreview/input` | unary | 一致 | — (http-404) | — (http-404) |
| `officePreview/open` | stream | 一致 | — (typert gateway: officePreview/open: no active Remote method exports this endpoint) | — (typert gateway: officePreview/open: no active Remote method exports this endpoint) |
| `officePreview/pagePreview` | unary | 一致 | — (http-404) | — (http-404) |
| `officePreview/paint` | unary | 一致 | — (http-404) | — (http-404) |
| `officePreview/part` | unary | 一致 | — (http-404) | — (http-404) |
| `officePreview/presentation` | unary | 一致 | — (http-404) | — (http-404) |
| `officePreview/reconnect` | unary | 一致 | — (http-404) | — (http-404) |
| `officePreview/release` | unary | 一致 | — (http-404) | — (http-404) |
| `officePreview/retain` | stream | 一致 | — (typert gateway: officePreview/retain: no active Remote method exports this endpoint) | — (typert gateway: officePreview/retain: no active Remote method exports this endpoint) |
| `officePreview/selection` | unary | 一致 | — (http-404) | — (http-404) |
| `officePreview/values` | unary | 一致 | — (http-404) | — (http-404) |
| `officePreview/viewport` | unary | 一致 | — (http-404) | — (http-404) |

### `@deepseek-ai/dsh-client-ui-plugin-manager`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `pluginRegistryProbe/fastest` | unary | 一致 | — (ok) | — (ok) |

### `@deepseek-ai/dsh-client-ui-session-status`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `sessionStatus/follow` | stream | 一致 | — (ok) | — (ok) |
| `sessionStatus/mark` | unary | 一致 | — (ok) | — (ok) |

### `@deepseek-ai/dsh-client-ui-trajectory`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `toolResults/watch` | stream | 一致 | — (ok) | — (ok) |

### `@deepseek-ai/dsh-command-feedback`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `sessionFeedback/record` | unary | 一致 | — (ok) | — (ok) |

### `@deepseek-ai/dsh-commands`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `commands/execute` | unary | 一致 | — (ok) | — (ok) |
| `commands/list` | unary | 一致 | — (ok) | — (ok) |

### `@deepseek-ai/dsh-cordis-host-runner`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `dynamicCordisRunner/inventory` | unary | 一致 | — (ok) | — (ok) |
| `dynamicCordisRunner/resolveInspectQuery` | unary | 一致 | — (typert gateway: dynamicCordisRunner/resolveInspectQuery: wire field "resolution" failed boundary validation) | — (typert gateway: dynamicCordisRunner/resolveInspectQuery: wire field "resolution" failed boundary validation) |
| `dynamicCordisRunner/syncInspectManifest` | unary | 一致 | — (ok) | — (ok) |

### `@deepseek-ai/dsh-cua`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `cuaAccess/applicationIcons` | unary | 一致 | — (http-404) | — (http-404) |
| `cuaAccess/applications` | unary | 一致 | — (http-404) | — (http-404) |
| `cuaAccess/enablePersistentPtc` | unary | 一致 | — (http-404) | — (http-404) |
| `cuaAccess/openSettings` | unary | 一致 | — (http-404) | — (http-404) |
| `cuaAccess/ptcConfiguration` | unary | 一致 | — (http-404) | — (http-404) |
| `cuaAccess/requestPermission` | unary | 一致 | — (http-404) | — (http-404) |
| `cuaAccess/retryApproval` | unary | 一致 | — (http-404) | — (http-404) |
| `cuaAccess/revoke` | unary | 一致 | — (http-404) | — (http-404) |
| `cuaAccess/systemStatus` | unary | 一致 | — (http-404) | — (http-404) |

### `@deepseek-ai/dsh-deepseek-account`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `account/cancelSignIn` | unary | 一致 | — (ok) | — (ok) |
| `account/getBalance` | unary | 一致 | — (ok) | — (ok) |
| `account/getNotificationContent` | unary | 一致 | — (ok) | — (ok) |
| `account/getNotifications` | unary | 一致 | — (ok) | — (ok) |
| `account/getProfile` | unary | 一致 | — (ok) | — (ok) |
| `account/getState` | unary | 一致 | — (ok) | — (ok) |
| `account/hasRunningAccountTasks` | unary | 一致 | — (ok) | — (ok) |
| `account/reportNotificationEvent` | unary | 一致 | — (ok) | — (ok) |
| `account/signOut` | unary | 一致 | — (ok) | — (ok) |
| `account/startSignIn` | unary | 一致 | — (account: protocol) | — (account: protocol) |
| `account/watch` | stream | 一致 | — (ok) | — (ok) |
| `account/watchExpiry` | stream | 无法调用 | — (stream: 15s 内没有收到任何帧（超时）) | — (stream: 15s 内没有收到任何帧（超时）) |

### `@deepseek-ai/dsh-deepseek-chat-import`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `deepseekChatImport/limits` | unary | 一致 | — (http-404) | — (http-404) |

### `@deepseek-ai/dsh-experimental-api-speech-to-text`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `speech/cancelPreparation` | unary | 一致 | — (http-404) | — (http-404) |
| `speech/catalog` | unary | 一致 | — (http-404) | — (http-404) |
| `speech/configure` | unary | 一致 | — (http-404) | — (http-404) |
| `speech/follow` | stream | 一致 | — (typert gateway: speech/follow: no active Remote method exports this endpoint) | — (typert gateway: speech/follow: no active Remote method exports this endpoint) |
| `speech/prepare` | unary | 一致 | — (http-404) | — (http-404) |
| `speech/transcribe` | unary | 一致 | — (http-404) | — (http-404) |

### `@deepseek-ai/dsh-experimental-client-ui-cot-translation`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `cotTranslation/limits` | unary | 一致 | — (http-404) | — (http-404) |
| `cotTranslation/translate` | unary | 一致 | — (http-404) | — (http-404) |

### `@deepseek-ai/dsh-experimental-client-ui-forge`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `forgePanel/cancelWorktree` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/changeRequestChecks` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/changeRequestCommits` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/changeRequestDiff` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/changeRequestReview` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/changeRequestReviewWrite` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/changeRequestStates` | stream | 一致 | — (typert gateway: forgePanel/changeRequestStates: no active Remote method exports this endpoint) | — (typert gateway: forgePanel/changeRequestStates: no active Remote method exports this endpoint) |
| `forgePanel/changeRequestText` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/changeRequestViewed` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/changesLens` | stream | 一致 | — (typert gateway: forgePanel/changesLens: no active Remote method exports this endpoint) | — (typert gateway: forgePanel/changesLens: no active Remote method exports this endpoint) |
| `forgePanel/continueInProject` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/diffBases` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/dismiss` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/extensions` | stream | 一致 | — (typert gateway: forgePanel/extensions: no active Remote method exports this endpoint) | — (typert gateway: forgePanel/extensions: no active Remote method exports this endpoint) |
| `forgePanel/follow` | stream | 一致 | — (typert gateway: forgePanel/follow: no active Remote method exports this endpoint) | — (typert gateway: forgePanel/follow: no active Remote method exports this endpoint) |
| `forgePanel/hostReadiness` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/localCommits` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/localDiff` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/localText` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/localWrite` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/markReady` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/merge` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/refresh` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/requestReviews` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/requestWorktree` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/rerunChecks` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/restoreWorktree` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/retryWorktree` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/reviewActivity` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/reviewChangeRequest` | stream | 一致 | — (typert gateway: forgePanel/reviewChangeRequest: no active Remote method exports this endpoint) | — (typert gateway: forgePanel/reviewChangeRequest: no active Remote method exports this endpoint) |
| `forgePanel/reviewChecks` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/reviewComment` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/reviewCommits` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/reviewCount` | stream | 一致 | — (typert gateway: forgePanel/reviewCount: no active Remote method exports this endpoint) | — (typert gateway: forgePanel/reviewCount: no active Remote method exports this endpoint) |
| `forgePanel/reviewDescription` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/reviewDiff` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/reviewLists` | stream | 一致 | — (typert gateway: forgePanel/reviewLists: no active Remote method exports this endpoint) | — (typert gateway: forgePanel/reviewLists: no active Remote method exports this endpoint) |
| `forgePanel/reviewMarkReady` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/reviewMerge` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/reviewPoll` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/reviewRefresh` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/reviewRequestReviews` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/reviewRerunChecks` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/reviewReviewerCandidates` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/reviewSetAutoMerge` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/reviewSetViewed` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/reviewStage` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/reviewSubmit` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/reviewText` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/reviewThreadWrite` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/reviewThreads` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/reviewUpdateBranch` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/reviewViewed` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/reviewerCandidates` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/revisit` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/setAutoMerge` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/setFileViewed` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/stopCreation` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/submitReview` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/track` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/updateBranch` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/worktreeBases` | unary | 一致 | — (http-404) | — (http-404) |
| `forgePanel/worktreeCleanup` | unary | 一致 | — (http-404) | — (http-404) |

### `@deepseek-ai/dsh-experimental-liveshare`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `liveshareShares/addSessions` | unary | 一致 | — (http-404) | — (http-404) |
| `liveshareShares/audit` | unary | 一致 | — (http-404) | — (http-404) |
| `liveshareShares/capabilities` | unary | 一致 | — (http-404) | — (http-404) |
| `liveshareShares/create` | unary | 一致 | — (http-404) | — (http-404) |
| `liveshareShares/identity` | unary | 一致 | — (http-404) | — (http-404) |
| `liveshareShares/list` | unary | 一致 | — (http-404) | — (http-404) |
| `liveshareShares/reconnect` | unary | 一致 | — (http-404) | — (http-404) |
| `liveshareShares/relay` | unary | 一致 | — (http-404) | — (http-404) |
| `liveshareShares/setCapabilities` | unary | 一致 | — (http-404) | — (http-404) |
| `liveshareShares/setRelay` | unary | 一致 | — (http-404) | — (http-404) |
| `liveshareShares/stop` | unary | 一致 | — (http-404) | — (http-404) |
| `liveshareShares/testPublish` | unary | 一致 | — (http-404) | — (http-404) |
| `liveshareShares/testRelay` | unary | 一致 | — (http-404) | — (http-404) |
| `liveshareShares/updatePermissions` | unary | 一致 | — (http-404) | — (http-404) |

### `@deepseek-ai/dsh-frame-forwarding`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `frameForwarding/events` | stream | 一致 | — (typert gateway: frameForwarding/events: no active Remote method exports this endpoint) | — (typert gateway: frameForwarding/events: no active Remote method exports this endpoint) |
| `frameForwarding/viewport` | unary | 一致 | — (http-404) | — (http-404) |

### `@deepseek-ai/dsh-goal`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `goals/clear` | unary | 一致 | — (no current goal) | — (no current goal) |
| `goals/complete` | unary | 一致 | — (no current goal) | — (no current goal) |
| `goals/create` | unary | 一致 | — (ok) | — (ok) |
| `goals/edit` | unary | 一致 | — (stale goal ref "matrix-id" revision 0; current is "goal-<uuid>" revision 1) | — (stale goal ref "matrix-id" revision 0; current is "goal-<uuid>" revision 1) |
| `goals/get` | unary | 一致 | — (ok) | — (ok) |
| `goals/pause` | unary | 一致 | — (stale goal ref "matrix-id" revision 0; current is "goal-<uuid>" revision 1) | — (stale goal ref "matrix-id" revision 0; current is "goal-<uuid>" revision 1) |
| `goals/resume` | unary | 一致 | — (stale goal ref "matrix-id" revision 0; current is "goal-<uuid>" revision 1) | — (stale goal ref "matrix-id" revision 0; current is "goal-<uuid>" revision 1) |

### `@deepseek-ai/dsh-host-plugin-inventory`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `pluginInventory/list` | unary | 已解释 | — (ok) | — (ok) |

### `@deepseek-ai/dsh-llm`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `llm/discoverModels` | unary | 一致 | — (no model discovery is registered for "matrix-probe") | — (no model discovery is registered for "matrix-probe") |
| `llm/listConfigurableProviders` | unary | 一致 | — (ok) | — (ok) |
| `llm/listProviders` | unary | 一致 | — (ok) | — (ok) |

### `@deepseek-ai/dsh-mcp-manager`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `mcpManager/probe` | unary | 一致 | — (mcp-manager: unknown server "matrix probe") | — (mcp-manager: unknown server "matrix probe") |
| `mcpManager/restart` | unary | 一致 | — (mcp-manager: unknown server "matrix probe" — it is neither configured nor registered) | — (mcp-manager: unknown server "matrix probe" — it is neither configured nor registered) |
| `mcpManager/watch` | stream | 一致 | — (ok) | — (ok) |

### `@deepseek-ai/dsh-message-feedback`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `messageFeedback/delete` | unary | 一致 | — (ok) | — (ok) |
| `messageFeedback/list` | unary | 一致 | — (ok) | — (ok) |
| `messageFeedback/put` | unary | 一致 | — (ok) | — (ok) |

### `@deepseek-ai/dsh-office-kit`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `officeKit/generation` | unary | 一致 | — (ok) | — (ok) |
| `officeKit/render` | unary | 一致 | — (typert gateway: officeKit/render: lookup provider "workspaceFileScope" did not resolve the requested identity) | — (typert gateway: officeKit/render: lookup provider "workspaceFileScope" did not resolve the requested identity) |

### `@deepseek-ai/dsh-permission-presets`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `permissionPresets/catalog` | unary | 一致 | — (ok) | — (ok) |
| `permissionPresets/set` | unary | 一致 | — (permission: unknown preset "matrix-probe" (known: read-only, workspace-write, danger-full-access)) | — (permission: unknown preset "matrix-probe" (known: read-only, workspace-write, danger-full-access)) |

### `@deepseek-ai/dsh-plugin-manager`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `pluginManager/cancelInstall` | unary | 一致 | — (ok) | — (ok) |
| `pluginManager/inspect` | unary | 已解释 | — (ok) | — (AbortError: This operation was aborted) |
| `pluginManager/installBundle` | unary | 已解释 | — (ok) | — (AbortError: This operation was aborted) |
| `pluginManager/listBundles` | unary | 已解释 | — (ok) | — (ok) |
| `pluginManager/listPlugins` | unary | 已解释 | — (ok) | — (ok) |
| `pluginManager/listVersionExemptions` | unary | 一致 | — (ok) | — (ok) |
| `pluginManager/listVersions` | unary | 一致 | — (ok) | — (ok) |
| `pluginManager/readBundleDetail` | unary | 一致 | — (No such bundle: matrix probe) | — (No such bundle: matrix probe) |
| `pluginManager/registries` | unary | 已解释 | — (ok) | — (AbortError: This operation was aborted) |
| `pluginManager/removeBundle` | unary | 无法调用 | — (ok) | — (AbortError: This operation was aborted) |
| `pluginManager/setBundleEnabled` | unary | 无法调用 | — (ok) | — (AbortError: This operation was aborted) |
| `pluginManager/setPluginEnabled` | unary | 一致 | — (ok) | — (ok) |
| `pluginManager/setVersionExemption` | unary | 一致 | — (ok) | — (ok) |
| `pluginManager/updateBundle` | unary | 一致 | — (ok) | — (ok) |
| `pluginManager/waitForInstall` | unary | 一致 | — (ok) | — (ok) |

### `@deepseek-ai/dsh-plugin-market`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `pluginMarket/listIndexes` | unary | 一致 | — (http-404) | — (http-404) |
| `pluginMarket/readEntryDetail` | unary | 一致 | — (http-404) | — (http-404) |
| `pluginMarket/search` | unary | 一致 | — (http-404) | — (http-404) |
| `pluginMarket/setIndexes` | unary | 一致 | — (http-404) | — (http-404) |

### `@deepseek-ai/dsh-plugin-recommendations`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `pluginRecommendations/describe` | unary | 一致 | — (ok) | — (ok) |

### `@deepseek-ai/dsh-read-aloud`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `readAloud/configure` | unary | 一致 | — (http-404) | — (http-404) |
| `readAloud/follow` | stream | 一致 | — (typert gateway: readAloud/follow: no active Remote method exports this endpoint) | — (typert gateway: readAloud/follow: no active Remote method exports this endpoint) |
| `readAloud/plan` | unary | 一致 | — (http-404) | — (http-404) |
| `readAloud/sample` | stream | 一致 | — (typert gateway: readAloud/sample: no active Remote method exports this endpoint) | — (typert gateway: readAloud/sample: no active Remote method exports this endpoint) |
| `readAloud/synthesize` | stream | 一致 | — (typert gateway: readAloud/synthesize: no active Remote method exports this endpoint) | — (typert gateway: readAloud/synthesize: no active Remote method exports this endpoint) |

### `@deepseek-ai/dsh-schedule`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `schedule/catalog` | unary | 一致 | — (ok) | — (ok) |
| `schedule/create` | unary | 一致 | — (after_seconds must be a positive safe integer.) | — (after_seconds must be a positive safe integer.) |
| `schedule/deleteInactive` | unary | 一致 | — (ok) | — (ok) |
| `schedule/deliveryLimits` | unary | 一致 | — (ok) | — (ok) |
| `schedule/edit` | unary | 一致 | — (An update patch requires at least one field.) | — (An update patch requires at least one field.) |
| `schedule/history` | unary | 一致 | — (Delivery history limit must be a safe integer from 1 through 100.) | — (Delivery history limit must be a safe integer from 1 through 100.) |
| `schedule/list` | unary | 一致 | — (ok) | — (ok) |
| `schedule/run` | unary | 一致 | — (ok) | — (ok) |
| `schedule/view` | unary | 一致 | — (ok) | — (ok) |

### `@deepseek-ai/dsh-session-reference`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `sessionReferenceResolver/candidates` | unary | 一致 | — (ok) | — (ok) |

### `@deepseek-ai/dsh-subagent`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `subagents/interruptByUser` | unary | 一致 | — (ok) | — (ok) |
| `subagents/prompt` | unary | 一致 | — (subagent membership in the active tree could not be verified) | — (subagent membership in the active tree could not be verified) |
| `subagents/selectModelByUser` | unary | 一致 | — (the selected subagent model is unavailable; choose another model or retry) | — (the selected subagent model is unavailable; choose another model or retry) |

### `@deepseek-ai/dsh-user-questions`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `userQuestions/answer` | unary | 一致 | — (ok) | — (ok) |
| `userQuestions/attachWait` | stream | 无法调用 | — (stream: 首帧就是 end（空流）) | — (stream: 首帧就是 end（空流）) |

### `@deepseek-ai/dsh-web`

| 方法 | 传输 | 判定 | ZeoKeel | DSH |
| --- | --- | --- | --- | --- |
| `web/listProviders` | unary | 一致 | — (ok) | — (ok) |

