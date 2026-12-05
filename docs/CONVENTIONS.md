# 工程约定：与 DSH 源码级一一对应

对标：DeepSeek Harness **v0.2.3-alpha.3**（commit `841f76d3`）。目的只有一个：**任何一个 DSH 包，都能在这里按同一个名字找到它的 Go 实现，逐文件对比。**

## 1. 路径映射

| DSH | ZeoKeel | 说明 |
| --- | --- | --- |
| `packages/<group>/<pkg>/` | `packages/<group>/<pkg>/` | **完全同名**，一个 DSH 包 = 一个 Go 包目录 |
| `packages/<group>/<pkg>/src/<file>.ts` | `packages/<group>/<pkg>/<file>.go` | 同名文件（`kebab-case.ts` → `kebab_case.go`）；`src/client/**`、`*.tsx` 是浏览器代码，不移植 |
| `vendor/<X>/` | `third_party/<X>/` | 唯一的改名：Go 把模块根的 `vendor/` 当依赖目录，不能占用 |
| `vendor/cordis` | `github.com/zeokeel/zeokeel-kernel` | Cordis 内核用我们的 Go 实现，不在本仓库 |
| `apps/cli` | `apps/cli` | `zeokeel web` 等命令（对应 `dsh web`） |
| `apps/desktop` | `apps/desktop` | Wails 3.1.0 桌面壳（对应 DSH 的 Electron 壳） |
| — | `internal/` | **只放 DSH 没有的东西**（编译期注册表、Go 专属胶水）；越少越好 |
| — | `tools/` | 开发工具：前端产物收集、包清单、对照报告 |

Go 包名 = 目录名去掉 `-`（`session-persistence-jsonl` → `package sessionpersistencejsonl`）。

## 2. 模块身份

- 每个 Go 包在 `package.go` 里声明 `const PackageName = "@deepseek-ai/dsh-…"`，**值与 DSH `package.json` 的 `name` 完全一致**。
- 编译期注册表以 `PackageName` 为键（以及 DSH 的子路径入口，如 `@deepseek-ai/dsh-tool-subagent/model-selection-settings`）。
- 宿主读取 DSH 原样的 `cordis.patch.yml`（base、web-app 等 bundle 与 profile），每一行按 `name` 在注册表里找实现：
  - 找到 → 按 DSH 的语义激活（`config`、`disabled`、`group`、`isolate`）。
  - 找不到、且是纯前端包 → 只进前端启动图。
  - 找不到、且有宿主侧 → 记为"未实现"，跳过并出现在对照报告里。
- ctx 服务名、事件名、RPC 命名空间/方法名、错误码、配置字段：**照抄 DSH**，不改名、不"改进"。

## 3. 移植规则

1. **先读 DSH 源码，再写 Go。** 每个 Go 文件开头注明对应的 DSH 文件路径。
2. 行为对齐优先于 Go 惯用法；必要的偏离写进该包的 `PARITY.md`（为什么偏离、影响什么）。
3. DSH 的单元测试是规格：能对应的测试用例，用 Go 重写同名测试。
4. 文案（错误信息、日志）保持 DSH 原文，便于对照与检索。
5. 不移植：`src/client/**`、`*.tsx`、`tsdown.config.ts`、构建脚本——前端直接用 DSH 发布的产物。

## 4. 前端

- 来源：npm 上的 `@deepseek-ai/*@0.2.3-alpha.3` 发布产物（`frontend/package.json` 锁定版本）。
- `tools/dshfrontend` 把 `dsh-web-frontend/dist` 和所有声明了 `dsh.client` 的包（`package.json`、`lib/`、`locale/`）收集到 `frontend/dist/`，由 Go `embed.FS` 内嵌。
- 运行时不需要 Node；Node 只在开发机上用于 `npm install`。

## 5. PARITY.md 的写作规矩（机器校验，`tools/dshinv -check`）

- 第一行 `status: done|partial|skip`。**只要有宿主行为没移植就写 `partial`**，不许虚标 done。
- 未移植项放在 `## 未移植` 一节，逐条写清"为什么没移植"。标 `done` 的包，这一节必须为空。
- 本来就不移植的东西（`src/client/**` 浏览器 spec、TypeScript 类型断言、DSH 代码生成检查）
  另开一节 `## 未移植（非宿主行为）`，校验器会豁免；不要混进 `## 未移植`。
