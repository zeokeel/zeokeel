# ZeoKeel

ZeoKeel 是 [DeepSeek Harness](https://github.com/deepseek-ai/deepseek-harness)（下称 DSH）的桌面重建：

- **壳**：Wails 3.1.0（Go）桌面窗口，替代 DSH 的 Electron 壳；
- **前端**：直接内嵌 DSH v0.2.3-alpha.3 的**未修改**前端发布包（npm 产物，`embed.FS` 内嵌）；
- **宿主**：用 Go 按源码**逐包 1:1 移植**的 DSH 宿主——Loader 行名、服务键、事件名、Remote 方法、
  配置字段、会话事件、错误文案都照抄 DSH，线协议与**盘面格式**（会话 v4 / storage / settings /
  credentials / profile）与 DSH 字节兼容。

因此 ZeoKeel 是**单个可执行文件**：启动与日常使用不需要 Node、npm、pnpm，也不需要 DSH 的 `node_modules`
（PTC 与 LibreOffice 文档转换是例外，需要宿主机器上有 `node`，见下文「已知边界」）。
数据根是 `~/.zeokeel`（可用 `ZEOKEEL_HOME` 覆盖）；因为格式一致，`DSH_HOME=~/.zeokeel dsh web`
能直接打开 ZeoKeel 写的会话，反过来也可以。

- 想直接跑起来：看 [docs/GETTING-STARTED.md](docs/GETTING-STARTED.md)。
- 想知道每个 DSH 包移植到什么程度：看 [docs/PARITY.md](docs/PARITY.md)（生成物）与各包的 `PARITY.md`。
- 想接手开发：看 [docs/HANDOFF.md](docs/HANDOFF.md)、[docs/PORTING.md](docs/PORTING.md)、[docs/CONVENTIONS.md](docs/CONVENTIONS.md)。

## 当前状态

对标 **DSH v0.2.3-alpha.3**（commit `841f76d3`，MIT）。下表每行只取一个出处：状态类数字来自
`docs/PARITY.md`，能力面数字来自 `docs/CAPABILITY-AUDIT.md`，两份口径不同，引用时请连口径一起引用。

| 口径 | 数字 | 出处 |
| --- | --- | --- |
| DSH 包总数（`package.json`） | **444** | [docs/PARITY.md](docs/PARITY.md) |
| 其中已移植 | **398** | 同上 |
| 其中部分移植（逐条偏差写在包内 `PARITY.md`） | **3** —— `cua-macos`/`cua-windows`（B 类：真机原生 helper）、`speech-to-text-sensevoice`（C 类：原生 ONNX 推理不随单二进制发布） | 同上 |
| 其中按已定决策不做（D4 修订后只剩：`vendor/im` 与 im*、browser-use-*、computer-use-cua-driver-*、environment*、hooks*、webhook*、webworker-*、claude-code-mods、client-ui-sidechat、llm-mock、typert/generator、两个发布/生成器 app、纯前端包；其中 **31 个包**带 `status: skip` 的 `PARITY.md` 与理由） | **43** | 同上 |
| 逐包偏差条目 | 1877 条（308 个包有偏差） | 同上 |
| **能力面门槛：已配对包中「仅 DSH 有」的能力** | **0（缺口 0）** | [docs/CAPABILITY-AUDIT.md](docs/CAPABILITY-AUDIT.md) |
| 能力面已配对包 / 未实现包（单列，不进门槛） | 348 / 96（96 里 **40 个是上面的「不做」包**，另 **56 个是纯浏览器半边的包**） | 同上 |
| 静态无法判定的能力项（逐条写了原因） | 160 条（占 0.74%） | 同上 |
| Remote 端点数（与线协议审计同源） | 297 | 同上 |
| Remote 方法**运行时**对照（两边都有 288 个） | 一致 275 / 仅状态码 0 / 不一致 **0** / 两侧同样无应答 6 / 已解释 7 | [docs/REMOTE-MATRIX.md](docs/REMOTE-MATRIX.md) |
| 工具面**运行时**对照（6 种模式） | 工具数 33 / 34 / 2 / 1 / 38 / 37，名称与顺序、description、input_schema 逐字节一致 | [docs/TOOL-MATRIX.md](docs/TOOL-MATRIX.md) |

口径说明：`PARITY.md` 是**逐包状态台账**（`make parity` 生成，"有 Go 目录、状态 done/partial"）；
`CAPABILITY-AUDIT.md` 是**能力面门槛**（`make capaudit` 生成）——它按**能力项**统计，只把能静态抽到能力项的包
算作「已配对」，所以它的 348 与 PARITY 的 398 不是同一个数，**不是矛盾**。**能力面缺口 0** 的含义是：
门槛面（`entry` / `service` / `event` / `remote` / `tool` / `config` / `command` / `skill`）上，没有一个已配对包
存在「DSH 有、Go 没有」的能力项；`export` 面按口径不进门槛（Go 命名惯例不同）、`internal/*` 事件单列。

`REMOTE-MATRIX` / `TOOL-MATRIX` 是**运行时**证据（真宿主、真调用、真请求体），与静态审计互补。

其余对齐证据：

- **线协议**：`make wire-audit` 从 DSH 发布产物的 Typert 描述符读参数与结果形状，与 Go 的网关注册逐项配对
  （DSH 侧 297 个方法，Go 注册 288 个，已配对 288 个；仅剩 9 个属 D5 的动态 Cordis 运行器面），**门槛拦截 0、提示项 2**
  （[docs/WIRE-AUDIT.md](docs/WIRE-AUDIT.md)）。
- **首屏**：`make e2e-boot` 把空 home 的首屏响应体逐字段与 DSH 参考轨迹
  （`testdata/dsh/boot-empty-home.ndjson`）比对，差异即非零退出。
- **能力面端到端**：`make e2e-capabilities` 用真实 web profile + 令牌直呼 `/api`，把会话、模型、工具、
  子代理、作业、计划待办、定时、团队、工作流、MCP、文档附件、插件、交付十三组能力真跑一遍。
- **DSH 反向读回**：`tools/e2e/dsh-reads-zeokeel-session.sh` 用**已发布的 DSH** 以
  `DSH_HOME=<同一个 home>` 启动，读回 ZeoKeel 写的会话（列表、审批对、bash 调用、`turn/end` 回放）；
  `make e2e-interop` 把双向互通跑成门槛（3/3，[docs/INTEROP.md](docs/INTEROP.md)）。
- **桌面壳**：`make e2e-desktop` 在 Xvfb 里真跑壳，断言首屏 DOM（1355 元素 / 81 大块）、WebKit console 无异常、
  `/api/remote.mux` 拿到字面 101 且双向过字节；每次先跑"正确源 PASS、缺陷源必须四条全中"的正向对照自检。
- **隐私**：`make privacy` 在隔离网络命名空间里跑首屏 + 一轮对话，断言除回环外零连接、零监听
  （[docs/PRIVACY.md](docs/PRIVACY.md)）。
- **性能**：`bash tools/perf/baseline.sh` 一把跑出冷启动 / 首屏 / 内存 / 会话读写 / 单轮 / 构建产物，
  并与已发布 DSH 同项对照（[docs/PERFORMANCE.md](docs/PERFORMANCE.md)）。

### 已知边界

444 个包里剩下的差异只有两类，**都不是能力缺口**；逐条带"用户可见后果"记在
[docs/PARTIAL-CAPABILITY-AUDIT.md](docs/PARTIAL-CAPABILITY-AUDIT.md) 与各包 `PARITY.md`。分类口径：
**B 类 = 环境限制**（能力在支持环境下存在，只是本机/本 CI 拿不到证据）；**C 类 = 产品决定**（有意移出范围，
或 DSH 自己也没有）。

**B 类：环境限制**

- **Windows 真机**：`.github/workflows/windows-parity.yml` 已在 windows-latest 真跑 25 条
  `//go:build windows` 测试（ACL 授权形状、Job/ConPTY、CRT 描述符、pwsh 的 argv/编码/退出码、helper SEA 语义），
  但**首次真机绿尚未记录**；`sandbox-windows-acl` 的 Win32 侧（受限令牌、DACL/标签、`LockFileEx`）只有真机可证。
- **macOS 真机**：目前只有交叉 vet + Seatbelt profile 逐字符比对；`sandbox-exec` 真跑与真机安装待安排。
- **真实凭据 / 外部 CLI**：三个 subagent 适配器的 `real-product` / `nested-delegation` e2e 需真实产品与凭据
  （`ZEOKEEL_REAL_CODEX=1` 等门控已就位，缺能力时显式 skip 而不是假过）。
- **桌面会话手工项**：WebKitGTK 的通知权限回调是否真弹、带 StatusNotifier 宿主上的托盘图标与菜单，需在有桌面
  会话的机器上人工确认（`ProbeTray` 降级与 `diagnostics/tray.json` 已就位）。
- **PTC 与 JS 工作流用你机器上的 `node`**：版本要求同 DSH（`^24.22.3 || >=26.13.1`），不随包附带；
  找不到或不满足时走 DSH 的「运行时不可用」错误路径（`PTC_RUNTIME_UNAVAILABLE`），属环境而非移植缺口（D9）。
- **LibreOffice 文档转换需要部署方提供 Kit**：用 `ZEOKEEL_OFFICE_KIT` 指向 Kit 的可执行文件、包根或入口脚本
  （需要 `node` 在 PATH 上）；未设置时文档工具报 DSH 原文的「未安装 Kit」错误。

**C 类：产品决定（有意不做，每条都有书面理由与用户可见后果）**

- **插件只有源码插件**：编译期链接（`apps/cli/plugins.go` 的空导入 + `internal/registry`），运行时只能
  启用/停用/改配置；npm 安装与插件市场返回 DSH 的「不支持」路径（D6）。
- **HMR 不换装模块、没有文件 watcher**：改 profile 文件仍需重启；插件开关经 `hmr` 行**保存即生效**（D5/§0.3）。
- **动态 Cordis 运行器不做**（D5）：`cordis-host-runner` 只实现 Remote 面；`experimental/*`、`vendor/im`、
  typert/generator、纯前端包的 43 个「不做」包按 D4 逐包写理由（其中 31 个带 `status: skip` 的 `PARITY.md`）；DSH 0.2.3 随附的 **20 个可选 bundle 及其全部依赖已移植**（D4 修订）。
- **自动更新只接 GitHub Releases**（D16）：不发 deb 仓库、无多渠道；检查可整体关闭
  （`ZEOKEEL_DESKTOP_UPDATE_CHECK_DISABLED` 任何非空值）。
- **默认不发遥测**：端点为空即不发送任何数据；`ZEOKEEL_TELEMETRY_DISABLED` 语义与 DSH 逐行一致
  （[docs/PRIVACY.md](docs/PRIVACY.md)）。
- **SenseVoice 本地转写不随包发布**：`speech-to-text-sensevoice` 的宿主侧（注册、准备/下载/校验、队列、超时、
  取消、worker 协议）全部移植，但识别子进程加载 `sherpa-onnx-node` 原生 ONNX（零 cgo 单二进制不成立）；
  本地转写不可用时报 DSH 原文错误并回落 `deepseek-asr`（用户可见后果写在该包 PARITY）。
- **浏览器半边不移植**：`src/client/**`、`*.tsx` 直接用 DSH 发布产物
  （[docs/CONVENTIONS.md](docs/CONVENTIONS.md) §3）。

**流程边界**

- 发布产物在 Linux 上零 cgo 构建（D24）；三平台安装包的**干净环境验收**尚未跑（要所有者安排机器）。
- `make e2e-interop` 需要已发布的 DSH npm 包 + node，目前手动跑，未进 CI。
- 根目录 `LICENSE` 待所有者确认署名行后补（现在由 `packaging/deb/copyright` 承载）。

## 构建与运行

前置：Go 1.27（见 `go.mod`）；`make`；`git`。**首次构建必须先收集前端**（前端产物不入库）：

```bash
make frontend        # 从 npm 安装锁定的 DSH 发布产物并收集进 frontend/dist（需要 Node + npm + 能访问 npm registry）
make build           # bin/zeokeel：CGO_ENABLED=0 + -tags purego，产品代码零 cgo
./bin/zeokeel web    # 浏览器版；启动后打印带一次性令牌的登录 URL
```

常用变体：

```bash
./bin/zeokeel web --no-open                 # 不自动开浏览器（服务器/无桌面会话时用）
./bin/zeokeel web --host 127.0.0.1 --port 3080
make test                                   # go test ./...（TAGS 默认 gtk3；无 GUI 工具链用 make TAGS=purego test）
make build-desktop                          # bin/zeokeel-desktop：Wails 桌面壳（唯一需要 cgo 的目标）
./bin/zeokeel-desktop
```

桌面构建需要 GUI 工具链：`pkg-config gtk+-3.0` 与 `webkit2gtk-4.1`
（Debian/Ubuntu：`apt-get install -y libgtk-3-dev libwebkit2gtk-4.1-dev`）。装了 GTK4 + WebKitGTK 6.0
的机器用 `make TAGS= build-desktop`。打包（tar.gz / deb / macOS / Windows 交叉编译）见
[docs/RELEASE.md](docs/RELEASE.md)。

## 如何验证

`make help` 列出全部目标与一行说明（说明就写在 `Makefile` 里，和实际目标永远同一份来源）。
日常分两档：提交前 `make verify`（秒级），发版/大改 `make verify-full`（分钟级）。

| 命令 | 校验什么 | 前置 | 本机 4 核耗时 |
| --- | --- | --- | --- |
| `make verify` | **提交前门禁**：`gofmt` + `go vet -tags purego` + `parity` + `wire-audit` + `capaudit`（全只读、幂等，不写代码） | `make frontend` 装好的 `frontend/node_modules`；`parity`/`capaudit` 需要 DSH 源码 | 实测 **50–80 秒**（4 核、缓存热；冷缓存 2–3 分钟） |
| `make verify-full` | `verify` 的全部，再加 `vet-gtk3`（桌面壳口径）、`cross-vet`（darwin/windows）、全量 `test`、`race-hot`（热点包 `-race`） | 上面全部 + GTK3/WebKitGTK 开发包 + cgo（`-race`/`gtk3` 只在测试期开 cgo） | 实测合计 **10–15 分钟**（冷缓存） |
| `make gofmt` | 只查格式：`gofmt -l apps cmd internal packages third_party tools`（与 CI 同一份目录清单） | 无 | 约 5–15 秒 |
| `make test` | 单元与契约测试（`go test -tags gtk3 ./...`） | GTK3/WebKitGTK 开发包；没装 GUI 工具链用 `make TAGS=purego test` | 约 5 分钟（purego） |
| `make race-hot` | 热点包竞态检测（api/core/session/terminal/sandbox/subprocess/shell/fs + `apps/cli`，与 CI 的 race job 同口径） | cgo（TSAN 插桩，仅测试期） | 数分钟 |
| `make race` | 全树 `go test -race`（最慢的一档，发版前或动过并发代码时用） | cgo（TSAN 插桩，仅测试期） | 数十分钟 |
| `make vet` | `gofmt` 检查 + `go vet` | 同 `test`（`TAGS` 默认 `gtk3`，可 `make TAGS=purego vet`） | 约 15–45 秒 |
| `make parity` | 重新生成 [docs/PARITY.md](docs/PARITY.md)（逐包状态与偏差） | DSH 源码（自动发现，`DSH=<dir>` 可显式指定；不给则只读现有清单） | 约 5 秒 |
| `make parity-check` | PARITY 一致性门槛（D22：标 done 却列未移植项即失败） | 无 | 约 1 秒 |
| `make docs-targets` | 文档与目标一致性：README/docs 里写的每个 `make <目标>` 都真实存在，且每个目标都有 `make help` 说明 | 无 | <1 秒 |
| `make wire-audit` | Remote 线协议：DSH Typert 描述符 vs Go 网关注册（拦截项即失败） | `make frontend` | 约 3–10 秒 |
| `make capaudit` | 能力面门槛：`entry`/`service`/`event`/`remote`/`tool`/`config`/`command`/`skill`（门槛面出现「仅 DSH 有」即非零退出） | DSH 源码（**自动发现**，`-dsh` 可显式指定）；Remote 面需要 `frontend/node_modules` | 约 5–15 秒 |
| `make privacy` | 出站流量审计：隔离网络命名空间里跑首屏 + 一轮对话，断言只连回环（[docs/PRIVACY.md](docs/PRIVACY.md)） | `unshare`/`ip`/`ss`/`curl`/`python3` | 约 20 秒 |
| `make cross-vet` | 在 Linux 上对 darwin/windows 做 `go vet`（零 cgo） | 无 | 实测 1 分 50 秒（冷缓存） |
| `make windows-parity` | Windows 本地半边：`GOOS=windows` 交叉 `vet` + 交叉编译（真机行为测试在 CI 的 `windows-parity.yml`） | 无 | 约 15–45 秒 |
| `make e2e-boot` | 空 home 首屏响应体逐字段对齐 DSH 参考轨迹 | `python3` | 约 30 秒 |
| `make e2e-journey` | 两段真实浏览器旅程（首屏 + 一轮真实对话，模型往返由进程内假端点承担） | Node + playwright | 数分钟 |
| `make e2e-capabilities` | 十三组能力端到端冒烟（真实 web profile + 令牌直呼 `/api`） | Node + playwright | 数分钟 |
| `make e2e-interop` | 与已发布 DSH 的双向互通（会话读回、zstd/明文两种编码、两条拒绝文案） | Node + 已发布 DSH 包（缺时打印 skipped 并 exit 0） | 约 15–45 秒 |
| `make e2e-remote-matrix` | Remote 方法运行时对照：`WIRE-AUDIT` 里两边都有的全部方法在两个真宿主上各调一次，比 `{ok, code, body-shape}`（报告 [docs/REMOTE-MATRIX.md](docs/REMOTE-MATRIX.md) 是生成物） | Node + `frontend/node_modules` + 已发布 DSH 包 | 数分钟 |
| `make e2e-tool-matrix` | 工具面运行时对照：两侧各起真实 web profile，截下模型请求体里的 `tools` 数组逐字段比对（报告 [docs/TOOL-MATRIX.md](docs/TOOL-MATRIX.md) 是生成物） | Node + 已发布 DSH 包 | 数分钟 |
| `make e2e-desktop` | 桌面壳首屏冒烟门槛：Xvfb 里真跑 `bin/zeokeel-desktop`，断言首屏 DOM（`elements>500`、`bigBoxes>10`）、WebKit console 无异常、`/api/remote.mux` 拿到 101 且双向过字节、窗口截图非空白；先跑自检（正确/缺陷对照源必须一绿一红），证据落 `.local/desktop-probe/`（[docs/DESKTOP.md](docs/DESKTOP.md) §8） | `xvfb-run` + GTK3/WebKitGTK 开发包 + `gcc` + `python3`（缺时打印 skipped 并 exit 0） | 约 1–2 分钟 |
| `bash tools/perf/baseline.sh` | 性能基线：冷启动 / 首屏 / 内存 / 会话读写与搜索 / 单轮 / 构建产物，附已发布 DSH 同项对照（[docs/PERFORMANCE.md](docs/PERFORMANCE.md)；**不是 make 目标**） | Go 构建 + `python3`；DSH 对照需要 `node` 与 `frontend/node_modules`（`--skip-dsh` 可跳过） | 数分钟 |

`make verify` / `make verify-full` 里每一步都能单独跑（上表逐个列了）；playwright 的默认位置见
`Makefile` 里 `e2e-journey` 的注释，可用 `PLAYWRIGHT` / `PLAYWRIGHT_BROWSERS_PATH` 覆盖。

## 目录结构

```
apps/           入口与宿主应用：cli（zeokeel web）、desktop（Wails 壳）、desktop-host、
                desktop-publisher、plugin-market-generator、ssh-helper、web（仅 PARITY）
cmd/zeokeel/    浏览器/服务器版二进制入口（薄包装，转发给 apps/cli）；桌面壳在 apps/desktop，
                SSH helper 在 apps/ssh-helper
packages/       与 DSH 同路径的移植包（packages/<group>/<name> ↔ @deepseek-ai/dsh-<name>），
                每个包都有 PARITY.md 记录与 DSH 的偏差
third_party/    DSH vendor 包的移植（loader、schemastery、include、group、timer、http、hmr 等）
internal/       只放 DSH 没有的东西：编译期注册表、Go 专属胶水
frontend/       前端收集：package.json 锁定 DSH 版本，dist/ 由 tools/dshfrontend 生成（不入库）
tools/          开发工具：dshfrontend（收集前端）、dshinv（生成 PARITY）、wireaudit、capaudit、
                dshgolden（DSH golden 生成）、dshrecord/e2e（轨迹、端到端与远程/工具对照矩阵）、
                desktop-probe（WebKitGTK 探针与桌面冒烟）、perf（性能基线）、privacy（出站审计）、
                icons、ready.py
testdata/       DSH 参考轨迹与盘面样本（如 dsh/boot-empty-home.ndjson）
packaging/      发布打包模板（desktop 入口、install.sh、man page、deb control/copyright）
build/          构建中间物（生成的图标集；不入库）
dist/           打包产物（tar.gz / deb / 交叉编译目录；不入库）
logo/           品牌素材源（图标从 svg 现渲染）
docs/           设计、移植、审计与发布文档
```

## 与 DSH 的关系

- **版本锁定**：DSH v0.2.3-alpha.3（commit `841f76d3`）。升级 DSH = 一次显式的迁移工程，不是跟版本漂移。
- **目录与命名**：一个 DSH 包 = 一个同名 Go 包；`vendor/<X>` → `third_party/<X>`；前端 `src/client/**` 不移植。
- **宿主语义**：Cordis 内核用 Go 实现（`github.com/zeokeel/zeokeel-kernel`，不在本仓库）；Loader 读 DSH 原样的
  `cordis.patch.yml`，按 `name` 在编译期注册表里找实现。
- **数据**：`~/.zeokeel`（`ZEOKEEL_HOME` 覆盖），目录结构与文件格式与 DSH 的 `~/.dsh` 逐字节一致；
  文件锁与 DSH 互斥，两个进程可同时打开同一 home（[docs/PORTING.md](docs/PORTING.md) §6）。
- **偏差**：每条都写进对应包的 `PARITY.md`（为什么偏离、影响什么），按机制归类的总表在
  [docs/PORTING.md](docs/PORTING.md) §7.1；已修掉的**真缺陷**在 [CHANGELOG.md](CHANGELOG.md) 的「修复」里
  单列「修复前行为 → 修复后行为」。

## 文档

| 文档 | 内容 |
| --- | --- |
| [docs/GETTING-STARTED.md](docs/GETTING-STARTED.md) | 从零到跑起来：依赖、构建、首次启动、配置模型 key、常见问题 |
| [docs/HANDOFF.md](docs/HANDOFF.md) | 交接文档与执行计划：当前状态、决策表（D1–D39）、待办（只剩所有者决定与环境限制） |
| [docs/PORTING.md](docs/PORTING.md) | 移植手册：1:1 规则、语言差异、偏差总表 |
| [docs/CONVENTIONS.md](docs/CONVENTIONS.md) | 工程约定：路径映射、模块身份、前端来源 |
| [docs/PARITY.md](docs/PARITY.md) | 逐包对照报告：444 包的状态台账与逐包偏差（`make parity` 生成，勿手改） |
| [docs/CAPABILITY-AUDIT.md](docs/CAPABILITY-AUDIT.md) | 能力面对照与门槛（`make capaudit` 生成，勿手改） |
| [docs/WIRE-AUDIT.md](docs/WIRE-AUDIT.md) | 线协议审计（`make wire-audit` 生成，勿手改） |
| [docs/REMOTE-MATRIX.md](docs/REMOTE-MATRIX.md) | Remote 方法**运行时**对照矩阵（`make e2e-remote-matrix` 生成，勿手改） |
| [docs/TOOL-MATRIX.md](docs/TOOL-MATRIX.md) | 工具清单与 schema 的**运行时**对照（`make e2e-tool-matrix` 生成，勿手改） |
| [docs/PARTIAL-CAPABILITY-AUDIT.md](docs/PARTIAL-CAPABILITY-AUDIT.md) | 缺口分类口径与逐条明细（A 纯测试缺口 / B 环境限制 / C 产品决定 / D 真实缺口），每条写用户可见后果 |
| [docs/RELEASE.md](docs/RELEASE.md) | 打包与发布流程、产物命名、签名与回滚 |
| [docs/DESKTOP.md](docs/DESKTOP.md) | 桌面壳（Wails + WebKitGTK）的窗口渲染：白屏根因、取证工具、WebKitGTK 版本要求 |
| [docs/RELEASE-READINESS.md](docs/RELEASE-READINESS.md) | 发布就绪检查快照（每项命令与结果） |
| [docs/AUDIT-2026-12-03.md](docs/AUDIT-2026-12-03.md) | 代码审计：沙箱、并发、测试可信度 |
| [docs/PRIVACY.md](docs/PRIVACY.md) | 隐私与出站流量：逐条出站路径、遥测开关、离线运行配方、`tools/privacy/egress-check.sh` |
| [docs/KERNEL-REQUESTS.md](docs/KERNEL-REQUESTS.md) | 需要内核（zeokeel-kernel）配合的改动请求 |
| [docs/CARRIER-AUDIT.md](docs/CARRIER-AUDIT.md) | 「载体」包（内核 / agent 引擎）的能力审计 |
| [docs/RACE-SWEEP.md](docs/RACE-SWEEP.md)、[RACE-SWEEP-2](docs/RACE-SWEEP-2.md)、[RACE-SWEEP-3](docs/RACE-SWEEP-3.md) | 三轮 `-race` 抽检记录（19 + 279 + 60 包） |
| [docs/REGRESSION-2026-12-03-a.md](docs/REGRESSION-2026-12-03-a.md)、[…-b.md](docs/REGRESSION-2026-12-03-b.md) | 全仓回归报告（前半 148 包 / 后半 166 包） |
| [docs/INTEROP.md](docs/INTEROP.md) | 与已发布 DSH 的双向互通终验（`make e2e-interop`） |
| [docs/PERFORMANCE.md](docs/PERFORMANCE.md) | 性能基线：可复跑的数字、环境、与 DSH 的同项对照 |
| [CHANGELOG.md](CHANGELOG.md) | 人工变更台账：按波次归并提交，真缺陷单列 |
| [PLAN.md](PLAN.md) | 总体设计（形态、架构、已定与不做） |

## 许可与贡献

- ZeoKeel 自身代码以 **MIT** 发布；许可证正文与署名行目前由 `packaging/deb/copyright` 承载，
  仓库根目录的 `LICENSE` 待所有者确认署名行后补上（见 [docs/RELEASE.md](docs/RELEASE.md) §8「已知缺口与待决问题」）。
- 内嵌的前端产物是 **DSH v0.2.3-alpha.3 的未修改发布包（MIT）**，其版权归 DeepSeek；
  分发时随包附带上游 MIT 声明，ZeoKeel 不对这些资产重新授权。
- 品牌替换只作用于外壳资源、品牌覆盖层与文案覆盖，不改各包源码（[PLAN.md](PLAN.md) §0）。
- 贡献说明：本仓库目前由维护者内部按「波次」推进（每波一批包 + 对应测试 + `PARITY.md` 更新），
  外部贡献流程（issue / PR 模板、CLA、review 规则）尚未定稿——本节为占位，定稿后在此补充。