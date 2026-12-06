# ZeoKeel 变更记录

本文件是 ZeoKeel 的人工变更台账，按**波次/阶段**归并提交。条目格式：`包路径`（`apps/`、`packages/`、`third_party/`
下与 DSH 同路径的模块，或所在目录）——**一句话说明**（依据：提交短 sha）。只写用户可见或工程上有后果的改动，
测试文件不逐条列出；被修掉的真缺陷在「修复」里单列，并写明**修复前行为 → 修复后行为**。

`## [0.7.0]` 覆盖本产品重启后的全部提交（自 `b04a3eb0` 起的阶段 1–4 波次，直到本轮"把能力与接口补齐到与 DSH
一致"的收口），**分组按主题、不按提交顺序**：同一主题的条目可能来自不同批次，依据一律以括号里的短 sha 为准。
`scripts/release-notes.sh` 只按 `##` 级标题切段，所以发行说明取走本节开头的总览段落；要把分组也放进发行说明，
发版时把 `###` 分组降级为粗体行。

## [0.7.2] - 2026-12-06

- **总览**：全项目多 agent 分模块审计后的修复版本。修掉 15 个缺陷，其中 5 个是用户可感知的阻断或误导级问题：
  **Windows 静默升级会把 NSIS 安装器当成主程序覆盖**、**`acp`/`sdk` 两个 profile 永远无法启动**、
  **4 个 profile 的 `--help` 会崩溃退出**、**`zeokeel web` 一直显示 DeepSeek Harness 品牌**、
  **更新下载可被重定向降级到明文 HTTP**。同时把网关边界的枚举/必填校验补齐到 DSH 的描述符契约。
  线协议与盘面格式未变，444 包状态与偏差计数不变。

### 修复

- `apps/desktop` —— **Windows 静默升级会装错文件**：`update_install.go` 的 `switch` 里 `.exe` 分支排在
  `-setup.exe` 之前，而前者是后者的超集，导致 NSIS 分支是死代码。**修复前**下载 `ZeoKeel-<v>-win-x64-setup.exe`
  后，`PlanInstall` 返回 `replace-executable`，把**安装器本身改名覆盖到 ZeoKeel.exe**；**修复后**返回
  `package-command` 并以 `/S` 静默运行。（`apps/desktop`）
- `packages/bundle/{acp-app,sdk-app}` + `packages/boot/cmdline` —— **`acp` 与 `sdk` profile 100% 无法启动**：
  `cmdline.Internals()` 的 `Stdin` 恒为 nil，而 `SetInternals` 只在测试里被调用。**修复前**
  `zeokeel --profile acp` 报 `stdio app: no stdin is available` 并以 required-plugin 失败退出；**修复后**
  启动器在挂载前安装进程流（`DefaultInternals()`），两个 profile 正常进入服务。
- `packages/boot/config-editor` —— **`--profile sdk` 每次启动打 5 条 nil pointer**：`Entries()` 在 composition
  半挂载时对 nil loader 解引用。**修复前**日志刷 5 条 `SettingsForms: runtime error: invalid memory address`；
  **修复后**返回空列表。
- `packages/boot/cmdline` + 三个 bundle + `apps/cli` —— **`--help` 崩溃**：help 是终态，commander 不执行
  action 因而不发布服务，随后的 required-plugin 审计把它判成启动失败。**修复前** `headless`/`sdk`/`sdk-minimal`/`acp`
  的 `--help` 打印帮助后 **exit 1**；**修复后**五个 profile 一律 **exit 0**，拒绝路径仍 exit 1。
  新增 `ErrTerminal` 哨兵供启动器识别终态。
- `apps/cli` —— **启动失败诊断报告静默丢失**：写失败的错误被 `_ =` 吞掉，却仍打印
  `Full diagnostics: <不存在的路径>`。**修复后**在 stderr 说明 `could not save the diagnostics report: …`。
- `packages/api/session-controller` —— **网关不校验描述符约束**：`prompt` 参数的 `mode` 在 DSH 描述符里是
  `required` 且 `enum:["queue","steer"]`，Go 侧零校验。**修复前** `mode:"bogusmode"` 被接受并静默退化成 followup
  投递、缺 `mode` 也被接受；**修复后**返回 `gateway/arguments-invalid`。同批为 `address` 判别联合
  （`kind` ∈ `session`/`subagent`，subagent 的 `mode` 三值）补上边界校验：**修复前**非法 `kind` 一路走到投影缓存，
  报 `gateway/internal` + `cannot encode an empty path segment`（把客户端错误伪装成服务端故障）；**修复后**报
  `gateway/bad-request`。
- `packages/attachment` —— 移除自造错误码 `INVALID_PROMPT_CONTENT`（DSH 词汇表中不存在，且该分支不可达）。
- `packages/compaction` —— **`compaction/summary` 写出自己拒绝回放的记录**：`llmStreamCall:true` 时 `rawOutput`
  被 `omitempty` 丢掉，而格式校验器要求该键存在。**修复后**按 DSH 的判别联合序列化（标记臂必带 `rawOutput`，
  未标记臂省略 `llmStreamCall`）。
- `packages/core/tools` —— 工具取消分类漏了 DSH 的 `AbortError` 分支：**修复前**子进程 abort 被记成工具失败，
  **修复后**归为取消。
- `packages/shell/tool-bash` —— 呈现层用正则识别 promoted：**修复前**命令自身 stdout 恰好以该 marker 结尾时，
  正常的前台终端卡被误判成 generic 卡；**修复后**按规范 `kind` 判别（与 DSH 一致）。
- `apps/desktop` —— **更新下载可被重定向降级**：只校验了初始 URL 的 scheme。**修复后**逐跳校验，
  拒绝离开 HTTPS（回环 fixture 除外）；另加 `VerifyManifest` 签名校验接缝，绑定签名密钥的构建可拒绝
  不可验证的摘要清单（配 `ErrManifestSignature`）。
- `packages/util/webbrand`（新增）+ `packages/bundle/web-app` —— **`zeokeel web` 一直显示 DSH 品牌**：
  **修复前** `<title>` 是 `DeepSeek Harness`、favicon/manifest 全是 DSH 素材；**修复后**通过 `WebServer.TapIndex`
  覆盖品牌面，标题为 `ZeoKeel` 并提供 `/zeokeel-favicon.svg` 与 `/zeokeel-web-manifest.json`。
  DSH 前端包仍保持字节不变（PLAN §0）。

### 说明

- 本轮审计另推翻 5 条误报（`job_kill` 结算、31–49 个"未接线"包、预设行缺失、呈现层死码、system prompt 身份），
  依据是与已发布 DSH 源码的逐行实测对照；详见 `docs/AUDIT-2026-12-06-CONSOLIDATED.md` §10–§13。
  这些若"照报告改"会破坏与 DSH 的行为/线格式一致性，故**有意不改**。

## [0.7.1] - 2026-12-05

- **总览**：修掉 Windows 桌面版**一启动就退、且没有任何界面**的阻断缺陷（`embedded:` 包标记被当成磁盘
  路径打开）。只改宿主包解析，不改线协议、盘面格式与产品能力面；444 包状态与偏差计数不变，新增 1 条 Go-only
  包解析偏差（已写入 `packages/boot/app-boot/PARITY.md` 与 `packages/util/plugin-detail/PARITY.md`）。
  同版还补齐了 Windows 侧的可用性：**exe 自带图标**（构建期从 `logo/` 派生，不再依赖联网的
  `wails3 generate syso`），并新增 **Windows 安装包**（桌面/开始菜单快捷方式、添加或删除程序条目、卸载器）。

### 修复

- `packages/boot/app-boot` —— 安装自带的 bundle 在配置里写作 `embedded:dist/bundles/<包名>`（本构建的插件
  编译进二进制，磁盘上没有该目录），但 `PluginPackages.packageIn` 把它当路径 `os.ReadFile`：**修复前**桌面版
  启动时崩溃报告为 `host preparation failed: open embedded:dist\bundles: The filename, directory name, or
  volume label syntax is incorrect.`（Windows 把 `embedded:` 的冒号当盘符，`EINVAL`），进程直接退出且没有窗口；
  Linux/macOS 上同一处只是逐次报"路径不存在"、元数据缺失。**修复后** `embedded:dist/bundles` 与
  `embedded:dist/packages` 两种标记都经 `frontend.FS` 读内嵌副本，返回与磁盘包同形的 `Name`/`Version`/
  `Dir`/`ManifestPath` 与文件访问器；标记解析拒绝越界路径，真实目录走原路径不变。
- `packages/util/plugin-detail` —— 新增导出 `EmbeddedFiles`（内嵌包的 `DetailFiles` 源）；字节上限、
  `tooLarge` 失败与 README 名称顺序复用本地源同一套实现。
- `packages/boot/plugin-manager` —— 包详情不再自带一份内嵌文件读取（删除私有 `embeddedFiles`），改用
  `EmbeddedFiles`，行为与本地包一致。
- `packages/llm/plugin-package-inventory-deepseek` —— 内嵌包的身份改读已解析的 `Manifest`，不再打开标记
  路径（该包此前在 Windows 上同样得到 EINVAL、只留下一条 warn）。

- `packages/settings/settings` —— 设置表单的定时刷新（`invalidate` 起的 goroutine）在 owner fiber 已不存在时
  对 nil 读 `State()`：**修复前**每秒记录一行 `SettingsForms: runtime error: invalid memory address or nil
  pointer dereference`（被 goroutine 自己的 `recover` 吞掉，进程不崩但设置页刷新静默失败）；**修复后**先判
  nil 再读状态，`Describe` 与 `schema` 同样跳过没有 fiber/schema 的行。

### 桌面客户端实测（Linux，Xvfb + `-tags gtk3` 原生构建）

- **完成的功能**（截图与落盘证据）：启动与首屏、预览说明弹窗、首次引导卡关闭、目录选择器（browse）列目录与
  选中打开、工作区创建（`storages/workspace.json` 记录 path/title/sessionIds）、会话新建、输入发送与消息
  渲染（无凭据时 `MISSING_CREDENTIAL` 分类正确）、会话标题自动生成（降级）、插件页列表与开关、设置页及其
  5 个子页、自动化任务页与空态新建、侧栏「更多」菜单。
- **宿主边界回归**（`apps/desktop-host/journey_test.go`，全部通过）：工作区创建写盘（path/title/sessionIds）、
  `session/prompt` 到达 provider（`{"accepted":true}`）、`pluginManager/listBundles` 28 个 bundle 0 问题、
  随附 bundle 启用/停用均 `applied` 且树无 unresolved。
- **Agent loop 与工具接线（实测）**：`dsh-tools` / `dsh-tool-registry-native` / `dsh-agent-loop` 三行均为
  `active`；新建会话的 scope 能看到 **32 个内置工具**（`bash`、`read`、`write`、`edit`、`apply_patch`、
  `grep`、`glob`、`subagent`、`subagent_fork`、`skill`、`workflow`、`todo_write`、`schedule_*`、
  `job_*`、`plugin_manager` 等）；发一条 prompt 后，会话日志（`session.v4.jsonl.zstd`，51 KB）里
  **provider 请求带完整的 `"tools":[…]` schema 数组**，随后因缺 key 以 `MISSING_CREDENTIAL` 结束——
  即「会话 → agent loop → 工具装配 → provider 请求」整条链路真实跑通。回归测试：
  `apps/desktop-host/tool_wiring_test.go`。
- **工具真的能执行（实测，不只是"看得见"）**：通过会话自身的 `tools` 服务逐个调用并校验返回值——
  `read` 读出文件内容、`glob` 列出 `hello.txt`、`grep` 命中 `needle`、`bash` 执行命令返回
  `zeokeel-tool-ok`（exitCode 0）、`write` 建文件、`edit` 改内容（落盘校验 `"edited"`）、
  `todo_write` 写入待办（`1 pending`）。`present` 在无回合上下文时正确报
  `TOOL_CONTEXT_UNAVAILABLE`（该工具只允许在运行中的回合里调用）。回归测试：
  `apps/desktop-host/tool_execution_test.go`。
- **已知限制**（如实记录，非产品缺陷）：右栏文件树、插件页开关的**鼠标点击**、Add plugin、自动化任务表单
  提交、文件拖拽在本机 Xvfb 下未能自动点中（元素坐标在无窗口管理器/合成事件下不稳定），这些路径由上面的
  宿主边界测试与 Remote 断言覆盖；真实模型对话需要 `DEEPSEEK_API_KEY`。
- **仅诊断用途**：`ZEOKEEL_UI_E2E=1` 会在日志里公布一个窗口内 DOM 求值端点
  （`/zeokeel-ui-e2e`）。默认关闭；页面回传在 WebKit 下未打通，标记为实验性。

### Windows 安装包与图标

- `tools/zksyso` + `packages/util/ico` —— 新增纯 Go 的 Windows 资源生成器：把 `make icons` 从
  `logo/*.svg` 渲染出的 `build/icons/zeokeel.ico` 写成 `.syso`（COFF 对象，`.rsrc` 段内含
  **RT_GROUP_ICON 与每个尺寸的 RT_ICON**），`go build` 链接时放进 exe。**修复前**打包出的
  `ZeoKeel.exe` 的 `.rsrc` 只有版本信息、没有图标（`wails3 generate syso` 需要 `go install` 联网，
  打包流程里没跑），Windows 上显示成通用窗口图标；**修复后** exe 自带图标，启动器/资源管理器/任务栏
  都取同一份渲染结果。仓库不存图标二进制：图标一律构建期从 `logo/` 派生。
- `Makefile` —— `package-cross` 在 Windows 目标上先跑 `tools/zksyso` 再链接，结束即删除临时 `.syso`；
  新增 `windows-installer` 目标（NSIS）。
- `packaging/windows/installer/zeokeel.nsi` —— **新增 Windows 安装包**：每用户安装到
  `%LOCALAPPDATA%\Programs\ZeoKeel`（清单是 `asInvoker`，安装包也不提权）、桌面快捷方式 +
  开始菜单文件夹（图标取渲染结果）、「添加或删除程序」条目（含 `EstimatedSize` 与静默卸载）、
  卸载器保留 `~/.zeokeel` 数据；升级时先 `taskkill` 已在运行的壳，避免 exe 被占用。