- 有 Go 实现就必须有 PARITY.md（`tools/dshinv -check` 会失败）。
- **例外**：`packages/preset/agent-preset/skills/**` 里的示例模板包是技能资产（随技能原样内嵌，多一个文件就会让
  物化副本与发布包不一致），不写 PARITY.md，由 `tools/dshinv` 内的 `skillAssetDirs` 直接判为"不做"并写明理由。
- 测试里以"未移植"为由的 `t.Skip` 同样会被判失败：要么移植，要么写成环境类跳过原因。

### 5.1 判定口径（2026-12-03 审计后收紧）

`tools/dshinv -check` 认三类信号：`status:` 首行、`未移植`/`not ported`/`unported` 标题下以
`-`/`*`/`1.` 开头的行、测试里以"未移植/unported"为由的 `t.Skip`。审计（见
[PARITY-AUDIT-2026-12-03.md](PARITY-AUDIT-2026-12-03.md)）确认四类写法能**静默绕过**校验。
按"先收紧口径、后改校验器"的顺序，下面两条已于 2026-12-03 启用：

3. **首行缺 `status:` → 直接报错（已启用）。** 有 Go 实现（声明了 `PackageName`）的包，PARITY.md
   首行必须是 `status: done|partial|skip`；缺行或写成别的词，`goStatus` 报"缺 status"、
   `-check` 失败——不再静默退化成"进行中"并跳过该包的全部 done 校验。当时缺行的 15 个包已逐个
   判定并补上（9 个 `done`、6 个 `partial`）：`apps/cli`、`api/gateway`、`boot/app-boot`、
   `client/connection`、`third_party/include`、`third_party/loader` 标 `partial`（各有宿主侧
   未移植项，逐条写在各自的 `## 未移植`）；`api/remotes`、`client/modules`、
   `credentials/credentials`、`credentials/credentials-local`、`host/authentication-token`、
   `host/frontend-static`、`host/webserver`、`util/home-paths`、`third_party/group` 标 `done`
   （未移植项只剩浏览器半边、locale/README、构建脚本与 DSH 测试机制，已归入
   `## 未移植（非宿主行为）`）。
4. **行内 `Deviations:` 计入偏差统计（已启用）。** 统计同时认 `## 偏差` / `## Deviations` 小节和
   行内 `Deviations:` 标记（只用于统计一致性，不参与失败判定）。当时 3 个行内写法的包
   （`ptc-runtime`、`ptc-runtime-node`、`skill-filesystem`）已改成 `## 偏差` 小节。
   `go run ./tools/dshinv` 报告头部的"偏差合计"即此口径（`## 偏差` 小节的列表条目 + 行内标记后的
   条目），与 PORTING.md §7.1 按机制分类的人工总表不是同一套计数。

仍未启用（现行门槛不变）：

1. **表格行不算条目。** `unportedItems` 跳过 `|` 开头的行，`## 未移植` 用表格列未移植项时检查器
   看不到（实例：`fs/tool-fs` 曾这样列 6 条用例）。改进：把非表头/非分隔行/非"无"的**所有**行
   都计为条目；或要求每条以 `-` 开头，否则报格式错。
2. **散文不算条目。** 无 bullet 的未移植段落同样绕过（实例：`session/message-quotes` 原先如此，
   内容是 `src/client/**`，已改到"非宿主行为"标题下）。改进：同 1，标题下任何非空正文都要判。

另：`done` 的判定口径应区分"宿主行为未移植"与"用例未翻译"。前者必须是 `partial`；后者（不可表达 /
环境所限 D13 / 已由别处覆盖）应在 PARITY 里**逐条标类别**，可继续 `done`——但目录里必须有落地位置
（见 PORTING.md §7.1 表 A）。建议新增豁免标题 `## 未移植用例（非宿主行为 / 环境与测试机制）`，
并要求每条注明三类理由之一；检查器对无理由标签的条目报错。

## 6. 对照报告

`tools/dshinv` 读取 DSH 源码树，生成 `docs/dsh-packages.json`（全部 442 个包：目录、包名、是否前端、是否宿主），再扫描本仓库生成 `docs/PARITY.md`：每个 DSH 包在这里的状态（已移植 / 部分 / 未开始 / 不做）。