- `packaging/release-footer.md` —— 下载表补 Windows 安装包一行，并说明图标派生链。

### 测试

- 新增 `packages/boot/app-boot/embedded_package_test.go`：内嵌 bundle 可解析且元数据可读、标记解析拒绝
  `..`/越界/非内嵌树、真实目录路径行为不变；`namesNoDirectory` 对 `/` 与 `\` 两种拼法都成立，真实绝对目录
  不被误判，兼容性预检的向上查找在标记处停止。
- 新增 `packages/settings/settings` 的 `TestInvalidateSurvivesAnInactiveOwner`：无 fiber 的上下文上调度刷新
  不再 panic。
- 本机端到端：Linux 上 `-tags gtk3` 构建 + Xvfb 真跑桌面壳，窗口、侧栏、欢迎页、工作区选择正常渲染，主 JS
  与两组 `plugins/??` bundle 均 200，`SettingsForms` 错误清零。
- 本轮门槛：`go build -tags purego ./...`、`gofmt`、受影响包测试（app-boot / plugin-manager /
  plugin-detail / plugin-package-inventory-deepseek / apps-cli）全绿，`GOOS=windows GOARCH=amd64` 交叉
  `vet` 通过，`go run ./tools/dshinv -check` = `parity: ok`。

## [0.7.0] - 2026-12-05

- **总览**：DSH v0.2.3-alpha.3 的宿主在 Go 侧 1:1 落地——444 个包：**已移植 417 · 部分 0 · 不做 27**
  （进行中/未开始 0），逐包偏差 2037 条 / 308 个包；能力面 `make capaudit` 门槛面缺口 **0 包**、真实能力缺口
  （D 类）**0 条**；DSH 0.2.3 随附的 **20 个可选 bundle 及其全部依赖已全部移植**（D4 修订，2026-12-04）。
  27 个"不做"全部是**已书面裁定的两类**：IM（Satori）家族 9 包（所有者 2026-12-04 决定不做，三个 Go 侧障碍
  记在 `docs/PACKAGE-COVERAGE.md` §4）与 16 个"形态不存在/需要 JS 求值器/构建期工具"的包（逐条给了 Go 侧
  等价物与**用户可见后果**，§3），另有 2 个技能模板资产目录。
  静态审计之外还有四套**运行时**证据：Remote 方法 288 个全部对照（**一致 279 / 不一致 0 / 两侧同样无应答 2 /
  已解释 7**）、工具面 6 种模式逐字节一致（33/34/2/1/38/37）、首屏 `body mismatches: []`、互通 3/3（`make e2e-interop`）。
  线协议 `make wire-audit` 拦截 0 / 提示 2（均已抓包核对）；全量 `go test -tags purego -p 1 ./...` 371 包全绿；
  `make race-hot` 全绿。会话盘面与已发布 DSH **双向**字节互通（v0→v4 迁移、jsonl/sqlite、组提交、zstd 与明文
  两种编码）；桌面壳与发布流程（Linux 打包 + 三平台签名/公证、自动更新、协议注册）就绪。
- **本轮"补齐到与 DSH 一致"新增 16 个包**（2026-12-04/05）：`hook-protocol`、`webhook`、`webhook-github`、
  `llm-mock`、`environment`（含 `node:v8` 结构化克隆的逐字节复现）、`environment-local`、`environment-ssh`
  （真实回环 sshd 端到端）、`environment-ssh-config`、`browser-use-runtime`、`browser-use-chrome-devtools-mcp`、
  `browser-use-playwright-mcp`、`browser-use-stagehand-native`、`computer-use-cua-driver-mcp`、
  `computer-use-cua-driver-native`、`hooks-claude-code`、`hooks-codex`。
- **其中四处是"基础能力替换"**（DSH 依赖 Node 或原生 npm SDK，Go 用原生能力替换、宿主契约照 DSH）：
  `internal/browsermcp`（纯 Go MCP stdio 服务端 + CDP 客户端，没有 Node 包时作为内置浏览器后端，CLI 隐藏子命令
  `__browser-mcp`）、computer-use 的 X11/Windows 原生输入与截图底座、`apps/environment-daemon` 自解压 sh 制品
  （`make environment-daemon`）、以及 D12/D29 的有序配置链路（YAML → loader → 插件 → 写回逐层保序）。
- **接口层面对齐**：`gateway` 静态描述符（控制器 pending 时回 DSH 原样的 `gateway/service-unavailable`、
  未挂载行回 404）；`settings/describe` 的 `value`/`base`/`user` 成员序；`cloneJSON` 请求体与 node
  `JSON.stringify` 逐字节相等；`permission-presets` 表序取自配置声明序；另有 6 条小额偏差收口（`ABORTED` 码、
  IDNA、Windows 目录联接、MCP 监听器失败聚合、`TMPDIR` 残留、loader `nil` 语义已核实）。

### 新增

**可选 bundle 全量移植（D4 修订，2026-12-04）**

- `packages/experimental/*`、`packages/boot/plugin-market`、`packages/client/ui-plugin-market` 等 —— DSH 0.2.3
  安装包随附、插件管理里可开启的 20 个 `OPTIONAL_BUNDLES` 及其依赖全部按 1:1 移植（HANDOFF §7 D4 修订的收口）：
  `cua`/`cua-macos`/`cua-windows`/`cua-mcp`（Computer Use 全家，平台包只差真机原生 helper，B 类）、`timeline`
  （任务树/进度/定时报告/LLM 汇总 + 5 个工具 + `/timeline` 命令）、`office-frame-forwarding`（frame-forwarding +
  client-ui-office-frame-forwarding）、`session-search`（tool-session-query）、`ralph`（tool-ralph）、`terminal`
  （terminal-panel + tool-terminal）、`badge-skill`（skill-badge）、`session-titles`（all-prompts 标题提供者）、
  `voice-input`（speech-to-text / sensevoice / deepseek / api + client-ui-voice-input）、`read-aloud`
  （text-to-speech 家族 + client-ui-read-aloud）、`cot-translation`（translator + client-ui-cot-translation）、
  `auto-review`、`inspector-profile`（inspector 宿主与 CDP Worker：DOM/Runtime/Network/Debugger 域 + Client ingest；
  session-inspector、client-ui-stats）、`liveshare`（liveshare + liveshare-protocol：份额、relay/tunnel、viewer、
  fork 围栏）、`plugin-market`（自定义索引/详情/搜索 + plugin_market 工具）、`worktree`/`tool-worktree`、
  `forge`（forge 注册表 + forge-github + forge-gitlab + forge-session + client-ui-forge 面板，63 个 Remote）、
  `deepseek-chat-import`、`client-ui-connectors`。每个 bundle 包都带与已发布 `cordis.patch.yml` 逐行比对的校验
  与经真实 Loader 的组合测试；全部新行已在 `apps/cli/plugins.go` 接线；`tools/capaudit` 把
  `registry.RegisterBrowserOnly` 计为 Loader 行。

**工程骨架与依赖**

- `apps/cli`、`internal/registry`、`tools/dshinv`、`tools/dshfrontend` —— 同路径包约定、编译期插件注册表、
  444 个 DSH 包的对照清单（`tools/dshinv`）与前端收集/内嵌（`6d50c42a`）；`apps/cli` 声明对应的官方包名
  `@deepseek-ai/dsh`，Loader 行名与注册表按官方包名登记（`9c3a4eba`）
- `frontend/`、`go.mod` —— 锁定并内嵌 DSH v0.2.3-alpha.3 发布产物；固定 `golang.org/x/text`、`x/net/idna`、
  `x/image` 三个依赖（`c3378e91`、`deaf2c0f`）

**宿主与内核对接**

- `third_party/loader`、`third_party/cordis-plugin-include`、`third_party/cordis-plugin-group` —— 条目树/group/
  isolate、YAML patch 多层组合、`!!js` 白名单求值器；DSH base + web-app 两层 patch 组合出 217 行（`f034a77e`）
- `packages/client/modules`、`packages/boot/app-boot`、`packages/client/connection`、`packages/api/gateway`、
  `packages/api/remotes`、`packages/credentials/credentials-local`、`apps/cli` —— 宿主协议层：启动图与 combo 批次、
  web profile 组合、HTTP 桥、一元 RPC、`/api/remote.mux`（上行/半关/取消/心跳）、`$events`、
  与 DSH 字节一致的凭据读写；新增 `zeokeel web` 命令（`9c9eaca4`）
- `packages/host/webserver`、`packages/host/authentication-token`、`packages/host/frontend-static`、
  `packages/util/home-paths` —— web 服务与升级路由、启动 token→cookie 鉴权、内嵌前端静态资源；
  数据根改为 `ZEOKEEL_HOME`/`~/.zeokeel`（唯一偏离）（`0c46e617`）
- `third_party/schemastery`、`third_party/cosmokit`、`third_party/timer`、`packages/typert/*`、`packages/boot/cmdline`
  —— 配置 schema 端口、值语义、typert 协议/注册表/加载器、命令行；网关改用 typert 注册表（`d8c9d7a7`）
- `packages/util/*`（24 包）、`packages/identity/anonymous-user-id` —— 基础工具与匿名身份（`eb3c3deb`）

**会话与盘面**

- `packages/session/session-format` 及 v0→v1 / v1→v2 / v2→v3 / v3→v4 迁移链、`session-format-catalog`
  —— 会话格式与迁移链（`a46e383f`）；随后用 6 个样本 × transformed/current 与 DSH 发布包逐字节比对
  （`fface9e0`）
- `packages/core/session`、`session-persistence(-jsonl/-sqlite)`、账户/认证、`web-fetch-http`、
  `api/workspace-files`、`boot/config-editor`、`spill-local`、`skill`、Windows ACL 沙箱 —— 会话核心与持久化，
  与 DSH 盘面互通；浏览器专用行注册为空插件（`90ba2e37`）
- 第四层：`packages/sandbox/*`（bwrap、Landlock 启动器、Seatbelt、Windows ACL 隐藏子命令）、`packages/fs/*`、
  `packages/shell/{shell,bash-local,pwsh-local}`、`session-projection`、`system-prompt`、`settings`、`workspace`、
  `workspace-controller`、`storage-sqlite`、`boot/hmr`、`lsp`、`office-kit` 等叶子包；SQLite 会话库与 DSH 双向
  互读、全部表逐行一致（`013375ac`）
- 第二层：客户端宿主半边、存储/附件、子进程与目录选择/open-in-app、llm/授权、作业/远程访问/终端/远程连接/web
  （`fa8ab6ef`）
- 第五层：`packages/core/agent`（统一 Agent 与 agent lookup，消除三处替身）、`persona`、`llm-deepseek`(+api-key)、
  `llm-pi-ai` Go 重写（openai-completions/responses、anthropic、google）、`fs-local`（含 `internal/fswatch`）、
  `ptc-runtime`、`cordis-plugin-http`、`lsp-stdio`、`cli-account`、`product-telemetry-otel`（`a69ade4d`）
- 第六层：`commands`、`user-approval`、`user-questions`、`working-directory`、`sandbox-policy`（并启用 fs-sandbox、
  workspace-files）、`jobs`、`terminal`（终端控制器 agent 半边与 VT 屏幕）、`goal`、`workflow`、`session-title` 系列、
  `session-telemetry(-otel)`、`session-query(-sqlite)`、`session-log-export`、`llm-retry`、`agent-default-model`、
  `web-search-deepseek`、`web-deepseek-api`、`context/*` 与六个连接器（`715ce83f`）
- 第七层：`packages/core/tools`（含 pipeline）、`tool-registry-native`、`agent-tool-presentation`、
  `permission-presets`（与 DSH 轨迹逐字节一致）、`jobs-local`、`compaction`、`command-feedback`、`command-goal`、
  `ptc-runtime-node`（内嵌已发布 `process.js`）、`bash-sandbox`/`pwsh-sandbox`、`terminal-bash`、`ssh`（+ `apps/ssh-helper`）、
  `file-reference-local`；内核升到 v0.1.3（`b16a01a5`）

**阶段 1：首屏接口与 M2**

- `packages/api/session-controller` —— session 命名空间的读路径与命令面、`api-session/*` 事件面；接线
  ui-session-status 与 ui-trajectory（`da51c989`）
- `packages/api/settings-controller` —— `settings/*` 与 `credentials/*` 两个命名空间（`da51c989`）
- `packages/boot/plugin-manager` —— 源码插件的启停与配置编辑、`pluginEvents/follow` 数据源（`da51c989`）
- `packages/extensions/cordis-host-runner` —— 只实现 Remote 面（D5）（`da51c989`）
- `packages/mcp/mcp-client`、`mcp-manager`、`mcp-resources` —— stdio 与 streamable-HTTP 传输、JSON-RPC 全套、
  工具命名与重连、OAuth 提交路径、资源工具（`da51c989`）
- `packages/client/modules` —— 启动图与 DSH 逐字节对齐（release 的 commit、每行默认 config 与成员序、
  rev 的 mtime/ctime/size 哈希、bootstrap batch）（`da51c989`）
- `packages/test-support/m2-journey` —— 真实 gateway + 会话持久化 + agent-loop + 持久 bash（真 PTY）+ 真 bwrap +
  审批的端到端旅程（脚本化 adapter，`-tags live` 跑真实模型）（`da51c989`）
- `internal/buildinfo`（内嵌 DSH 产物身份）、`internal/testenv`（`ZEOKEEL_REQUIRE_INTEROP=1` 时把"缺 node/rg/golden"
  的跳过变成失败）（`da51c989`）

**阶段 2：M3 体验完整**

- `compaction/compaction-basic`、`command-compact`、`compaction-tool-result-pruner`、`llm/token-meter`、
  `spill/spill-policy`、`shell/tool-bash`（非持久，含逐调用 `sandbox_permissions` 加宽走
  `sandbox.ApproveEscalation`）、`shell/tool-pwsh`、`session/tool-session-control`、`context/session-reference`，
  以及 test-support 七包（`270c78ea`）
- `packages/subagent/subagent`（管理器/投影/catalog v0–v3/descriptor v3/归档准入/structured_output）、
  `tool-subagent`、`tool-subagent-control`、`subagent-spawn-in-process`、`subagent-fork-in-process`（`ce55dd61`）
- `team/agent-team`、`team/tool-agent-team`、`goal/goal-round-driver`、`workflow/workflow-ptc`、
  `workflow/tool-workflow`（`51341242`）
- `api/workspace-files`（search-rg 全量用例）、`workspace/workspace`、`context/agent-instructions` 的 spec 回补
  （`22ea0185`）；compaction 子系统收尾（`3ac8aa48`）

**阶段 3：能力面与外延**

- `packages/document/tool-document`、`host/plugin-inventory`、`llm/plugin-package-inventory-deepseek`、
  `extensions/tool-cordis`、`extensions/plugin-recommendations`、`extensions/creation-recommendations`（`b3f73e4d`）
- `sdk/protocol`、`sdk/server`、`sdk/client`、`acp/acp`、`bundle/{base,headless,sdk-app,sdk-minimal,acp-app}`
  —— SDK/ACP/Bundle 组（`2b727f0a`）
- `packages/llm/llm-pi-ai` —— 逐字节对齐（golden 41 场景，目录与模型清单 pin 住 43 个 provider id / 41 个模型条目）
  （`320985a0`）；补 azure/vertex(含 ADC)/mistral/codex/bedrock(含 SigV4) 与 pi-messages 六种协议，golden 扩到
  57 场景 / 18 provider（`c1d24ddf`）；再补 Cloudflare/Copilot/WebSocket/OAuth/Bedrock 凭据链，golden 到 75 场景
  （57 协议 + 9 provider 路径 + 5 WebSocket + 4 凭据交换）（`dc402d15`）
- `packages/subprocess/subprocess-local`、`subprocess/win32-process`、`sandbox/sandbox-windows-acl` —— 补满
  （`dccfbcfb`）
- `packages/mcp/*` 收敛到 `authorization` 服务；六个连接器（feishu/wecom/tencent-meeting/linear/notion/tencent-docs）
  按 D7 完成（`b846a47d`）
- `packages/llm/llm`、`llm/token-meter`、`session/session-projection` 升 done（`6cb943d2`）；
  `packages/typert/protocol|registry|loader` 升 done（297 个描述符全部通过校验）（`2ed3d15e`）
- `packages/client/{file-upload,shared-texture,ui-session-status,ui-trajectory}`、`host/directory-picker-native`、
  `client/product-analytics` —— 客户端宿主半边补测，ui-* 删反射 seam 改 typed 绑定（`82827a4e`）
- `packages/web/tool-web` —— `web_search`/`web_fetch` 两个模型工具；markdown 转换按 turndown 7.2.5 重写，
  99 条 golden 逐字节锁死（`9102e1eb`）
- `packages/schedule/schedule`、`schedule/tool-schedule` —— 任务域、9 个 Remote 方法、`schedule/changed` 与
  `schedule/resolve-agent` waterfall（`dda542f0`）；投递旅程 56 例（`a5b8bb9f`）；9 个 spec / 约 120 例（`932e4fb4`）
- `packages/api/session-controller` —— 桌面三方法、`skills/list`、`/api/file` 媒体路由、归档准入（`ea78aa44`）；
  `boot/plugin-manager` —— 包元数据/详情/工具行（`ea78aa44`）
- `packages/terminal/terminal-bash` —— 纯 Go DSR/DA 应答器（26 个 xterm 场景逐字节比对），去掉"无终端仿真器"偏差
  （`61a8b284`）
- `packages/attachment/attachment-local` —— 自写 VP8L 无损 WebP 编码，alpha 源输出真 WebP（三重校验）（`61a8b284`）
- `packages/ssh/ssh`、`apps/ssh-helper` —— 按 D10 的分发方式（`make ssh-helper` 四平台 + `SHA256SUMS`）（`61a8b284`）
- `packages/session/{session-format-v0-to-v1,v3-to-v4,session-format-catalog}` 升 done，v0→v4 整链与 DSH
  双向字节互通（`87ea603e`）
- `packages/session-query/{session-query,session-query-sqlite,session-log-export}` 补满（56 个测试函数 / ~90 例）
  （`dd0305a3`）
- `packages/compaction/{compaction-basic,compaction-image-offload}` 升 done（8/8 具名用例）（`bc5246e3`）
- `packages/document/office-kit` 接入 Kit CLI —— PATH 上的 `dsoffice`/Kit 入口/可执行文件/安装目录四种发现形态，
  capabilities/convert/recalculate/render 四命令；`tool-document` 成功路径打通（`fb220c2b`）
- `packages/subagent/*` —— 再补约 95 例：catalog（外部子项/分离视图/v0-v1 mode/19 种非法 fact 拒绝）、
  service（provider 注册派发与 lifecycle、能力前置拒绝、catalog 绑定随行释放）、control（Remote payload/时区词表/
  图像落库/selectModel 路由校验）、list-children、timing 与 working-directory、child-agent、continuation 容量，
  以及四个外部适配器的配置面与 named 实例隔离（`5f72d592`）
- `packages/core/{agent-loop,session,tool-registry-ptc}` 补 136 个 spec（`e3c2f364`）；agent-loop 与 session 再补
  约 45 例（`a805e96a`）
- `packages/ptc-runtime/ptc-runtime-node` —— 升 done：假子进程替身（复刻 DSH 的 `fake-child.ts`/`raw-peer.ts`，同一
  subprocess seam 返回内存 handle，可伪造 NDJSON 帧、注入 EOF/读写错误、可编程有界管道、可替换
  `Terminate`/`WaitForExit` 并计数），补约 280 例（host-failures、persistent-host、timeout、inspectable-output、
  runtime-warnings）（`68f1c0b6`）
- `packages/test-support/session-snapshot` —— 升 done：归一化改用 `session-format` 的 JS 语义 JSON 值模型
  （`NormalizeSessionLog`/`NormalizeStdout`/`NormalizeSessionSnapshots`/`Scrub*`），`identity.go` 不再走 `map` +
  `encoding/json`（键序会被排序）；`stringify` 与 `JSON.stringify` 逐字节一致（JS 自有属性序、数字最短往返、
  `-0`→`0`、非有限→`null`、`undefined` 成员省略），25 例 golden（`308ab919`）
- `packages/client/remote-connection`（浏览器登录面、pairing 三条路由、anonymous assets）与
  `client/ui-deliverables`（5 条精确 Fetch 路由）升 done（`25fa9e66`）
- `apps/desktop`、`apps/desktop-host` —— 窗口/单实例/深链接/原生菜单/托盘/文件拖放/通知/外链/退出检查/
  品牌覆盖层/GitHub Releases 更新检查 + 桌面-宿主桥接层（凭据接收状态机、有界投递、拖放资源授权、消息协议校验）
  （`25fa9e66`）
- `tools/wireaudit` + `docs/WIRE-AUDIT.md` —— 把"与 DSH 逐字节一致"变成机器检查（47 包 297 个 Remote 方法 vs
  Go 158 个注册，全部配对）（`25fa9e66`）
- `packages/session/session-persistence-{jsonl,sqlite}` —— 两进程 e2e（真 flock、SIGKILL 接管、与 DSH 反向互斥）、
  12 例故障注入、性能基线（`dd5acf4e`）
- `packages/llm/deepseek-llm-api-extensions`、`packages/sdk/server`（接线 schedule 提醒钩子）、`bundle/headless`
  等补测（`c1d24ddf`、`8bb9591f`）

**阶段 4：桌面与发布（主体完成）**

- `Makefile`、`packaging/`、`.github/workflows/release.yml`、`tools/icons/gen_icons.py`、
  `tools/release/apple_notary.py` —— `make build`（CGO=0 + purego，静态链接）、`package-linux`（tar.gz + deb：
  desktop entry + `x-scheme-handler/zeokeel` + hicolor 图标 + man1 + `install.sh`）、`package-cross`
  （darwin `.app`、windows PE32+ GUI + manifest）；tag 触发三平台并行发布 + `SHA256SUMS` + draft→发布；
  darwin 用 `rcodesign` 签名、公证走 notary v2 HTTP（等价 `notarytool submit --wait`），windows 用 `osslsigncode`；
  打包可复现（同一棵树两次产物字节相同）（`afabe537`）

**工程保障**

- 组提交 coalesce 期限的防回归用例 —— 证明期限到期只减少合组、绝不钉死 drain、也不丢批（`69f766c5`）
- `apps/desktop/version.go` 的 `ProductVersion` 成为版本单一事实来源（`make version`/`release.yml` 都从它派生）、
  `make version`/`make release-notes`/`make distclean` 等打包目标（`afabe537`）
- `.github/workflows/ci.yml` —— Linux-only、`CGO_ENABLED=0` + `-tags purego`，交叉编译与交叉 vet 覆盖
  darwin/windows，PARITY 与生成物一致性在 CI 校验（`dd615910`）

**阶段 3 后半：能力面补齐与复核（第三十四–六十五批）**

- `packages/boot/app-boot` —— profile 准入预检（`prepareProfileEntries/Patches`、`evaluatePluginCompatibility`、
  npm semver 子集 403 组 golden 对齐 semver 7.8.5）、`PluginPackages` 升为 `pluginPackages` 服务、
  `profile_resolution.go`（安装/配置文件两段 BFS 闭包、first-wins、exports 子路径解析）（`34808c75`、`50aa48a2`）
- `packages/boot/app-boot`、`third_party/{hmr,loader}` —— config-schema 投影器（DSH `config-schema/` 七文件 1:1，
  `pattern.ts` 用自写 ECMAScript 子集）+ 16 处 `Config` 声明与 DSH 对齐：116 行投影逐字节相同 94 → 113
  （`8da9b0c4`、`87444951`、`962bd5f0`）
- `third_party/loader` —— 源码位置与 patch-context（`location.go`：`GetLocation`/`GetOuterStack`/`TraceValidation`、
  拒收选项定位）、volatile 配置就地提交（`config_diff.go`/`volatile.go`）、`EntryChange` + `EntryTree.Commit`
  （跨组 move 携带组成员）（`345b91e0`、`9b2b8ce8`）
- `third_party/include` —— journal 全套（record/merge/diff/flatten/apply/detach/place/reconcile）+ `RouteJournal`
  + 写回语义（快照换批、临时文件+rename、stale 检测、只读、坏文件保留 journal、patch 归属经父条目回写）
  （`345b91e0`、`9b2b8ce8`）
- `packages/preset/agent-preset-registry` 升 done、`packages/boot/plugin-manager` 安装语义（`install_spec.go`
  的 spec 全表与 pinned git origin）、`session-controller` 的 `skills/list` per-agent preset 作用域（`0bd049d5`）
- `packages/document/tool-document` 升 done（图片张数上限、缓存与源变更、远端工作区、存储失败、子代理与 PTC 归属，
  14 例）（`66c1aaa8`）；`workflow/workflow-ptc` 42 条审计完成升 done（`5270ed63`）
- `packages/plan-mode`、`packages/jobs/tool-jobs` 升 done（真实 Loader + 两个 isolate 预设；steer-wait 完整旅程）
  （`364a4d98`）
- `packages/mcp/mcp-manager` 升 done（配置候选检查 `Entry.OnConfigCandidate`）+ K-1 的仓库侧落地
  （`status_gateway.go` 的 `OnStatus` 订阅闸口，失败可见性与 DSH 一致）（`f28df915`、`08254955`）
- `packages/llm/llm-pi-ai` 升 done：Anthropic `sk-ant-oat`（Bearer、claude-cli UA、betas）、workload identity
  federation、Codex SSE zstd、Bedrock `credential_process` 与 `aws login`（ES256 DPoP）、Workers AI 分类器面
  明确"本构建不服务"（`06923130`）
- `packages/sdk/client`、`packages/bundle/headless` 剩余 spec（run 26 / sdk-client 41 / dispose 13 / headless 50
  例，fixture 用测试二进制 re-exec）（`590ba374`）；`packages/sdk/server` 的 resume/wait/approval/plugin-apply
  （`085b3b6d`）
- `packages/session/session-log-deepseek`、`session-title-first-prompt-llm`、`session-query`、
  `session-query-sqlite`、`context/session-reference` 五包升 done（`93bd3be5`）；`deepseek-account` 升 done（73 例）
  （`c49d4bd4`）
- `packages/ssh/ssh` —— 测试内起真实 sshd 的 live e2e（受保护文件读写、沙箱只读拒写、fd7 控制流 128 KiB 往返、
  远程 PTY、断连清理、helperHash 拒绝）（`415b3f84`）
- `packages/sandbox/sandbox-local` —— Linux 沙箱逃逸/越权加固：`escape_linux_test.go`（921 行、17 个测试族）
  在真实 bwrap 0.12 + Landlock 上覆盖 8 类写入点、网络、提权与 grant 边界（164 条断言级用例）（`da3028cb`）
- `packages/attachment/attachment-local` —— 纯 Go VP8 **有损** WebP 编码器接入 85/75/60 三个候选
  （`webp_lossy.go`，1742 行；量化基索引由 libwebp 帧头反推，体积/PSNR 对比见该包 PARITY）（`3d0bc74d`）
- `packages/subagent/*` —— 多批补测：13 文件 / 59 函数（`0dcca409`）、48 函数（`963e20f9`）、33 函数
  （`0d7c89f4`）、9 包升 done 批次（`55fbe999`）
- `apps/desktop` 能力判定与新补 6 项（崩溃报告与恢复对话框、登录 shell 环境等，39 例，94 + 12 个文件逐条判定）
  （`88454de3`）
- `tools/capaudit`（`make capaudit`）+ 能力冒烟 `tools/e2e/capabilities.mjs`（`make e2e-capabilities`，13 功能面
  104 断言）—— 能力面对照与端到端冒烟（`6fe7b790`、`12f7f2a4`）
- `tools/e2e/journey-first-run.mjs`（60 断言）与 `make e2e-journey`（`943cb38d`）、
  `tools/e2e/journey-chat.mjs`（43 断言 + 进程内假 Messages 端点，`8524bda5`）、
  `tools/e2e/interop.sh`（`make e2e-interop`，双向互通终验，`21f5207c`）
- `.github/workflows/windows-parity.yml` + 25 条 `//go:build windows` 测试（win32-process 10、
  sandbox-windows-acl 6、tool-pwsh 6、ssh-helper-runtime 3）（`52d5a5be`）
- 文档：README 与 GETTING-STARTED（能力面对照结果、构建运行、验证命令、FAQ；58 个相对链接逐一核对，`87f9ca2d`）、
  能力审计第四版与 D 类清零的产物同步（`30641769`）、全仓回归报告（前半 148 包 / 后半 166 包，`0feab755`）

- `tools/e2e/remote-matrix.mjs` + `docs/REMOTE-MATRIX.md` + `make e2e-remote-matrix` —— Remote 方法
  **运行时**全量对照：对 `docs/WIRE-AUDIT.md` 里两边都有的 162 个方法，在 ZeoKeel 与已发布 DSH 两个真实
  web profile 上各调一次最小合法请求，比 `{ok, code, body-shape-hash}`；方法清单取自
  `tools/wireaudit -matrix`（审计与矩阵同源，不会漂移）

**2026-12-04 收尾批次：对照矩阵、性能 / 隐私 / 桌面门槛**

- `tools/e2e/tool-matrix.mjs` + `docs/TOOL-MATRIX.md` + `make e2e-tool-matrix` —— 工具面**运行时**对照：
  两侧各起真实 web profile，用回环假 Messages 端点截下模型请求体里的 `tools` 数组，比 6 种模式的工具数、
  顺序、description、input_schema、分批、注入、结果 meta 与 `tool_choice`（`default` 33 / `plan` 34 /
  `minimal` 2 / `ptc` 1 / `mcp` 38 / `mcp-lazy` 37）；内置比对器自检 5/5，并单列已发布 DSH 自身的版本偏移
  （`1d52f725`）
- `tools/perf/{baseline.sh,measure.mjs,querybench,firstscreen.py,report.py}` + `docs/PERFORMANCE.md` +
  `docs/perf-baseline-2026-12-04.json` —— 性能基线一把跑（冷启动 2.42 s / 空闲 RSS 102.4 MiB / 1003 事件
  `session/events` 21.6 ms / 单轮 35.0 ms / 二进制 76.1 MiB，附已发布 DSH 同项对照与每阶段 loadavg）（`a26694cf`）
- `tools/privacy/egress-check.sh` + `docs/PRIVACY.md` + `make privacy` —— 出站流量无回归网：`unshare -nm` 里跑
  首屏 + 一轮对话，`ss` 采样断言只连回环，自带"故意外连必须被抓到"的负例；30 条出站路径逐条入册（`bd25c59e`）
- `tools/desktop-probe/`（`smoke.sh` + `wscheck.py` + `assert-report.py` + `break-gzip.py`）+ `make e2e-desktop`
  + `docs/DESKTOP.md` —— 桌面壳首屏冒烟门槛：Xvfb 真跑、DOM/console/mux-101/截图四组断言，每次先跑
  正确源/缺陷源的正向对照自检（`c7ac4824`）
- `Makefile` 目标扩到 42 个（新增 `verify`/`verify-full`/`gofmt`/`race-hot`/`vet-gtk3`/`cross-vet`/
  `windows-parity`/`parity-check`/`docs-targets`/`e2e-*-matrix`/`e2e-desktop`），`make help` 与文档命令表同步
  （`5a5670ff`、`c7ac4824`）
- `tools/capaudit/discover.go` —— DSH 源码自动发现（`-dsh` > `$DSH`/`$DSH_SRC` > 同级 clone > `node_modules`
  所在 workspace 根 > `~/.cache/*/src/dsh`），找不到时列候选退出 2；豁免与"无法判定"排序固定后 8 次重跑
  逐字节相同（`5364a8a5`）
- `tools/wireaudit -matrix` —— 导出"两边都有"的 Remote 方法清单给运行时矩阵消费，审计与矩阵**同源**（D37）；
  `session-controller` 两批 host spec（`04b2d5e0` 123 例、`8a67fecd` 76 例、`c03f8ae6` 33 例、
  `4ace55ac` 73 例、`84081399` 49 例）、`agent-loop` 两批（`1d1167bd` 111 例、`59938b47` 54 条 →
  342 个测试函数）、`llm-deepseek` runtime.spec 152 例（`619cc584`）、`subagent-codex` 回滚与次序矩阵
  （`39b87c3d`）、`subagent`/`tool-subagent` A 类清零（`71017f74`）
- 文档：`RACE-SWEEP-3`、`REGRESSION-2026-12-03-a/-b`、`REMOTE-MATRIX`、`TOOL-MATRIX`、`PERFORMANCE`、
  `PRIVACY`、`DESKTOP`、`CAPABILITY-AUDIT`、`PARTIAL-CAPABILITY-AUDIT` 与 `docs/GETTING-STARTED.md` 入册；`docs/HANDOFF.md` §1/§3/§5/§6/§7 同步到最终事实（D34–D39）；生成物在干净树重生成
  （`31c4aeb7`、`d6553743`、`5350f7e9`、`19dafab9`、`e828fb26`、`5364a8a5`）

- `packages/session/session-persistence-sqlite`、`third_party/include` —— 补漏：sqlite 的 `Spec` 观测点
  （`create`/`stat`/`open`，agent-loop `fork-source` spec 依赖）与 include 的 local id 用例入册（`c8747826`）

- **阶段 3 中段批次与 A 类批次 1**（收尾时补入台账）—— `dcd038ac`（第四十二批：schedule 生命周期三类 spec，
  约 60 例：`plugin.spec` 全 24 it、`source-delivery.spec` 28 中 22、expected e2e 8 个场景 + 生命周期 harness）、
  `3afd3cc1`（第四十七批：core 的批次 abort、配置起步回滚、teardown 聚合与 surface 投影，31 例）、
  `c25a00a5`（第四十八批：`cordis-host-runner` 文件级对照表 10 文件 16990 行 + 16 例 + D5 边界逐条）、
  `9c49ae55`（第五十六批：llm-deepseek 未移植 9→3 条、22 例）、`01db3a93`（第五十七批：19 包 `-race` 抽检，
  2 处测试侧竞态；`client/connection`、`client/hmr`、`third_party/hmr` 升 done）、`5cbe8c00`（第六十二批：
  `boot/hmr` 接上 `recomposeProfile` —— 真实补丁写入后行停止并重挂、`{"changed":true,"application":"applied"}`，
  插件开关**保存即生效**）、`38ea465d`（A 类批次 1：`core/session` 升 done、sqlite 补 7 条、agent-loop 补 1 例）
- `packages/experimental/{liveshare,liveshare-protocol,llm-mock}` —— 补 `status: skip` 的 PARITY（D4），
  "未开始"归零（`a628d905`）；`docs/RACE-SWEEP-3.md` 数字订正（加深轮 4 包）（`77545eb6`）

### 修复

**2026-12-04 可选 bundle 批次（移植中查出的真缺陷；每条都是"前 → 后"）**

- `packages/experimental/client-ui-office-frame-forwarding` —— ①宽限期 token 用 `new(struct{})`（零尺寸分配会复用
  地址），旧 expiry 与新 token 相等，队列里的过期任务会关掉刚重挂的文档 → 每记录 `orphanGeneration`，reattach/
  Retain/closeDocument 递增，等价 DSH 的 timer 身份比较；②schemastery transform 对原始数据再调一次回调时
  `overscanViewports: 1` 是 Go int 而 `fraction()` 只认 float64，整包配置被判 `invalid config` →
  `fraction()` 用 `cosmokit.ToNumber` 接 Go 数值并返回 float64（DSH 数字同型）。
- `packages/experimental/forge` —— 轮询 lane 在起 goroutine 前未标记 `fetching`，0 延迟 timer 会为同一 lane 连开
  多个 fetch → 起 goroutine 前标记。
- `packages/experimental/forge-session` —— `quoteWords` 与 DSH `shell-quote` 不符（`=`/`@`/`:` 未转义）→
  按 spec 逐字期望转义；导出 `CompileRules` 供 provider 的行为测试使用。
- `packages/experimental/timeline` —— 空 discussions 导出为 nil（DSH 省略该成员）→ 省略。
- `packages/experimental/cua` —— 应用身份/坐标等若干处按 DSH 行为校正（见该包 PARITY）。
- `third_party/schemastery` —— 新增 Go-only `Refine`/`WithRefine`（JSON 不变），承载 DSH 配置的跨字段校验。
- `tools/capaudit` —— `RegisterBrowserOnly` 注册的行未被计为 `entry`，browser-only 宿主行被误报能力缺口 → 计为
  Loader 行（门槛缺口 3 包 → 0）。

**2026-12-04 收尾批次（A 类补测与最终对照一起修出来的真缺陷；每条都是"前 → 后"）**

- `packages/api/session-controller` —— 六批 host spec（123 / 76 / 33 / 73 / 49 例）同时修掉 13 处真缺陷：
  ①**权限失效**：Session 资源解析器只认 `map[string]any`、读不到网关传来的已解码请求，`session/page`、`session/follow`、`session/projections` 全退化成 global 资源，**任何 session 作用域角色都授权不了这些调用** → 新增 `requestObject`
  按 wire JSON 摊平（`04b2d5e0`）；②`session/fork` 省略 `atSeq` 且没有完成 turn 时 `*request.AtSeq` 空指针
  panic（`gateway/internal`）→ 干净的 `session/fork-unavailable`（`8a67fecd`）；③迁移预检吞掉 `stat` 失败、
  观察阶段再读一次 → 预检失败即止（`8a67fecd`）；④`subagentDescriptor` 只认 map 而投影给的是类型值 →
  所有 subagent 地址的 history 读报 diagnostic（`8a67fecd`）；⑤已取消的投影读返回裸 `context.Canceled`
  （DSH 是 `gateway/cancelled`）→ 入口统一映射（`04b2d5e0`）；⑥抛异常的投影视图打垮整张列表 → `recover` +
  警告、只降级该行（`04b2d5e0`、`c03f8ae6`）；⑦`validateAddress` 把 descriptor 的"缺键"与 `null` 都判
  corrupt → 按键存在性两分 corrupt/unsupported（`c03f8ae6`）；⑧`Prompt` 里 `binding, _ := uploads.BindPrompt(...)` 吞掉拒绝，被 retire 的 receipt 仍被投递 → 原样返回 `session/attachment-invalid` /
  `FILE_NOT_STAGED`（`4ace55ac`）；⑨失败的 `PromptFileBinding` 从不回滚、receipt 永久绑在失败 requestId 上 →
  `defer binding.Dispose()`（`4ace55ac`）；⑩`SelectModel` 调 `ResolveCallConfig` 漏传 `reasoningEffort` →
  不支持的档位被接受并落盘（`84081399`）；⑪prompt admission 把附件 provider 的 `RemoteError` 包成
  `session/agent-busy` → 原样透出 `gateway/internal`（`84081399`）；⑫`hasProviderAPIKey` 吞掉
  `credentials.describe` 的拒绝 → 当成"没有 key"（`84081399`）；⑬`session/search` 失败时缺
  `SessionQueryError: ` 类名前缀（DSH 用 `String(error)`）→ 补前缀（`10c58949`）
- `packages/core/agent-loop` —— 两批补测（+111 例、最后 54 条）修掉 5 处真缺陷：①`cancel({keepInbox:true})`
  未撤销 Go 的 wake latch，停放的排队输入在收敛时**被自动重放**（DSH 不重放）→ `Cancel` 对运行中 turn 一并清
  `wakeRequested`（`1d1167bd`）；②插件配置校验缺失（`maxParallelToolCalls=0/1.5`、显式空 `sessionId` 被
  静默接受）→ `Activate` 顶部按 `ConfigSchema` 先校验（`1d1167bd`）；③工具批次调度器失败时**丢弃已结算的
  兄弟结果** → 先排空并按模型序提交、失败一落地就阻止再起 body（`59938b47`）；④失败 attempt 的 durable 结算
  被拒时**丢失 provider 错误** → 返回 `AggregateError`（provider 在前）（`59938b47`）；⑤重叠 AgentLoop 重载
  被拒 + inbox 重入死锁 → 工厂/服务槽改在 teardown 起始释放，重入返回 `agent inbox cannot reenter…` 而不是
  挂死（`59938b47`，旧偏差 21 作废）
- `packages/subagent`、`packages/subagent/tool-subagent` —— `protocol.RemoteError` 缺 `ErrorName`/`ErrorCode`：
  工具体里返回的 registry `RemoteError` 落到 `tool/result.error.info` 时**丢掉 `{name,code}`**（读不到
  `agent-preset/not-found`）→ 补两个方法 + 回归用例（`71017f74`）
- `packages/subagent/subagent-codex` —— ①未发布失败回滚时**不带 exit code**（改前 5 次 4 次缺）→ `awaitOutcome`
  稳定带上（`39b87c3d`）；②`recordRequestDiagnostic` 不复查 `hasTurn`，提交边界**丢掉无人值守诊断** → 复查
  （回归 100 轮 + 人为放大窗口双向验证）
- `packages/subprocess/subprocess-local` —— ①`discardSpill` 在 `Close` 失败时**丢句柄**（DSH 保留 fd 让 seal
  重试）→ 保留（`00d668d9`）；②managed-owner 的 `Cleanup` panic 会**崩宿主**（DSH 用 `void done.catch` 吞掉）
  → 新增 `containOwnerCleanup`（普通 handle 与 terminal 两处）；③scope"未启动"判定在**另一个 goroutine** 里
  落账，下一次 Select 仍信任失败判定（负载高时 8/30 复现）→ promise 增 pre-settle 观察者、按 generation
  作后置条件（`589fdb9f`）；④SIGTERM 可能被"范围已退出"观测吞掉（JS 靠微任务保证先发 TERM）→ 补时序
  （`27b834c0`）
- `packages/mcp/mcp-client` —— stdio transport 的 `Connect`×`Close` **数据竞争 + close 事件丢失**（onClose/
  receiver/logger 无锁、`WaitGroup` 误用、`Close` 先置 `closed` 导致 `emit` 被跳过、Start 在 ctx 已取消时
  不收尸）→ 新增 `observers`（锁外回调、只发一次、晚装订阅者不丢）、退出协程无条件幂等 `emitClose`、
  `pendingMu+pendingCond`；修前 `-race -count=20` 复现 1 次、修后 `-count=50` 0 race（`8c79ba31`）
- `packages/goal/goal-round-driver` —— attempt 的 `phase/stale/cancelled` 在 `d.mu` 外被读、卸载路径在锁内写
  （真 DATA RACE，`sdk/server -race -count=10` 稳定打出）→ 两处都改为锁内快照；修后 `-race -count=10` 0 次
  （`27b834c0`）
- `packages/llm/llm-pi-ai` —— OAuth 回调页在"报告结果 → 调用方关闭 server"的窗口里被丢弃，浏览器拿到 EOF →
  修前 38/4000、修后 0/4000（`27b834c0`）
- `packages/api/session-controller`（状态监听）—— "读完 → 等下一次变更"之间**丢失失效**，`observeState` 永不
  发布新状态，取消还被当成错误返回 → 修前 9/100、修后 0/100（`27b834c0`）
- `packages/ptc-runtime-node`（测试侧）—— `TestInitializationTimeoutAndAbortDiscardPartialState` 在 `<-entered`
  上无上限等待，整包**永久挂死**（本轮两次 2156 s / 420 s）→ 改为"等钩子或等 run 结束"，结束时用真实错误
  `t.Fatal`（`27b834c0`）
- `packages/workflow/workflow-ptc`（测试侧）—— 取消后立即采样 `request.Signal.Err()`（Go 的 `AfterFunc` 比
  DSH 的同步 `AbortSignal` 晚约 1.1 ms），断言 100% 落空且失败后不释放 provider → 一行断言**挂成 2m30s** →
  改为等 `<-request.Signal.Done()` 并校验 cause、release 放 `t.Cleanup`（失败 0.02 s 秒退）（`483c91b1`）
- MCP 三资源工具与 on-demand 加载器 —— 参数 schema 是手写字面量、多了 `additionalProperties:false`（DSH 的
  投影只产出 `{type,properties,required}`），**模型看到的 schema 比 DSH 更严** → 改走
  `tools.ParameterSchemaSpecToJsonSchema` 投影；修后 `mcp`/`mcp-lazy` 逐字节一致（`1d52f725`）
- `zeokeel web --help` —— 缺整段 Examples（6 条命令 + 2 条续行说明）、多显示一行 `--patch`（那是 launcher
  旗标）、Options 段缺 commander 的 80 列折行与 33 列续行缩进 → 换成 DSH 逐字节文本并保留功能；golden 用发布版
  DSH 0.2.2-rc.5 的 stdout，两处测试都做过 mutation 验证（`bfbbfd80`）
- `apps/desktop` —— ①Edit 菜单在菜单栏**不可见**（模板照搬 Electron 的 `editMenu` 角色后 `AddSubmenu("")`）→
  补标题与角色回退；②隐藏的 F12 项渲染成**空白菜单行**（GTK3 `setHidden` 可见性参数传反）→ 跳过隐藏项、加速器
  改绑窗口键绑定；③`Settings…` **永久置灰**（`EnteredWorkspace` 从未赋值）→ `shellMenuState` 显式 true；
  ④macOS 日志/崩溃报告目录改用 `~/Library/Logs/<name>`（`92605cd4`）
- `apps/desktop`（壳的反向代理，**白屏根因**）—— ①把渲染器的 `Accept-Encoding` 转给宿主又删掉
  `content-encoding`，页面拿到"没有编码声明的 gzip 流"，JS 第一个字节 `SyntaxError`，**一个脚本都没执行 →
  白屏**；②同表还删了 `upgrade`/`connection`，Go 的 `ReverseProxy` 在 `ModifyResponse` 之后才比较升级 token，
  **WebSocket 永远 502**、页面常驻"重新连接中" → 不转发 `Accept-Encoding`、`content-encoding` 移出 withheld
  表、101 直接透传；修后 Xvfb 真跑首屏可交互（1355 元素 / 81 块 / errors=[] / mux 101）（`7c938a74`）
- `packages/llm/llm-deepseek-api-key`、`llm-deepseek-account`（同一批运行时对照）—— provider 的 `settingsNs`
  取 Loader **uid**，在 include 里成了 `include:llm-deepseek` 而不是 DSH 的 `llm-deepseek` → 新增
  `loader.LocateLocalID` 改用 entry 自己的 `options.id`（`10c58949`）
- `packages/session-query/session-log-export` —— `/export` 命令**从未注册**（`commands/list` 比 DSH 少一条）；
  DSH 的 inject 是 `['commands','connection']`、Go 只声明 `connection`，且本地 `CommandsKey` 接口签名与
  `commands.CommandRuntime.Register(ctx, …)` 对不上，`ctx.Get` 永远失败后静默跳过 → 真 inject + 走
  `commands.Key` 注册；现 6=6（`10c58949`）

- `packages/session-query/session-log-export` —— `/export` 命令此前**从未注册**（`commands/list` 比 DSH 少一条）：
  DSH 的 inject 是 `['commands','connection']`，Go 侧只声明了 `connection`，且本地 `CommandsKey` 接口
  （`Register(CommandDefinition) func()`）与 `commands.CommandRuntime.Register(ctx, …)` 的签名对不上，
  `ctx.Get` 永远失败后静默跳过。改为真 inject + 走 `commands.Key` 注册后 `commands/list` 与 DSH 一致
  （运行时对照 `docs/REMOTE-MATRIX.md` 发现）
- `packages/llm/llm-deepseek-api-key`、`packages/llm/llm-deepseek-account` —— provider 的 `settingsNs` 取
  Loader **uid**（`loader.Locate`）在 `include` 里是 `include:llm-deepseek` 而不是 DSH 的 `llm-deepseek`，
  连带 `llm/listConfigurableProviders` 的 `settingsNs` 走形、`session/initializeDefaultModel` 在「有环境凭据」
  时误判为无 key 而报 `session/provider-models-unavailable`（DSH 成功）。改用 entry 自己的 `options.id`
  （新增 `loader.LocateLocalID`，与 DSH `ctx.fiber.entry?.options.id` 同义）
- `packages/api/session-controller` —— `session/search` 不可用时的文案按 DSH 的 `String(error)` 模板补上
  `SessionQueryError: ` 类名前缀（`session search failed: SessionQueryError: …`）

- `packages/mcp/mcp-account`（`connectorAccounts/watch`）、`packages/schedule/schedule`、
  `packages/boot/plugin-manager`、`packages/api/session-controller` 等 15 条真实线差异 —— 按线协议审计逐条修掉并归零：
  `connectorAccounts/watch` 的 `display.connect.operation` 改为必填、`schedule/list` 与 catalog 的
  `lastDelivery.targetSessionId` 去 `omitempty`、`pluginManager` 7 个方法补 `PackageResult` 等字段、
  `pluginManager/pluginInventory` 的 `meta.title/description` 改为可缺省指针、
  `session/canOpenWorkspacePath`/`openWorkspacePath`/`workspacePathApplications` 补注册（`25bce241`）
- `packages/api/session-controller` —— 冷会话 `fileReferences/list` 改为解析即 resume（K-2 在仓库侧落地，
  内核 0 行改动）：未知会话仍返回逐字节相同的 `session/not-found`，子代理会话报 `session/agent-busy` 且不 resume
  （`fff2f729`）
- `packages/core/agent`、`packages/client/*` 等替身与重复实现清理 —— 三处 Agent 替身、action-cards /
  workspace-files / file-upload / fs-sandbox / terminal-controller 的替身改用真实 fs / sandboxPolicy / sessions；
  `DshClientManifest` 改为 `packagemanifest` 的类型别名；`SchemaNode`/`Volatile` 改用 schemastery；
  `IsRemoteJSONValue` 去重到 `typert/protocol`（`a69ade4d`、`715ce83f`）
- `tools/dshinv -check`（D22）—— PARITY 标 `done` 但"未移植"列表非空即报错，改正虚标
  （`tool-registry-ptc` → partial 并补 21 个审批升级用例）（`dd615910`）
- 首屏 `pluginEvents` 的 graph —— 除 entry 顺序（D26）外与 DSH 逐字节相同；`agentPresets/list` 由 404 变为 200/ok
  （`dd615910`）
- `packages/connector/{feishu,wecom,tencent-meeting,linear,notion,tencent-docs}` —— 按 D7 去掉自造的 CLI
  自动下载，缺失时给 DSH 原文的 binDir 指引；linear/notion/tencent-docs 删掉自造 seam 改用真实服务（`b846a47d`）
- `packages/host/product-telemetry-otel`、`packages/client/product-analytics` —— 默认端点为空、不向 DeepSeek
  收集器发送任何数据；product-analytics 断言只发 `desktop_app_launch`、不含 device_id/user_id/主机标识
  （`a69ade4d`、`82827a4e`）

- `third_party/schemastery` —— 补 `.default(undefined)` 语义（`DefaultUndefined`）：投影不再写出 `"default": null`；
  该改动此前只在工作区，而 `packages/core/system-prompt` 已提交依赖它 → 纯净检出不可编译（`d9979607`）
- `packages/connector/{linear,notion,tencent-docs}`、`packages/client/product-analytics` —— 修两处 master 门槛阻塞：
  `mcpmanager.Plugin` 改指针接收者后三包测试仍用值构造；`product-analytics` 的 `environment_composition_test.go`
  的 build tag 写了 `linux||darwin||windows` 却用 `x/sys/unix`（按平台拆成三个文件）（`6eb4954b`）
- `tools/dshinv` —— PARITY 判定漏洞：首行缺/非法 `status` 过去被静默当"进行中" → 直接报"缺 status"并让 `-check`
  失败；15 个缺 status 的包按实际判定补齐（9 done / 6 partial）（`ba98548a`）
- 门槛与竞态五项（RELEASE-READINESS §6 的建议 1–4）：sqlite golden 的 11 个 `.segments/*.json` 把
  `/data/zeokeel` 改 `{{repo}}` 并由 `relocate` 从 `go.mod` 定位仓库根后替换；`journey-chat` 断言 19 一次性取样
  改有界 `until`；lsp stdio 先 `head -c 1` 读一帧再退；schedule 的 `0 persisted inputs` 改 `whenIdle→flush→读日志`、
  credentials-local 夹具改先 truncate 再写（`4e4be933`）
- 启动期 `settings/describe` 的 `revision` 抖动 —— describe 读到半个 reconcile 的 include 树 → 快照串行化
  （释放 `make e2e-boot` 的 `web.revision` 偶发，`eb49630d`）
- 夹具：`.env` 分层用例的同进程环境泄漏（`80a71fcd`）

#### 真缺陷（修复前行为 → 修复后行为）

**沙箱 / 并发 / 网关（wave 3h 审计三项 HIGH）**

- `packages/core/session`、`packages/terminal/terminal-bash` —— 沙箱模式围栏缺失，持久 shell 可从
  `danger-full-access` 之后继续在更严模式下写盘（沙箱逃逸）→ 移植 `ensureSandboxModeFence`：`Session.AddAppendVeto`
  提交前否决点 + terminal-bash 在 `Spawn` 时装 owner 级围栏（随 Agent ctx 释放）（`dd615910`）
- `packages/api/gateway` —— `/remote-stream` 关闭时已入队帧的结果永不结算，生产者挂死 → 连接锁内一次性关闭代际 +
  `failQueued()`，写循环退出时也失败剩余队列（`dd615910`）
- `packages/core/agent-loop` —— inbox "读投影→append" 无锁、唤醒锁存漏阶段、abort cause 被压平、teardown 无界
  → 整段加锁 + 提交前否决兜底 + 原子 cause + 2 分钟有界 teardown（`dd615910`）

**会话与盘面**

- `packages/session/session-format` —— 循环引用的 `sf.Value` 让 `writeJS` 无限递归，栈溢出且 fatal 不可恢复
  → 加 10000 深度上限并返回 `ErrDeepJSON`（`e3c2f364`）
- `packages/session/session-format` —— `ToJSONValue` 接受含 `sf.Undefined` 的载荷并序列化成 `{}`（DSH 拒绝）
  → 反射遍历拒绝（`e3c2f364`）
- `packages/core/session` —— `AppendBatch` 空成员报的是自造文案 → DSH 原文
  `session batch has an empty member at index N`（`e3c2f364`）
- `packages/session/session-format-catalog` —— `CurrentSessionMessageProjections` 为空，恢复管线拒绝 image/offload
  事件（整条恢复断掉）→ 装入 `imageOffloadProjection`（`87ea603e`）
- `packages/session/session-persistence-jsonl` —— `List` 吞掉路由目录 `ReadDir` 错误，漏报孤儿会话 → 向上传播
  （`c1d24ddf`）
- `packages/session/session-persistence`（stored-artifact）—— 错误里缺 `location` 字段，无法定位坏制品
  → 补 `location`（`c1d24ddf`）
- `packages/session/session-persistence-sqlite`（Windows）—— 路由/归档发布是 check-then-rename 且目录创建不持久，
  崩溃可丢会话 → `MoveFileExW(MOVEFILE_WRITE_THROUGH)` 写穿（`c1d24ddf`）
- `packages/session/session-persistence-sqlite` —— 派生表重建的后台 goroutine 读裸包变量 `execHook/execAfterHook`，
  `-race` 下偶发 DATA RACE → `setExecSeams`（RWMutex + serial）（`dd5acf4e`）
- `packages/session-query/session-query-sqlite` —— `SessionCorpus.Load` 提前校验 surface，`traceEvent` 对非法
  surface 报 `INVALID_SURFACE` 且无错误码（DSH 先判 target → `EVENT_NOT_FOUND`）→ `cloneSessionEvent` 只克隆不判
  （`dd0305a3`）
- `packages/schedule/schedule` —— 时间回调对 `SOURCE_CLOSED` 也告警（DSH 明确吞掉）→ 吞掉（`932e4fb4`）
- `packages/schedule/schedule` —— `allTasks()` 吞掉 `Entries()` 错误，quarantine 后把"读不出来"谎报成"没有任务"
  → 新增 `CatalogChecked()`，`Catalog()` 保留并记偏差（`932e4fb4`）
- `packages/schedule/schedule` —— `"status": null` 被静默读成 `active`（DSH 的 enum 拒绝）→ 拒绝（`932e4fb4`）
- `packages/schedule/schedule` —— `earlierRecordsUnavailable/Pruned` 接受 `null` → 要求真布尔（`932e4fb4`）

**agent 循环 / 压缩 / 计量**

- `packages/compaction/compaction-basic` —— `agent/request-error` 溢出恢复从未注册（`overflowRetries`/`overflowAgents`
  是死代码，溢出永不重试）→ 注册恢复监听（`3ac8aa48`）
- `packages/compaction/compaction-basic` —— `contextAbort` 用 `signal.Err()`、`mergeSignals` 用 `WithCancel`，
  把 `WithCancelCause` 的原因压平成 `context canceled`（DSH 抛 reason）→ 同步合并的 `mergedSignal` 保留 cause
  （`3ac8aa48`、`bc5246e3`）
- `packages/compaction/compaction-basic` —— `CompactNow` 把任务错误一律归为 busy/cancelled → 按真实错误分类
  （`3ac8aa48`）
- `packages/compaction` —— 图像 offload 摘要监听同样丢取消原因 → 共享 `compaction.SignalReason`（`3ac8aa48`）
- `packages/llm/llm` —— `content.go` 的 `quoted` 五处 `ReplaceAll` 是自替换（no-op），`<>&` 与 U+2028/29 仍被
  `encoding/json` 转义，模型可见的 handle 文本与 `JSON.stringify` 不符 → 非 HTML 转义编码器（`6cb943d2`）
- `packages/llm/llm-deepseek` —— `waitForUpload` 在"已启动未登记"窗口被中止时不取消共享上传 → 取消（`c1d24ddf`）

**LLM provider**

- `packages/llm/llm-pi-ai`（anthropic）—— 请求发到 `/v1/messages`，漏 `/v1/messages?beta=true` → 补 beta 查询
  （`320985a0`）
- `packages/llm/llm-pi-ai`（google）—— 请求体键序不符 `@google/genai` 转换器 → 按 parts→role、text→thought、
  `functionCall{args,id,name}` 重建（`320985a0`）
- `packages/llm/llm-pi-ai`（凭据）—— header `null` 语义缺失、Copilot/Cloudflare 未派发、Codex 没有 WebSocket
  传输、交互式 OAuth grant 完全不可用 → 四类全部落地（`dc402d15`）

**MCP / 连接器**

- `packages/mcp/mcp-client` —— OAuth redirect URI 拼接丢前导斜杠（回调完全不可用）→ 补前导斜杠（`b846a47d`）
- `packages/mcp/mcp-client` —— `WWW-Authenticate` 未剥离 `Bearer` scheme，`resource_metadata` 永远解析不到
  → 先剥 scheme（`b846a47d`）
- `packages/mcp/mcp-client` —— OAuth 回调不校验 state/host/path/iss（CSRF 与混用风险）→ 全量校验（`b846a47d`）
- `packages/mcp/mcp-client` —— `Host.Mount` 吞掉被拒激活错误，`failed/load` 的 `lastError` 为空 → 记录
  （`b846a47d`）
- `packages/mcp/mcp-manager` —— `mount()` 在 `Ready()` 失败分支重复取 `opMu`，reconcile 自死锁、不可达 URL 挂死
  → 改为不再重入（`b846a47d`）

**终端 / 子进程 / 工具**

- `packages/api/session-controller` —— `fileReferences/list` 与 `skills/list` 只 `WithService` 未 `Provide`，
  任何调用都 service-unavailable → 补 `Provide`（`ea78aa44`）
- `packages/api/session-controller` —— `skills/list` 把读投影断言成 `*string`（实际 `string`），断言静默失败
  → 改正类型（`ea78aa44`）
- `packages/terminal/terminal-bash` —— `Initialize` 与读 goroutine 并发，shell 输出早于首次 `send`（MOTD 空、
  就绪丢失）→ 先取 scrollback 快照并预填该 send 视口（`61a8b284`）
- `packages/subprocess/subprocess-local` —— `Running` 与输出 drain 混淆，清理时误报 surviving pid → 分开判定
  （`dccfbcfb`）
- `packages/subprocess/subprocess-local` —— PTY 背压只按整块检查 → 按可用空间检查（`dccfbcfb`）
- `packages/subprocess/subprocess-local` —— 预取消的报错泄漏 `context canceled` → DSH 文案（`dccfbcfb`）
- `packages/subprocess/subprocess-local` —— `/proc` syscall 参数上界写错（应为 2^53−1）→ 修正（`dccfbcfb`）
- `packages/subprocess/win32-process` —— Win32 错误缺系统文本、环境块折叠键顺序不确定 → 补系统文本、稳定顺序
  （`dccfbcfb`）
- `packages/document/office-kit` —— `OpenDocument` 把调用者 options 整体替换 provider options，任一 override 都会
  丢字体目录与归档限额 → 非零/non-nil 合并（`82827a4e`）

**宿主 / 客户端**

- `packages/client/remote-connection` —— `net/http` 的 `Body.Close` 会阻塞丢弃未完成的 chunked 体（DSH 的
  `request.destroy` 不阻塞），`Dispose` 挂死 → 异步关闭（`25fa9e66`）
- `packages/client/remote-connection` —— 卸载顺序错（先撤路由再 cancel lifetime）→ 先 cancel lifetime → 撤路由
  → 排空（`25fa9e66`）
- `packages/bundle/web-app` —— 缺 bind 地址的 zone-id 拒绝、缺 `shellEnv` 的 `web-runtime`/`DSH_WEB_URL` 贡献者、
  无 `ConfigSchema`（缺省 false）→ 三项补齐（`fec72779`）
- `third_party/loader` —— 激活开始时不记录条目 fiber，`typert-loader` 偶发漏注册 → 起行即记录（`715ce83f`）
- `packages/subagent/tool-subagent` —— `defaultModel` 被 schemastery 物化成 `{}`，`model-selection-settings` 行在
  web profile 直接 failed（DSH 用 `.default(undefined)`）→ 加 `.Default(nil)`（`ce55dd61`）
- `packages/host/webserver` —— 升级中间件阶段测试记录的数据竞争 → 修（`0c46e617`）
- `packages/credentials/credentials-local` —— Windows 构建失败 → 改用 `util/atomic-write`（`fa8ab6ef`）
- `third_party/schemastery` —— `I18n`/`Clone` 子节点创建顺序导致 refs 不稳定 → 按插入序创建（`013375ac`）

**subagent / SDK / ACP**

- `packages/subagent/subagent` —— activation 结果折叠无锁（`session/event` 是全局监听器），多子代理并发折叠同一
  activation 触发 DATA RACE → `activation.mu` 下折叠并快照（`a5b8bb9f`）
- `packages/subagent/subagent` —— catalog 的非法 fact 被静默吞掉（v0 unknown、负 `createdAt`、非 v3 的 `name`，
  checkpoint 也不校验）→ 按 DSH 逐项拒绝（`5f72d592`）
- `packages/subagent/subagent` —— caller 投递外部 run 时写入 `name:""` 的非法 catalog → 拒绝（`5f72d592`）
- `packages/subagent/subagent` —— 外部 backend 的 `startActivation` 阻塞到 run 结算（应立刻返回）→ 立即返回
  （`5f72d592`）
- `packages/subagent/subagent` —— 重复 provider 名注册直接 panic → 返回 `DUPLICATE_PROVIDER`（`5f72d592`）
- `packages/subagent/tool-subagent` —— `maxDepth: 'provider-managed'` 配置无法加载 → 可加载（`5f72d592`）
- `packages/sdk/protocol` —— 请求处理内联在读循环里，长 `session/prompt` 会卡死传输（cancel 与客户端应答永不到达）
  → 每请求独立 goroutine、按到达序、panic→`-32603`（`8bb9591f`）
- `packages/acp/acp` —— 已中止的请求仍入队内容 → 不再入队（`8bb9591f`）
- `packages/acp/acp` —— 取消未绑定具体 prompt，迟到的 abort 会取消下一个 prompt → 绑定到具体 prompt（`8bb9591f`）
- `packages/acp/acp` —— `initialize` 接受显式空 `reasoningEffort` → 拒绝（`8bb9591f`）
- `packages/acp/acp` —— 数值 `timeZone` 报 JSON 类型错而非 DSH 文案，且去空格后接受 `" UTC"` → 按 DSH 文案拒绝
  （`8bb9591f`）
- `packages/bundle/headless` —— runner 用激活期 ctx，`-race` 下报 `cannot create effect on inactive context`
  → 每次尝试独立 ctx（`8bb9591f`）

**PTC 运行时**

- `packages/ptc-runtime/ptc-runtime-node` —— Session 策略变更竞态下 `Run` 等待自己的策略注册项，双向互等死锁
  （Node 事件循环下不可达，Go 稳定复现）→ `RegisterAdmitted` + `Wait(sessionID, own)` 排除自身（`68f1c0b6`）
- `packages/ptc-runtime/ptc-runtime-node` —— 输出管道已上报传输错误后仍被判"未干净排空"并覆盖错误文案
  → 保留首个错误（`68f1c0b6`）
- `packages/ptc-runtime/ptc-runtime-node` —— 两个既有用例依赖事件清理的异步时序，`-race` 必挂 → 改回 DSH 的
  detach 顺序（`68f1c0b6`）

**SSH**

- `packages/ssh/ssh` —— `SshRpcPeer.receive` 在"响应写完"之后才释放 active 槽；单槽 peer 上两个顺序请求之间因此
  出现窗口，`atCapacity` → `errUnexpectedRequest` → 整个 peer 被 `Close`，后续调用读到 EOF
  （"SSH helper disconnected; outcome is unknown"）→ handler 返回即释放槽（产品侧 8 行）（`91d6608b`）

**测试支撑**

- `packages/test-support/llm-replay` —— `badge` 用 `Dict(String)` 拒绝 DSH 合法的 `text:{en:…}` → 接受
  （`fec72779`）
- `packages/test-support/loader-smoke` —— 吞掉 `Followup`/`WhenIdle` 错误且缺 `Type:"result"` → 传播并补齐
  （`fec72779`）
- `packages/test-support/llm-mock-server` —— 两处测试与服务端记录竞态 → 有界等待记录落定（`fec72779`）
- `packages/test-support/m2-journey` —— `follow` 与 `prompt` 之间竞态（未等 snapshot 就 prompt，durable journal
  被截断）→ 等首帧 snapshot 再 prompt（`270c78ea`）
- `packages/jobs/jobs-local` 服务查找数据竞争在**内核**侧（`zeokeel-kernel` v0.1.2 修复）（`96c33637`）

**loader / include / 插件（过期回声、并发丢更新、数据竞争）**

- `third_party/include` —— `sameConfig` 比较**切片**（`[]any` 用 `==`）永远为 false，守卫完全失效：既挡不住过期
  回声，也会把 A→B→A 的合法回滚当回声丢弃（`enable` 报 `Application:overridden`，`-race` 下 5/5 红）
  → 改结构性判定：`EntryTree.Seq` + `writeSeq`（见 D30）（`eadc0a9f`、`4668ad38`）
- `third_party/include` —— `read()` 成功且同轮有 pending write 时把写入吞掉（丢更新）；嵌套 `SaveConfig` 与
  reconcile 无同步；`UpdateConfig` 的 `EnsureInsertIDs` 在发布 `i.config` 之后 → 补 `dirtyWrite`、串行化、
  `persistPatches` 在 `i.mu` 内取快照（修前 50% 概率丢更新，修后 50/50 通过）（`eb3490c9`）
- `third_party/loader` —— `Entry.SaveConfig` 把**活 map**交给提交钩子（钩子在 loader 锁外做 journal diff），
  与 `Entry.update`/`EntryGroup.Create`/`syncOwnerLocked` 的锁内写在 `-race` 下报竞争 → 报告改为自带快照
  （`Options`/`Legacy` 深拷贝、`optionsLocked()`、id 扫描移进锁内）；`SaveConfig` 并发用例修前必红（DATA RACE）、
  修后 `-race -count=20`×5 绿（`4668ad38`）
- `third_party/loader`、`third_party/include` —— `EntryGroup.data` 与 `entry.options.config` 在 Go 是两份 slice
  （DSH 是同一数组对象）→ `ownsConfig` + `syncOwnerLocked`；文件 reconcile 与树变更并发会静默覆盖运行时变更 →
  `EntryTree.Mutation` 串行化；include 原为只读 → 可写（`9b2b8ce8`）
- `packages/api/settings-controller`/`packages/boot/app-boot` —— 启动期 `settings/describe` 的 `revision` 有时报 2
  （DSH 参考是 0）：describe 读到半个 reconcile 的 include 树 → 快照串行化（`eb49630d`）

**事件载体（监听器读不到真实 emit 形状）**

- `packages/{web/tool-web,client/ui-trajectory,document/tool-document,extensions/creation-recommendations,
  client/product-analytics,subagent/tool-subagent,api/remotes}` —— 7 个包共 10 个监听器用 `ctx.On` 读
  `args[0]`，而真实 emit 首参是 scope carrier：模型选择后不重查可用性、轨迹面板取不到工具返回值、resume/fork 后
  Office 工具不恢复、`context_compression` 永不产生、后注册 provider 不挂载委派工具、**远程审批/提问全断**
  → 改用 `session.OnEvent`/`agent.OnCreated`/`agent.OnDisposed`/`tools.OnResult`（新增
  `tools.OnResultWithOptions`、`subagent.OnProviderAdded/Removed`），remotes 在监听侧剥 carrier 并把结构体投影成
  DSH 请求体；证据是 10 例真 loop/真管线测试，且做了"回退修复即失败"验证（`a888e06e`）
- `packages/document/tool-document` —— 两个准入监听器同样读 `args[0]`：**真实循环里 Office 工具永不入职**
  （只有手工 `Emit` 的单测能过）→ 改 `tools.OnResult`/`session.OnEvent`（`3f9ba151`）
- 内核隔离域（`packages/core/scope`） —— Go 内核按隔离 map 严格相等过滤事件（Cordis 无此过滤），任何预设
  isolate 域内的插件收不到宿主事件 → **plan-mode 完全失效** → 新增 `BridgeOptions`（Kernel Global 注册 + 保留
  DSH carrier 判定）并接入 `core/{agent,tools}` 监听助手（`364a4d98`）

**审批 / SDK / ACP / subagent**

- `packages/sdk/server` —— `ownsAgent` 把任何 `rootOf` 失败当作"不拥有"，审批落到下一个应答者（**fail-open**；
  DSH 只对显式 `UNAUTHORIZED` 委派）→ 改为失败关闭；查不到 root 时持 `s.mu` 解引用 nil Agent → 死锁；`initialize`
  的 `approvalRequests` 校验晚于 typed decode → 按 DSH 文案；acp 桥接丢弃交付错误且不记 warn → 记 warn
  （`085b3b6d`）
- `packages/sdk/server` —— `QueryActivity.ownsInvocation` 持锁调用 → 自死锁（任何 `session/query` 命令必挂）；
  goal 卸载钩子挂在 `server ctx.effect`（provider 卸载永不触发）；卸载期 goal/activation-changed 监听 nil 解引用
  panic；shutdown 后仍可能发 `session.query.completed`（`d817c198`）
- `packages/sdk/server` —— `ObserveRuntime` 把输入包进 `endSniffer` 但 transport 用原 reader → stdin closed 永不
  记录 → 补 `Input()`/`observedInput`（`82d3f545`）
- `packages/sdk/client`、`packages/bundle/headless` —— `commandExecution` 接受 `text:null` 且不校验
  `sourceEventSeq`；observer panic 崩进程（应让 run 失败并关订阅）；畸形根事件被静默吞掉；`Harness.Start` 重试
  成功后仍返回上次错误、并发 data race；headless 等值 approval 覆盖重复写 policy；`whenIdle` 后不复检 preset
  （overlay 窗口可绕过）；缺 `agentPresets` 时不报错；`Stat` 的存储错误被误报成"会话不存在"（`590ba374`）
- `packages/subagent/subagent` —— `AssistantOutputFold.Push` 忽略 `DecodeData` 错误 → 读不出的 assistant/message
  被当成"无输出"，子代理以 `completed` 结算并把截断答案交给父（DSH 抛错并以 error 结算）→ 折叠记首个解码错误
  并停止折叠（`0dcca409`）
- `packages/subagent/subagent` —— 外部 run 的取消 controller 误挂 caller 信号（`trackStartup` 结束时 `cancel(nil)`
  使已接受外部 run 立刻被取消、caller abort 穿透已接受工作）→ 独立 controller + startup-only 监听；
  `closingTeardownFor` 吞掉 `RootOf` 的 `UNAUTHORIZED`（父级 detach/replace 后仍发布外部 run）→ 上抛并按 DSH
  降级为 warning（`0d7c89f4`）
- `packages/subagent/subagent` —— `selectWhileMaintained` 把 maintenance 内部失败一律标成
  `CONTINUATION_UNAVAILABLE`（应保留 `PERSISTENCE_UNCONFIRMED`，调用方会误重试输入）；`recordSelection` 用
  `before=seq` 推算收据位置，被同会话并发 append 挤位 → 误报（`-race -count=20` 约 1/5 复现）→ 按事件身份定位
  （`963e20f9`）
- `packages/subagent/subagent-codex` —— 同一 chunk 内致命协议错误与 early terminal 同时就绪时 `select` 随机，
  约一半概率误成 `completed` → 补 `fatalCause()` 优先级（`82d3f545`）
- `packages/acp/acp` —— `warn`/`warnFailure` 无任何调用点，包含式投递失败被静默 → 三处事件分支 +
  `TopologyChanged` 补 DSH 文案（`692467d1`）

**会话控制器 / 持久化**

- `packages/api/session-controller` —— wait 吞 `WhenIdle` 错误当 quiescence；`waitRefreshMs=1000` 被当 1µs
  （wait 微秒空转）；`observeState` yield 后不等待失效（热循环重发）；continuation 的 `Wire.View` 返回值但校验
  只收指针（任何非空 ending 发布会 panic）；`continuationState` 无 JSON tag（checkpoint 回读键名不符）；
  follow opening 基线会重复发送已覆盖的缓冲事件/assistant 帧（`setCursor`/`setOrdinalCut` 现会裁剪）（`b857928a`）
- `packages/api/session-controller` —— `session/prompt` 不校验/规范化调用方时区 → 按 DSH 在记录前规范化
  （不可用名称单独拒绝 `session/invalid-time-zone`）（`ed7bff5e`）
- `packages/session/session-persistence-sqlite` —— 读打开加入 closing writer 时未传播其批次失败 → `awaitClosing`
  返回 `closeErr`；`createFork` 等父批次不响应 cancel → `drainForFork(ctx)`（`d1a0119a`）
- `packages/session/session-persistence`（jsonl） —— `writeSyncedTemp` 写入失败时吞掉 close 错误（DSH 聚合为
  `AggregateError`）→ 按 DSH 聚合、清理失败同文案；win32 发布分支补"跳过目录 fsync"（`daed3449`）

**工具 / 文档 / 工作流 / 附件 / LLM**

- `packages/shell/{tool-bash,tool-pwsh}` —— promotion 分支改写 `request.OnExpiry` 再 `Resolve`（DSH 传副本），
  登记被拒回退前台时 `OnExpiry=none`，`timeoutMs` 形同虚设（命令跑满 30s 无 timeout 标记）→ 各 `resolve` 副本；
  `packages/shell/bash-local` 的 `Kill()` 不记录终止信号 → detail 偶发变成 `killed before exit`（约 1/5）→ 记
  `SIGTERM`（`3f9ba151`）
- `packages/workflow/workflow-ptc` —— `args` 未按 `structuredClone` 快照（调用方事后改动穿透到脚本）；结算回收
  从不 abort run controller（pending 启动/只认 signal 的子代理不释放）；收尾时 `liveAgents` 先清空再调 `endAgent`
  → 取消/worker-exit 时永不发 `workflow/agent-end`；非 JSON 子结果用了 `encoding/json` 文案 → DSH 原文
  （`5270ed63`）
- `packages/document/office-kit` —— `OpenDocument` 把调用者 options 整体替换 provider options（任一 override 都丢
  字体目录与归档限额）→ 非零/non-nil 合并（`82827a4e`，此前已记；本轮补真引擎容量组合用例）
- `packages/attachment/attachment-local` —— `probeGIF` 只在存在透明 GCE 时报 alpha，不透明 GIF 因此走 JPEG 阶梯
  （DSH 的 `gifload` 恒解成 RGBA、`hasAlpha===true`）→ 恒 true（`4eb78234`）
- `packages/llm/llm-pi-ai`（Bedrock） —— 凭据链错误多加 `Bedrock provider is not configured:` 前缀（pi-ai 直出）
  → 去掉（`06923130`）
- `packages/mcp/mcp-client` —— HTTP 响应体在请求上下文释放后才被读 → `tools/call` 偶发 `context canceled`
  → `fetchFor` 改用 `cancelOnClose`（`692467d1`）
- `packages/mcp/mcp-manager` —— `reconcileOnce` 在锁外读 `record.retired/failure`，与 `Register` 撞出既有数据
  竞争（HEAD 基线 2/3 次复现；修后 40 次连跑 0 竞态）（`08254955`）
- `apps/cli` —— stderr 导出器并发写（产品侧）；ptc 擦除器无应答时无超时 → 补有界超时；另 6 处测试侧同步点
  （`0390a68f`）

**宿主 / 插件 / 桌面 / SSH**

- `packages/boot/plugin-manager` —— `bundleFiles` 的 `DetailFailure` 未按 DSH 的 `remoteFailure` 映射（客户端收到
  裸错误而非 `plugin-manager/detail-unavailable{reason:"network"}`），`serveDetailFile` 漏 `unknown-bundle` 分支
  （`dc975013`）
- `packages/boot/app-boot` —— 组合期警告经 denial reporter 输出成 `dsh: disabling profile plugin : …`（DSH 是
  preflight 直接写 stderr）；`BarePackageName` 接受 `#alias` 与 Node 内建（`fs`），DSH 两者都拒（`50aa48a2`）
- `packages/boot/app-boot`、`packages/host/plugin-inventory` —— `ReadPluginMeta` 对子路径 specifier 也读包
  locale（DSH 要求经 exports 可见）；诊断文本用 `json.Marshal` 把 `<` 转义成 `\u003c`（DSH `JSON.stringify` 不
  转义）；launcher 从未提供 `pluginPackages` 服务（inventory 的服务分支走不到）（`34808c75`）
- `packages/api/gateway` —— `webCtx.Require(webserver)` 失败时 mux 未 `close()` 的泄漏（`83136dd7`）
- `packages/ssh/ssh` —— `AuthenticateStream` 认证成功即摘掉调用方取消（DSH 的 abort 监听留到 socket close）
  → `context.AfterFunc` + `Close` 释放（`415b3f84`）
- `apps/ssh-helper` —— worker 拒绝文案是用户唯一可见信号却不可操作 → 补 `launch.kind=node-script` 与
  "processes are contained in-process" 指引（Linux 真二进制验证 PTC=1→127、runner→127、默认 EOF→0）（`52d5a5be`）
- `apps/ssh-helper` —— `helper_entry.go` 的 `syscall.SIGUSR1` 在 Windows 未定义，阻塞 D24 交叉构建与
  `make package-cross` → 拆 `helper_signals_{unix,other}.go`（`2ece2ecd`）
- `apps/desktop-host` —— `DroppedFile` 无 json tag，实际发出 `{Path,Name}`，桥读 `path`/`name` 会全丢 → 加 tag
  并钉住契约（`04ab2448`）
- `tools/dshfrontend` —— 收集前端产物时漏掉 `package.json` 声明的 icon，插件页把连接器整条元信息渲染成
  "包元信息错误：… icon must be a regular file" → 带上清单图标并按相对路径读（`943cb38d`）
- `tools/e2e/messages-mock.mjs` —— 中断时向已断连接写帧导致假端点崩溃 → 加 error 守卫（`12f7f2a4`）
- `apps/desktop`（`update_schedule.go`、`app.go`）—— 自动更新检查没有任何关闭方式：每 10 分钟（另加启动与
  窗口获焦）向 `api.github.com` 查版本，用户无法拒绝（这是产品里唯一自动发生的对外连接）→ 新增
  `$ZEOKEEL_DESKTOP_UPDATE_CHECK_DISABLED`，**任何非空值**关掉全部自动检查（不装定时器、不挂焦点触发、
  启动不检查，只留一行 stderr 提示），"Check for Updates…" 菜单项不受影响；语义与
  `$ZEOKEEL_TELEMETRY_DISABLED` 一致（隐私审计）
- `packages/boot/app-boot`（`profile_context.go`）、`apps/cli` —— 组合层仍读 `DSH_` 命名的遥测变量
  （`DSH_TELEMETRY_OTLP_URL`、`DSH_TELEMETRY_MODE`、`DSH_PRODUCT_ANALYTICS_OTLP_URL`）：用户环境里残留的
  DSH 变量会静默改变 ZeoKeel 的上报目标，与 D15"`DSH_` 名不再被读"矛盾 → 新增 `LoaderEnvLookup`，
  把这三个名字重定向到 `ZEOKEEL_` 名（`DSH_` 名本身永不读取）；实测残留 DSH 值不再生效、`ZEOKEEL_` 值生效
  （隐私审计）
- `tools/privacy/egress-check.sh`（新增）、`docs/PRIVACY.md`（新增）—— 出站流量无回归网：在 `unshare -nm`
  的隔离命名空间里跑首屏 + 一轮对话（本地 Messages mock），`ss` 全程采样并断言"除回环外零连接、零监听"，
  自带"故意外连必须被抓到"的自检；文档给出逐条出站路径、遥测开关语义、离线运行配方（隐私审计）

### 变更

- **仓库重启与范围** —— 以 DSH v0.2.3-alpha.3 为对标、Wails 3.1.0 为壳，Go 1:1 实现宿主；旧历史备份为 git bundle
  （`b04a3eb0`）；数据目录 `~/.zeokeel`、单文件交付、沙箱与 DSH 一致（`2337978a`）
- **构建形态** —— 产品代码一律 `CGO_ENABLED=0` + `-tags purego`，`-race` 是唯一的 cgo 例外；`apps/cli` 库化
  （`Run`/`StartWeb`）后可执行入口移到 `cmd/zeokeel`（`2d902070`、`dd615910`）
- **内核** —— `zeokeel-kernel` 升到 v0.1.3，`model-selection`/`action-cards`/`time-context`/`tmux-context`/
  `working-directory`/`session-title` 的监听器按 DSH 的 prepend 注册（`b16a01a5`，另有 v0.1.2 的 `96c33637`）
- **产品决策落成机器可读状态** —— `packages/experimental/*`（78 个）与 `vendor/im`、`typert/generator`、`boot/plugin-market`、`client/web` 等共 **84 个包**写 `status: skip` 的 PARITY
  （D4/D5/D6/不外发用户内容），技能内示例模板走 `skillAssetDirs` 豁免（`d46437f8`、`8e5f36ae`）；
  plugin-market、typert/generator、`third_party/cordis`、`apps/desktop-publisher`、`apps/web` 同样标"不做"（`2b727f0a`）
- **遥测默认值** —— `product-telemetry` 端点默认为空，`session-telemetry` 把 DSH 生产收集器视为未配置
  （`a69ade4d`）；WebSocket Origin 与 DSH 一致（DSH 也不校验），作为已接受风险记入 gateway PARITY（`dd615910`）
- **盘面默认** —— ZeoKeel 默认写 zstd 会话（DSH 的 `compression=zstd`；未压缩 `.jsonl` 会让 DSH 报
  `encodingMismatch`），schema 里另有 `none` 变体做对照（`90ba2e37`）
- **文档** —— `docs/PORTING.md` 移植手册（`c0119b01`）；独立审计报告 + 交接文档 + 交接提示词（`6e11da89`）；
  内核改动提案（K-1 需内核改动、K-2 复核为仓库侧 20 行）（`838defd1`）；HANDOFF §1 状态更新（`adea8b81`）；
  PARITY 两次重生成（`4f719acb`、`9d8167a2`）；PORTING §7 重写为"产品决策 + 已接受的偏差"（表 A 按机制 25 类 /
  1534 条、表 B 277 包逐包索引），新增 `docs/PARITY-AUDIT-2026-12-03.md`（随机 20 + 重点 12 抽查、280 个
  `done` 包的机械核对），并把 PARITY 判定漏洞写成 `CONVENTIONS.md` §5.1 提案（未启用，门槛不变）（`655c8b5b`）
- **仓库卫生** —— 忽略仓库根目录构建产物（`027caa0a`）、停止跟踪 `.local/`（含本地凭据）与 `.gocache/.gomod`
  （`b16a01a5`）
- **wave 3h 的工作区** —— 中止时未完全复核的代码整体提交，逐条复核见 §2（`2e60472b`）

- **包状态推进** —— PARITY：已移植 297 → 321 → 331 → 335 → 344 → 347 → **348**，部分 51 → 27 → 17 → 13 → 6 →
  **0**，不做 96；偏差 1482 → 1537 → 1554 → 1568 → 1570 → **1585** 条（`85259de4`、`51520391`、`64c8c240`、
  `1546a39e`、`0564256f`、`5350f7e9`、`19dafab9`、`84081399`）。**"部分 0" 是终点**：348 个已移植包都没有待补
  清单，剩余差异只有 B 类环境限制与 C 类产品决定（D38）
- **评审口径变化** —— 新增 `make capaudit` 能力面对照工具（门槛面「仅 DSH 有」即失败）与 `acceptedGaps`/
  `SERVICE_WALK_EXEMPTIONS` 豁免规则（D33）；`tools/dshinv` 缺 `status` 行直接报错（`ba98548a`、`6fe7b790`、
  `bd6ed0b6`）；HANDOFF §4 的门槛清单加入 `dshinv -check`、`capaudit`、`e2e-interop`；收尾轮再定五条：门槛必须带
  **正向对照自检**（D34）、桌面代理的**编码与升级透传**（D35）、性能只报可复跑且带 CPU 时间的数字（D36）、
  运行时对照与静态审计**同源**（D37）、`partial → done` 只在 A 类为 0 时成立（D38）
- **审计结论** —— 能力审计第四版：partial 27 → 17，**D 类（真实能力缺口）清零**，余项 = A 52 / B 29 / C 26
  （`55fbe999`、`a01633b7`、`30641769`）；此后 4 包升 done（`sdk/server`、`session-persistence-sqlite`、
  `subagent-claude-code`、`subagent-dsh-sdk`），剩余 13 个 partial 的 A/B/C 重算为 30 / 24 / 17、D 仍为 0；
  随后按 D38 把只剩 B/C/非宿主行为的 7 包升 done（partial 13→6，`0564256f`），A 类补测清零后六包升 done
  （**partial 0**，`84081399`）——**B/C 每条都写了用户可见后果，一条没有删**
- **Windows 侧改判定方式** —— D24 修订为 D32：`windows-parity.yml` 在 windows-latest 上真跑 25 条
  `//go:build windows` 测试，只做验证、不产出资产（`52d5a5be`）
- **已知差异记录（不改产品）** —— 破根（bootstrap 失败）时 DSH 回 `gateway/service-unavailable`、ZeoKeel 回自己的
  错误码（controller inject 未就绪 vs pending），已记入 INTEROP.md；`subagent` 给外部 provider 的
  `request.Signal` 是启动作用域（DSH 是子代理生命周期），记为该包偏差 11（`21f5207c`、`5270ed63`）
- **修复归属改判** —— `office-kit` 的编辑器（DSH `OpenDocument`）改判 C/D4（发布的 Kit CLI 没有编辑器入口、
  范围内无消费者），容量/并发组合改在**真引擎**上补测（D39，`kitcli_real_test.go`）；`sandbox-windows-acl`
  的平台中立 runner 契约抽到 Linux 可验证（`55fbe999`）
- **生成物确定性** —— 三个生成物在**干净树**重生成（`5364a8a5`、`5350f7e9`、`19dafab9`、`e828fb26`）；
  `capaudit` 改为自动发现 DSH 源码并把豁免/无法判定排序固定（8 次重跑逐字节相同），错误放大项（`e2e-boot`
  与 `e2e-journey` 的取样口径）在本轮前已修
- **桌面可验证性** —— 白屏教训沉淀为两条门槛规则：壳的代理必须透传编码与 101（D35）、端到端门槛必须带正向
  对照自检（D34）；`make e2e-desktop` 因此成为改桌面时的必跑项（`7c938a74`、`c7ac4824`）

### 移除

- `packages/connector/{feishu,wecom,tencent-meeting}` —— 移除自造的 CLI 自动下载/随包附带路径（D7），改为只使用
  用户 PATH 与 DSH 约定 binDir 中已存在的 CLI（`b846a47d`）
- `packages/core/agent` 与客户端各处的替身实现 —— 移除 action-cards / workspace-files / file-upload / fs-sandbox /
  terminal-controller 的替身与三处 Agent 替身，改用真实服务（`a69ade4d`、`715ce83f`）
- `packages/preset/agent-preset` 的 `/tmp` 回退 —— 预设技能物化不再回落 `/tmp`（同机其他用户可预置文件），
  改为用户私有缓存、失败即报错（`dd615910`）

- `packages/subprocess/subprocess-local` —— 移除"没有 systemd 就不做 scope"的旧判定：默认 Linux spawn/terminal
  路径按 launch 判定走 `systemd-run --user --scope`，只有真没有 user manager 时才走 DSH 的 fallback（D31）
  （`5ca36e33`）
- `packages/llm/llm-pi-ai` —— 去掉"服务 Workers AI 分类器面"的自造实现：确认 DSH 从不调 `classify`，改为 golden
  记录 pi-ai 的分类器清单并断言"未服务 + 拒绝文案"（`06923130`）

- `packages/api/session-controller-verify2` —— 移除误入提交的临时 A/B 工作区脚手架副本（无任何引用）（`56c2a1f2`）

### 安全

- `packages/sandbox/*` —— 三平台沙箱落地：Linux bwrap + Landlock（隐藏子命令 `__dsh-landlock-run`）、macOS
  Seatbelt、Windows 受限令牌 + ACL（`__dsh-windows-acl-run`）；`apps/cli`/`apps/desktop` 入口先处理沙箱隐藏子命令
  （`013375ac`）
- `packages/core/session`、`packages/terminal/terminal-bash` —— 沙箱模式围栏（提交前否决点），堵住
  "降权后持久 shell 仍能写"的逃逸；有真实 bwrap 的回归用例（`dd615910`）
- `packages/shell/tool-bash` —— `sandbox_permissions` 逐调用升级走共享 `sandbox.ApproveEscalation`：严格加宽阶梯、
  fail-closed，含真实 bwrap 的"区内成功/区外被拒"用例（`270c78ea`）
- `packages/mcp/mcp-client` —— OAuth 回调校验 state/host/path/iss，redirect URI 与 `Bearer` 剥离修正（见真缺陷）
  （`b846a47d`）
- `packages/ssh/ssh` —— 远端 helper 必须上报自身摘要，与行里配置的 `helperHash` 不一致即拒绝连接；不下载、
  不内嵌上传 helper（D10）（`b16a01a5`、`61a8b284`）
- `packages/client/product-analytics`、`packages/host/product-telemetry-otel` —— 默认不外发；分析事件断言不含
  device_id/user_id/主机标识，只发 `desktop_app_launch`（`a69ade4d`、`82827a4e`）
- `apps/desktop-host` —— 桌面-宿主桥接层：凭据接收状态机、有界投递、拖放资源授权、消息协议校验；宿主端口
  未授权请求 401（`25fa9e66`）
- `packages/credentials/credentials-local` —— 凭据文件与 DSH 字节一致，写入走锁 + 原子写（`9c9eaca4`）

- `packages/sandbox/sandbox-local` —— Linux 沙箱逃逸/越权加固：真实 bwrap 0.12 + 真实 Landlock，双 rung × 双 mode
  共 164 条断言级用例，覆盖 8 类写入点（`/etc`、`/usr/local/bin`、`/root`、`/var/spool/cron`、`/sys`、`/proc/sys`、
  `$HOME`、workspace 旁）、网络、提权与 grant 边界（跨 grant 硬链接报 `EXDEV` 等 3 条与 DSH 同源的边界事实）（`da3028cb`）
- `packages/sdk/server` —— 审批归属从 **fail-open 改为 fail-closed**：`rootOf` 只对显式 `UNAUTHORIZED` 委派，
  其它失败不再把审批让给下一个应答者（`085b3b6d`）
- `apps/desktop`、`apps/desktop-host` —— 桌面私有凭据通路：壳只在内存持有 32 字节凭据并一次性投递，宿主以
  `authentication-desktop` 自证准入，**URL 不再含 token**；凭据不落盘、不进日志、退出 `Clear()`/`Stop()` 丢弃
  （e2e 在家目录与 stderr 全文搜不到凭据）（`04ab2448`）
- `apps/desktop` —— 自动更新走 HTTPS-only、强制 `SHA256SUMS`、`.part` 校验后改名、2 GiB 上限、资产名防路径
  穿越；Windows 换 exe 失败回滚（`2ece2ecd`）
- `packages/mcp/mcp-manager` —— status 监听器失败不再静默：`OnStatus` 订阅闸口逐条 recover 并聚合为
  `StatusListenerFailures`，每条成员带 `DescribeError`（与 DSH 文案一致）（`08254955`）
- `apps/desktop` —— 崩溃报告文件 0600、保留 10 份、错误段截断 256 KiB（`88454de3`）

## 版本对应

| 组件 | 版本 | 依据（仓库内单一事实来源） |
| --- | --- | --- |
| DeepSeek Harness（对标：前端产物与宿主行为） | **v0.2.3-alpha.3** | `frontend/package.json` 与 `frontend/package-lock.json` 锁定 `@deepseek-ai/dsh` = `0.2.3-alpha.3`；`tools/dshfrontend` 收集其发布产物并 `embed` |
| zeokeel-kernel（Cordis 内核） | **v0.1.3** | `go.mod` 的 `github.com/zeokeel/zeokeel-kernel v0.1.3` |
| ZeoKeel（本产品） | **0.7.1**（tag `v0.7.1`；未打 tag 的本地构建显示 `0.7.1-dev`；首个发布版本为 `v0.7.0`） | `apps/desktop/version.go` 的 `const ProductVersion = "0.7.1"` |
| 对照参照①：工具面 / Remote 矩阵的「对齐版本」 | **0.2.3-alpha.3**（`dsh[frontend-dep]`） | `frontend/node_modules/@deepseek-ai/dsh/lib/bin.js`；`make e2e-tool-matrix` / `make e2e-remote-matrix` 每次运行都打印 |
| 对照参照②：工具面「版本偏移对照」 | **0.2.2-rc.5**（`dsh[global]`） | 同上；只用来把"DSH 自身版本差异"与 ZeoKeel 的差异分开（偏移 7/7/2/1/7/6 条，不算我们的账） |
| 性能基线快照 | `master` @ **56c2a1f2**（干净工作树） | `docs/PERFORMANCE.md` 与 `docs/perf-baseline-2026-12-04.json`；`bash tools/perf/baseline.sh` 复跑 |
| 对照产物快照 | PARITY/PARITY 头部计数随 `make parity` 刷新；REMOTE-MATRIX / TOOL-MATRIX 是运行时快照（各自文件头写了被测定版本） | 见各文件开头 |
| 互通用例的对端 DSH（只读验证，不是依赖） | **0.2.2-rc.5**（`@deepseek-ai/dsh`，node v24.16.0） | `docs/INTEROP.md` §1；`make e2e-interop` 每次运行都打印 |

关于 ZeoKeel 版本的两点说明：

1. **`internal/buildinfo` 里没有 `ProductVersion`**。那个包只承载**内嵌 DSH 发布产物**的身份
   （`version` + `clientCommit`，供启动图与 release 字段使用，`-ldflags` 可覆盖）；ZeoKeel 自己的版本单一
   事实来源是 `apps/desktop/version.go` 的 `ProductVersion`，`Makefile`（`make version`）、
   `.github/workflows/release.yml` 与 `docs/RELEASE.md` §5 都从那一行派生。
2. 发版时把 `## 未发布` 改成 `## [<ProductVersion>] - <日期>`、把 `ProductVersion` 改成目标版本，并打
   `v<ProductVersion>` tag（tag 必须等于 `ProductVersion`，`release.yml` 会校验）。**0.7.0 是重启后的首个
   发布版本**：本地残留的 13 个 `v0.6.x` tag 属重启前旧历史的遗留（不在当前分支祖先链上，`git describe` 不认，
   远端也没有这些 tag）。发布渠道为 GitHub Releases（D16）；是否强制签名、AppImage/dmg/MSIX 是否补仍属
   所有者决定，见 `docs/RELEASE.md` §8。