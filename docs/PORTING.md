# 移植手册（给每一个移植 agent / 贡献者）

先读 [CONVENTIONS.md](CONVENTIONS.md)（同名目录、`PackageName`、逐文件对应、PARITY.md）。本文是在那之上的**统一做法**，所有包必须一致。

对标：DSH **v0.2.3-alpha.3**，只读源码检出在开发机的 `$DSH`（见 Makefile/任务说明）。**不要运行 DSH 的任何脚本。**

---

## 1. 一个包的标准形状

```
packages/<group>/<pkg>/
  package.go        // PackageName 常量 + init() 里 registry.Register(行名, Factory)
  index.go          // 对应 src/index.ts
  <file>.go         // 对应 src/<file>.ts（kebab-case → snake_case）
  *_test.go         // 对应 DSH 的 *.spec.ts / tests
  PARITY.md         // 第一行 `status: done|partial|skip`，随后列：文件对照、偏离、未移植项
```

- 文件头注释写明对应的 DSH 源文件路径。
- 一个 DSH 包里有多个 Loader 入口（子路径导出，如 `@deepseek-ai/dsh-tool-subagent/model-selection-settings`）时，每个入口分别 `registry.Register`。
- 纯库包（没有 `src/index.ts` 插件、只导出函数/类型）不注册，但仍要 `PackageName`。

## 2. Cordis 语义 → Go（内核：`github.com/zeokeel/zeokeel-kernel`，包名 `cordis`）

| DSH | Go |
| --- | --- |
| `ctx.foo` 服务（`declare module '@deepseek-ai/cordis' { interface Context { foo: Foo } }`） | 拥有者包导出 `const ServiceName = "foo"` 与 `var Key = cordis.NewServiceKey[*Foo](ServiceName)`；消费者 import 拥有者包取 `Key`。**服务名逐字照抄 DSH。** |
| `static inject = ['a','b']` / `inject: { a: { required } }` | 插件实现 `Inject() []string`（同名）；可选依赖按内核的 optional 语义 |
| `ctx.on/emit/serial/waterfall/bail` | `ctx.On/Emit/SerialAsync/Waterfall/...`；**事件名逐字照抄** |
| `ctx.effect(() => dispose)` | `ctx.Effect(...)`；一切副作用都归 fiber，卸载时逆序撤销 |
| Schemastery 配置 `Config: Schema<...>` | 见 §4 |
| `@Remote` / `@RemoteScope` 方法 | 见 §5 |
| Node `AbortSignal` | `context.Context` |
| `Buffer` / `Uint8Array` | `[]byte` |

已有的服务键（直接复用，不要重新定义）：`webServer`（packages/host/webserver）、`clientModules`、`connection` / `connection.authentication`（packages/client/connection）、`typert` 网关（packages/api/gateway）、`credentials`、`loader`（third_party/loader）、`profileContext`（packages/boot/app-boot）、`cmdlineArgs` / `webStartup` / `webApp`（packages/bundle/web-app）。

## 3. 允许的第三方依赖（已在 go.mod；**不要修改 go.mod/go.sum**，需要新依赖就在报告里提出）

| 依赖 | 用途 |
| --- | --- |
| 标准库 | 首选 |
| `github.com/zeokeel/zeokeel-kernel` | Cordis 内核 |
| `gopkg.in/yaml.v3` | YAML（注意 DSH 用 eemeli/yaml，写盘格式要对齐，参考 credentials-local 的做法） |
| `github.com/coder/websocket` | WebSocket |
| `github.com/klauspost/compress/zstd` | 会话文件 zstd 分帧 |
| `modernc.org/sqlite` | node:sqlite 的替代（纯 Go） |
| `golang.org/x/sys` | flock、Landlock、Windows API |
| `github.com/creack/pty` | Unix PTY（Windows 用 ConPTY 系统调用自写） |
| `golang.org/x/text` | ICU 风格排序（collate，对应 `localeCompare`）、Unicode 规范化（norm）、旧字符集解码（encoding/htmlindex） |
| `golang.org/x/net/idna` | WHATWG URL 的 IDNA |
| `golang.org/x/image` | WebP 解码、缩放（attachment-local）；WebP 编码仍不可用 |
| `github.com/zeokeel/zeokeel-rig` | **只作参考或复用与 DSH 逐字一致的部件**（如 `sandbox/osrunner` 已有 DSH 一致性测试）。DSH 的行为是标准，rig 不一致的地方以 DSH 为准 |

## 4. 配置（Schemastery）

- 配置值以 `cordis.Value`（JSON 形状的 `map[string]any`）传入 `Activate`；用 `third_party/schemastery` 的 Go 端口声明与 DSH **完全相同**的 schema，并用它做校验与默认值填充，再解码为 Go 结构体（json tag = DSH 配置键）。
- schema 会上线：设置页与插件管理通过 schema 渲染表单（`settings/describe`、config-sync），所以 schema 的 JSON 形状必须与 DSH 一致（类型、默认值、描述文案、i18n 键）。

## 5. Remote 方法（浏览器可调用的接口）

用 `packages/api/gateway` 的注册 API（见其 `remote.go` 与 PARITY.md）：

```go
gateway.Register(ctx,
    gateway.Unary("session", "list", func(inv *gateway.Invocation, a listArgs) (*ListResult, error) { ... }),
    gateway.Stream("session", "control", func(inv *gateway.Invocation, a controlArgs, yield func(ControlFrame) error) error { ... }),
)
```

- 命名空间、方法名、参数名、线上字段名（如 `agent`→`agentId`）、结果 JSON 形状、错误码与文案：**全部以 DSH 为准**。DSH 的类型定义在对应包 `src/**/*.ts` 的 `@Remote` 方法签名里；`npm` 产物里的 `lib/typert.remote-client.js`（`frontend/node_modules/@deepseek-ai/<pkg>/lib/`）含有前端实际使用的 zod schema，是**线格式的最终依据**。
- JSON 字段顺序：前端不依赖顺序，但写盘格式依赖——写盘一律按 DSH 的字段顺序。
- 用 `testdata/dsh/*.ndjson`（DSH 参考宿主录制的真实流量）做线格式断言。

## 6. 数据目录与盘面格式

- 根目录：`ZEOKEEL_HOME` → `~/.zeokeel`（`packages/util/home-paths`）。其下的目录结构、文件名、文件格式**与 DSH 的 `~/.dsh` 逐字节一致**，两边可以共用同一个目录（DSH 设 `DSH_HOME=~/.zeokeel`）。
- 任何写盘格式（JSONL、zstd 帧、YAML、JSON 存储、锁文件）都要有"DSH 写 → 我们读、我们写 → DSH 读"的测试样本：把 DSH 测试里的样本或按 DSH 代码生成的样本放进 `testdata/`。
- 文件锁与 DSH 互斥（同一路径、同一机制），两个进程可同时打开同一 home。

## 7. 产品决策与已接受的偏差（已定）

| 话题 | 决定 |
| --- | --- |
| 插件 | 只有**源码插件**：编译期装入，运行时只能启用/停用。npm 安装、插件市场的"安装/卸载"返回 DSH 的"不支持/不可用"路径；`plugin-manager` 的启停与配置编辑照常实现 |
| `extensions/cordis-host-runner`（运行时加载 JS 插件） | 不做动态加载：方法照 DSH 接口实现，库存为空、同步为空操作；`status: partial` |
| HMR（`boot/hmr`、`client/hmr`、`vendor/hmr`） | 内嵌产物与编译期插件不变化：不装文件监视、不做 ESM 模块图与替换、不发 `hmr/*` 事件（各包 PARITY 有逐条「不做 / DSH 怎么工作 / 改配置会怎样 / 是否重启 / 浏览器行为」的可审计说明）。**状态（2026-12-03 复核）**：`client/hmr`（只缺 bundle stat 轮询，产品决定）与 `third_party/hmr` 其余能力齐备 → `done`；`boot/hmr` 仍 `partial`——它缺的**不是**监视，而是 app-boot `recomposeProfile` 的接线（`Hmr.Recompose` 空 → 插件开关保存后需重启），属可做未做 |
| PTC / JS 工作流（`ptc-runtime-node`、`workflow-ptc`、`tool-registry-ptc`） | 照 DSH 实现，使用**用户机器上的 `node`**（PATH 中查找，版本要求同 DSH）运行 DSH 发布包里的运行时脚本（从 npm 产物内嵌）；找不到 Node 时走 DSH 的"运行时不可用"错误路径 |
| `llm-pi-ai`（JS 多厂商库） | Go 重写同样的配置与行为：OpenAI 兼容 / Anthropic / Google 等 provider 目录、流式、用量；可参考 rig 的 provider |
| 品牌 | 移植时文案保持 DSH 原文；品牌替换在 M6 统一做 |
| 遥测（otel、product-analytics） | 照 DSH 实现开关与配置；默认导出端点为空时不发送任何数据 |

### 7.1 移植偏差总表（快照：2026-12-03，277 个包有偏差条目，共 1534 条）

> **这是历史快照，不是当前值。**当前偏差总数与有偏差的包数以 [PARITY.md](PARITY.md) 头部为准（2026-12-04：**1570 条 / 263 个包**，`make parity` / `go run ./tools/dshinv` 生成）；本表的分组计数只有在重新跑一遍归类脚本后才会与之对齐，**不要拿本表的 1534 与 PARITY 的 1570 直接对比**（前者按 25 类机制人工归类，口径见下文）。

对标 DSH **v0.2.3-alpha.3**（commit `841f76d3`）。偏差的**原文与逐条理由**在各包 `PARITY.md` 的
`## Deviations` / `## 偏差` / `## 偏离` 一节。行内 `Deviations:` 写法现已归零（旧的
`ptc-runtime`、`ptc-runtime-node`、`skill-filesystem` 三处已改成 `## 偏差` 小节，见
[CONVENTIONS.md](CONVENTIONS.md) §5.1 第 4 条；PARITY 头部现在报"行内写法 0 条"）。本表是**汇总索引**，不替代原文；
`tools/dshinv -check` 校验“标 `done` 的包不得有未移植项”。

口径：每条偏差按**主导机制**单标签归类（一条只计一次，故表 A 各行之和 = 总条数）；分类用脚本按
关键词打标、可由各包 PARITY 原文复核；跨类别者归入其最主要的那一类。表 B 的“节选”只是该包首条
偏差的前 60 字，便于定位，不含语义。

#### 表 A：按机制归类的总表（25 类 / 1534 条）

| # | 偏差类别 | 条数 | 涉及包 | DSH 语义 | Go 做法 | 为什么只能这样 | 影响 |
| ---: | --- | ---: | ---: | --- | --- | --- | --- |
| 1 | **JS 值语义（undefined/null/Proxy/throw）** | 222 | 135 | DSH 依赖 `undefined` 与 `null` 双态、`Proxy` 的抛错访问器、`Object.freeze`、`typeof` 收窄与 `NaN` 语义 | Go 用零值/指针/`error` 返回值/类型断言/拷贝来表达同一可观察结果 | 语言层无法表达：Go 没有抛异常的属性访问，也没有 `undefined` 这一独立值 | 少数“抛异常的属性访问”用例不能逐条移植（改为同一错误的显式返回）；线格式/盘面不变 |
| 2 | **异步与取消（AbortSignal）** | 164 | 115 | `AbortSignal` 组合、Promise/微任务先后、`await` 时序 | `context.Context` + channel + 显式取消原因（`context.Cause`） | Go 没有单线程事件循环，无法保证“同一同步段”内的先后；取消是协作式的 | 需要把“同一段内”保证改成有界探针或提交点（如 `Drain` 的 100 ms 有界等待）；个别微任务先后用例记为不可移植 |
| 3 | **并发与事件循环** | 123 | 94 | 单线程驱动 + 无锁共享状态，回调可按到达顺序重入 | 每个 kick 一个 goroutine + phase mutex/关键区，事件在锁外派发 | Go 里任何 goroutine 都可调用 facade，共享状态必须加锁或走提交点 | 需要提交点否决（session append veto）、锁内重算等防御；行为等价但实现更重 |
| 4 | **字节与字符串编码** | 119 | 92 | `Buffer`/`Uint8Array` 字节序、UTF-16 码元长度（`str.length`、截断、token 估算） | `[]byte` + UTF-8 `string`；UTF-16 口径单独实现 | Go 的 `string.len` 是字节数，DSH 的是 UTF-16 码元；语义必须显式换算 | token/截断类数值按 UTF-16 计算，已用 golden 固定；不会静默差一位 |
| 5 | **流与背压** | 94 | 68 | async iterator/generator、`yield`、SSE 帧与结束错误 | channel + 回调 + 显式 close/err；流帧由 gateway 的 Stream 注册 | 语言机制不同：Go 没有 async iterator | 帧顺序、结束与错误语义逐条对齐（`make wire-audit` 拦截） |
| 6 | **JSON 与字段序** | 77 | 58 | 对象键插入序、`JSON.stringify` 的数字与转义、zod schema 的线上形状 | 有序对象（`*sf.Object`）+ `float64` + schemastery 端口；写盘按 DSH 字段序 | Go `map` 无序，`encoding/json` 的键序与转义和 JS 不同 | 写盘/线格式必须逐字节一致：走 `*Object` 与 golden，不直接 `json.Marshal` 结构体 |
| 7 | **测试可注入点（mock/seam）** | 69 | 63 | vitest 的 `vi.spyOn`/`vi.mock`/模块替换与构造替身，用来注入内部故障 | 真实依赖 + 契约接口 + 把替身下移一层（脚本化 CLI/假 adapter/真实 bwrap） | Go 没有模块级 mock 层，也没有可替换的内部方法 | 少数“注入内部实现”的用例改写或记为不可移植；被断言的可观察结果由同一层测试固定 |
| 8 | **TS 类型系统** | 53 | 48 | 结构化/名义类型、联合类型、branded 类型、`as const`、装饰器元数据 | 静态类型 + 接口 + 结构体 + 泛型 + 编译期注册表 | TypeScript 的类型层在运行期不存在，Go 的类型在编译期就固定 | 无运行期影响；类型层断言不移植 |
| 9 | **模块与加载器** | 50 | 38 | ESM 动态 `import()`、`createRequire().resolve`、Loader 异步起行与热替换 | 编译期注册表 + 同步起行；npm 产物以 `embed.FS` 内嵌 | Go 没有模块系统；插件必须是编译期链接的源码（§7 产品决策） | 启动图 entry 顺序与 DSH 不同（D26，已接受）；动态插件的接口返回“不支持” |
| 10 | **资源与生命周期** | 42 | 33 | `ctx.effect(() => dispose)` 逆序清理、dispose 的 Promise 结算、文件锁 | fiber Effect 逆序 + 显式 `Close`/`Dispose` + flock | goroutine 的清理时序不受单线程调度控制 | teardown 的静默等待必须有界（如 2 分钟上限），超时记为清理失败而不是吞掉 |
| 11 | **浏览器代码不移植** | 36 | 32 | `src/client/**`、`*.tsx`、DOM/React 渲染与本地化 | 直接使用 DSH 发布的 npm 前端产物（CONVENTIONS §3） | 移植范围不含浏览器半边，前端以原样产物为准 | 前端行为等于 DSH 自身；本仓库只提供宿主与内嵌产物 |
| 12 | **平台差异（Win/macOS/PTY）** | 36 | 25 | Node 在 POSIX/Windows 上的路径、`symlink`、PTY 语义、Seatbelt/Landlock/ACL 沙箱 | `x/sys` 系统调用 + 自写 ConPTY/Windows ACL + bwrap/Landlock/Seatbelt profile | 运行时与系统 API 不同；CI 只有 Linux runner（D24） | 三平台行为靠“真实运行 + 交叉编译/交叉 vet”覆盖；macOS/Windows 的真实执行在后续 CI 排期 |
| 13 | **架构/接口形状** | 32 | 31 | 具体类、装饰器注入、隐式 `this.ctx` 与可直接替换的内部方法 | 服务键 `Key` + 窄接口 + 显式传入 owner `cordis.Context` | Go 没有隐式接收者与装饰器，依赖必须显式 | 调用点各多一个参数，语义不变 |
| 14 | **日志与文案** | 31 | 27 | `util.inspect` 的 `%o`/`%O`、`Logger.format` 管线、日志字段形状 | 日志记录已是渲染好的 `LogRecord.Message`；字段作为结构化属性 | Go 没有 Node 的格式化器 | 日志文本形式不同（不影响产品文案）；错误信息/文案保持 DSH 原文 |
| 15 | **定时器与超时** | 26 | 24 | `setTimeout`/`setInterval` 的精确 tick、假时钟推进 | `time.Timer` + 有界等待/轮询探针 | Go 的调度粒度与 Node 不同，精确 tick 计时不可复现 | 定时类断言改为“有界等待 + 结果正确”，不按 tick 计数 |
| 16 | **Remote 与线格式** | 26 | 20 | typert 装饰器在编译期生成描述符、zod 校验、`@Remote` 方法签名 | 注册表 + 显式 `gateway.Unary/Stream` + 手写 JSON 形状 | Go 没有 TS 编译期元数据生成 | 线格式靠 golden/轨迹断言（`testdata/dsh/*.ndjson`、wire-audit 297 方法） |
| 17 | **正则/ICU/文本口径** | 18 | 15 | JS 正则的回溯与后向引用、`\s` 字符集、ICU 的时区与排序（`Intl`/`localeCompare`） | RE2 + 手写回溯替代 + 查表（`icu_time_zones.go`、`collate`、`norm`） | RE2 不支持后向引用；Go 没有 ICU 数据 | 少数正则手工改写；时区/排序用固定表，locale 相关输出以 golden 为准 |
| 18 | **键控与身份（WeakMap/ALS）** | 17 | 17 | `WeakMap`/`WeakRef` 弱持有、`AsyncLocalStorage` 隐式上下文、对象身份比较 | 指针/接口可比性做键、显式 `StateOwner`、显式传上下文 | Go 没有弱引用与隐式上下文 | 零尺寸值共享地址等边界按 Go 规则处理；持有即强引用，生命周期需显式登记 |
| 19 | **无 Node/JS 运行时** | 16 | 11 | PTC/JS 工作流在宿主内嵌 V8 中运行用户的 JS 程序 | 用用户机器上的 `node` 跑内嵌的 DSH 运行时脚本（§7 决策 + D9） | 禁 cgo、不新增依赖，Go 侧无法内嵌 JS 引擎 | 没有 node 或版本不符时走 DSH 的“运行时不可用”错误路径（`PTC_RUNTIME_UNAVAILABLE`） |
| 20 | **产品决策（品牌/遥测/插件/HMR）** | 10 | 9 | 品牌文案、遥测默认发送、插件市场、动态 Cordis 加载器、HMR 热替换 | 按 §7 决定：接口照 DSH 实现，本体不做/默认不上报 | 这是仓库所有者的产品决定，不是能力缺失 | 相关 Remote 返回“不支持/空清单”；默认不发送任何遥测 |
| 21 | **原生库缺失替代** | 7 | 6 | Sharp/libvips 图像编解码、chokidar 文件监听、electron-updater、ripgrep 检索 | 纯 Go 解码/缩放、stat 轮询 watcher、`rg` 外部二进制、更新只做检查+呈现 | 禁 cgo 且不允许新增依赖，没有等价库 | WebP 编码不可用；watcher 有最小轮询间隔；自动更新不下载、不安装 |
| 22 | **桌面壳（Electron→Wails）** | 5 | 2 | Electron/Chromium 的 `will-navigate`、`webUtils.getPathForFile`、Web Notification | Wails 3.1.0 绑定 + 前端降级（PLAN.md 决定） | 技术栈不同：Wails 的 WebView 能力由平台决定 | 部分渲染层能力由前端降级；拖放/通知/导航策略详见 `apps/desktop` PARITY |
| 23 | **内嵌与产物路径** | 5 | 5 | 从 `node_modules` 读 npm 产物、运行时路径解析 | `embed.FS` 内嵌 + 物化到 `<UserCacheDir>/zeokeel/...` | 运行时没有 Node，也没有 `node_modules` | 物化路径、版本与 sha12 摘要写进缓存目录名；并发/损坏由校验和兜底 |
| 24 | **网络与真实模型（e2e）** | 1 | 1 | 真实 DeepSeek API 的端到端旅程 | 按 D13：仅当 `DEEPSEEK_API_KEY` 存在时以 `-tags live` 运行，默认用假 adapter | 凭据不得落盘/打印/提交，CI 无 key | 默认 CI 不跑真实模型旅程；脚本化 adapter 覆盖同一旅程 |
| 25 | **其他（逐包语义细节）** | 255 | 161 | 各包零散的实现细节：字符串常量命名、manifest 键序、URL 子集解析、日志字段、状态键等的语义等价差异 | 保持同一可观察结果，形式不同；逐条见该包 PARITY.md 的偏差条目 | 这些差异来自语言/库能力的细粒度差别，无法合并成机制级规则 | 仅代码形态差异；不影响线格式与盘面格式（表 B 逐包可见） |

#### 表 B：逐包索引（277 个有偏差条目的包）

| 包 | 偏差条数 | 对应 Go 测试 | 主要类别 | 首条偏差节选 |
| --- | ---: | --- | --- | --- |
| `apps/cli` | 5 | 有测试 | 其他（逐包语义细节） | Row lookup. `Lookup` is `internal/registry`; every row is an |
| `apps/desktop` | 7 | 有测试 | 桌面壳（Electron→Wails） | 技术栈：Wails 3.1.0（WebKitGTK / WebView2 / WKWebView）而不是 Electro |
| `apps/desktop-host` | 6 | 有测试 | 其他（逐包语义细节） | 没有独立的 Desktop profile：DSH 的 Host 启动 `profiles/desktop`（Deskt |
| `packages/account/deepseek-account` | 7 | 有测试 | JSON 与字段序 | `account/getProfile` 的 `value.avatarUrl` 总是发送（没有图片时为 `null`） |
| `packages/account/deepseek-auth` | 5 | 有测试 | 架构/接口形状 | An aborted lookup returns `context.Cause(ctx)` instead of re |
| `packages/acp/acp` | 11 | 有测试 | 异步与取消（AbortSignal） | `@agentclientprotocol/sdk` → the local JSON-RPC transport. D |
| `packages/api/gateway` | 13 | 点名 | Remote 与线格式 | Unknown unary endpoints. As in DSH, an endpoint no live or w |
| `packages/api/job-controller` | 2 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | Registry `get`/`readAt`/`kill` return errors instead of thro |
| `packages/api/remote-access` | 5 | 有测试 | TS 类型系统 | The service is provided under `remoteAccess` with Go type `* |
| `packages/api/remotes` | 5 | 有测试 | Remote 与线格式 | Carrier Agent. DSH reads the scoped Agent from the waterfall |
| `packages/api/session-controller` | 15 | 有测试 | 异步与取消（AbortSignal） | typert lookup 的冷解析（已对齐）：DSH 把 `agent`/`session` lookup 与 `ag |
| `packages/api/settings-controller` | 8 | 有测试 | 异步与取消（AbortSignal） | `Forms` interface + `Internals.Forms`. DSH replaces single p |
| `packages/api/terminal-controller` | 6 | 有测试 | 字节与字符串编码 | Screen emulator. No VT emulator dependency is allowed, so `v |
| `packages/api/workspace-controller` | 4 | 有测试 | JSON 与字段序 | Streams: the feed's follower is a mutex-guarded queue; the b |
| `packages/api/workspace-files` | 8 | 有测试 | 异步与取消（AbortSignal） | Consumer seams (`seams.go`). `ctx.fs` uses dsh-fs directly:  |
| `packages/attachment/attachment` | 3 | 有测试 | TS 类型系统 | Async iterables become `io.Reader`/`io.ReadCloser`. A file s |
| `packages/attachment/attachment-local` | 11 | 有测试 | 其他（逐包语义细节） | Alpha images are encoded as lossless WebP (VP8L) — the same  |
| `packages/boot/app-boot` | 7 | 有测试 | 模块与加载器 | Bundle resolution. DSH resolves a bundle package from the in |
| `packages/boot/cmdline` | 3 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | No commander. `ParseCmdline(ctx, program)` takes a `Program` |
| `packages/boot/config-editor` | 7 | 有测试 | 字节与字符串编码 | YAML rewrite. DSH re-renders the whole parsed Document with  |
| `packages/boot/hmr` | 2 | 有测试 | 并发与事件循环 | 事务成员判定用调用方 goroutine 的 id（DSH 用 AsyncLocalStorage）；在事务内另起 go |
| `packages/boot/plugin-manager` | 12 | 有测试 | 其他（逐包语义细节） | No live recomposition. DSH's `change`/`reload` apply through |
| `packages/browser-use/browser-use` | 2 | 有测试 | 浏览器代码不移植 | `Register(ctx, name)` takes the caller's context explicitly  |
| `packages/bundle/acp-app` | 2 | 有测试 | 其他（逐包语义细节） | No commander. Same approach as `bundle/sdk-app`: the zero-op |
| `packages/bundle/base` | 2 | 有测试 | 模块与加载器 | The patch stays YAML for the host. `apps/cli`/app-boot read  |
| `packages/bundle/headless` | 7 | 有测试 | 测试可注入点（mock/seam） | No commander. The headless command is a `cmdline.Program`: i |
| `packages/bundle/sdk-app` | 3 | 有测试 | TS 类型系统 | No commander. `cmdline.Program` is the port's own interface  |
| `packages/bundle/sdk-minimal` | 2 | 有测试 | 其他（逐包语义细节） | Same as `bundle/base`: the patch stays YAML for the host (it |
| `packages/bundle/web-app` | 5 | 有测试 | 浏览器代码不移植 | 打印 URL 与打开浏览器在 apps/cli。 DSH 由本插件在 Loader settle + `auditSta |
| `packages/client/connection` | 11 | 有测试 | 异步与取消（AbortSignal） | Peer types. `PeerId`, `Principal` and `PeerScope` are typert |
| `packages/client/file-upload` | 5 | 点名 | 资源与生命周期 | The route's `gateway/internal` fallback (a non-Remote error  |
| `packages/client/hmr` | 3 | 有测试 | 其他（逐包语义细节） | No bundle watch (PORTING §7). Bundles are the embedded DSH b |
| `packages/client/locale` | 2 | 有测试 | 测试可注入点（mock/seam） | `settings` presentation. DSH `ctx.inject(['settings'], child |
| `packages/client/modules` | 10 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | Package manifests come from the embedded FS. DSH resolves ea |
| `packages/client/product-analytics` | 6 | 有测试 | 字节与字符串编码 | Unported dependencies are seams. `deepseekAccount` and `prod |
| `packages/client/remote-connection` | 10 | 有测试 | 其他（逐包语义细节） | `webApp` is read through the `AdvertisedURL` interface (`Get |
| `packages/client/shortcuts` | 5 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | Ordered documents. The preference file is a disk format; `Sh |
| `packages/client/ui-chat` | 2 | 有测试 | 测试可注入点（mock/seam） | `settings` presentation. DSH `ctx.inject(['settings'], child |
| `packages/client/ui-connector-account` | 4 | 有测试 | 异步与取消（AbortSignal） | TypeScript generics over the account view become one `Connec |
| `packages/client/ui-conversation` | 2 | 有测试 | 测试可注入点（mock/seam） | `settings` presentation. DSH `ctx.inject(['settings'], child |
| `packages/client/ui-deliverables` | 12 | 有测试 | 异步与取消（AbortSignal） | `ctx.sessionController` and `ctx.workspaceFiles` are concret |
| `packages/client/ui-plugin-manager` | 2 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | `fetch` → `net/http` with the process default transport (ins |
| `packages/client/ui-session-status` | 4 | 有测试 | 字节与字符串编码 | `remoteAccess.allows`/`follow` use the remote-access port's  |
| `packages/client/ui-settings` | 2 | 有测试 | 测试可注入点（mock/seam） | `settings` presentation. DSH `ctx.inject(['settings'], child |
| `packages/client/ui-settings-account` | 2 | 有测试 | 测试可注入点（mock/seam） | `settings` presentation. DSH `ctx.inject(['settings'], child |
| `packages/client/ui-settings-general` | 2 | 有测试 | 测试可注入点（mock/seam） | `settings` presentation. DSH `ctx.inject(['settings'], child |
| `packages/client/ui-theme` | 3 | 有测试 | 测试可注入点（mock/seam） | `settings` presentation. DSH `ctx.inject(['settings'], child |
| `packages/client/ui-trajectory` | 4 | 有测试 | JSON 与字段序 | Sequence keys are `float64` (JS numbers); call-id keys are s |
| `packages/compaction/command-compact` | 4 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | Agent → compaction capability. DSH passes the Agent itself t |
| `packages/compaction/compaction` | 6 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | `CompactionEngine` is a Go interface (DSH abstract `Service` |
| `packages/compaction/compaction-basic` | 10 | 点名 | 异步与取消（AbortSignal） | DSH's `BasicCompactionEngine` is subclassed by tests to over |
| `packages/compaction/compaction-image-offload` | 4 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | Summary cancellation. DSH's `signal?.throwIfAborted()` in th |
| `packages/compaction/compaction-tool-result-pruner` | 4 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | `ResolvedConfig` is a plain value struct; DSH's `deepFreeze( |
| `packages/computer-use/computer-use` | 2 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | `Register(ctx, name)` takes the caller's context explicitly  |
| `packages/connector/cli-account` | 9 | 有测试 | 字节与字符串编码 | No type parameters. `Account` is `any`, `Kind`/`Phase`/`Comm |
| `packages/connector/dingtalk` | 4 | 有测试 | 定时器与超时 | Release download uses `net/http` with per-source timeout fai |
| `packages/connector/feishu` | 3 | 有测试 | 测试可注入点（mock/seam） | lark-cli location and installation (HANDOFF.md §7 D7). DSH r |
| `packages/connector/linear` | 2 | 有测试 | 架构/接口形状 | Registrations take the plugin context explicitly (`Register( |
| `packages/connector/notion` | 2 | 有测试 | 架构/接口形状 | Registrations take the plugin context explicitly (`Register( |
| `packages/connector/tencent-docs` | 2 | 有测试 | 架构/接口形状 | Registrations take the plugin context explicitly (`Register( |
| `packages/connector/tencent-meeting` | 3 | 有测试 | 架构/接口形状 | tmeet location (HANDOFF.md §7 D7). DSH resolves the vendor C |
| `packages/connector/upstream-skills` | 4 | 有测试 | 其他（逐包语义细节） | Tar reading uses Go `archive/tar` + `compress/gzip` instead  |
| `packages/connector/wecom` | 3 | 有测试 | 内嵌与产物路径 | wecom-cli location (HANDOFF.md §7 D7). DSH resolves the vend |
| `packages/context/agent-instructions` | 9 | 点名 | 模块与加载器 | Home labels. `$DSH_HOME` / `~/.dsh` are `$ZEOKEEL_HOME` / `~ |
| `packages/context/file-reference` | 2 | 有测试 | 字节与字符串编码 | `activeAtToken` is exported as `ActiveAtTokenAt` (the type ` |
| `packages/context/file-reference-local` | 5 | 有测试 | 并发与事件循环 | Async → blocking. `list` is `List(signal context.Context, …) |
| `packages/context/harness-dev-context` | 2 | 有测试 | 其他（逐包语义细节） | `SourceRoot`: DSH resolves four directories above the packag |
| `packages/context/session-reference` | 5 | 有测试 | 其他（逐包语义细节） | Configured services are resolved by name and asserted to int |
| `packages/context/time-context` | 4 | 有测试 | 正则/ICU/文本口径 | The listener is prepended as in DSH (kernel v0.1.3 `EventOpt |
| `packages/context/tmux-context` | 3 | 有测试 | 测试可注入点（mock/seam） | The listener is prepended as in DSH (kernel v0.1.3 `EventOpt |
| `packages/core/agent` | 7 | 有测试 | 并发与事件循环 | Initiator scope. DSH uses AsyncLocalStorage. Go passes the i |
| `packages/core/agent-default-model` | 5 | 有测试 | 其他（逐包语义细节） | Absent `reasoningEffort` is `""` in `agent.ModelSelection` ( |
| `packages/core/agent-loop` | 16 | 有测试 | 并发与事件循环 | No `deepFreeze` of payloads (Go values are copied where DSH  |
| `packages/core/agent-tool-presentation` | 1 | 有测试 | 无 Node/JS 运行时 | `mode: 'ptc'` plugs the `@deepseek-ai/dsh-tool-registry-ptc` |
| `packages/core/scope` | 7 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | Keys. `ScopeKey = any` compared with `==` (use pointers for  |
| `packages/core/session` | 11 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | `SessionEvent.Data` is an order-preserving lossless JSON val |
| `packages/core/system-prompt` | 8 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | Registration methods take the owner `cordis.Context` explici |
| `packages/core/tool-registry-ptc` | 9 | 有测试 | 无 Node/JS 运行时 | DSH installs enumerable `description`/`parameters` getters o |
| `packages/core/tools` | 11 | 有测试 | 其他（逐包语义细节） | Arguments, canonical values and presentation meta are `json. |
| `packages/credentials/authorization` | 6 | 有测试 | 其他（逐包语义细节） | A withdrawn attempt's orphaned run keeps its goroutine until |
| `packages/credentials/credentials` | 5 | 有测试 | 其他（逐包语义细节） | Synchronous provider methods. DSH's `CredentialProvider` met |
| `packages/credentials/credentials-local` | 9 | 有测试 | 其他（逐包语义细节） | Text-surgical YAML editor instead of eemeli `Document`. Writ |
| `packages/deliverables/tool-present` | 3 | 有测试 | 并发与事件循环 | The per-execution `WeakMap` is a mutex-guarded map keyed by  |
| `packages/deliverables/workspace-changes` | 8 | 有测试 | 其他（逐包语义细节） | The per-Session promise chain is a goroutine chain (`Settled |
| `packages/document/office-kit` | 13 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | Signals are `context.Context`; methods return `(value, error |
| `packages/document/tool-document` | 6 | 有测试 | TS 类型系统 | `officeKit` is a concrete service, not an interface. DSH's t |
| `packages/extensions/cordis-host-runner` | 4 | 有测试 | 浏览器代码不移植 | `syncInspectManifest` 的清单只进目录，不路由。 DSH 把它写进 inspect registry |
| `packages/extensions/creation-recommendations` | 7 | 有测试 | 其他（逐包语义细节） | `pluginManager` and `subagents` are read through Go seams. D |
| `packages/extensions/plugin-recommendations` | 6 | 有测试 | 异步与取消（AbortSignal） | The plugin manager is read through a Go `Manager` seam. DSH  |
| `packages/extensions/tool-cordis` | 3 | 有测试 | JSON 与字段序 | `cordisInspect` is the registry ported in `packages/extensio |
| `packages/feedback/command-feedback` | 4 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | `RecordFeedback` returns the append error (DSH throws). |
| `packages/feedback/message-feedback` | 7 | 点名 | JS 值语义（undefined/null/Proxy/throw） | Results. The `ok/value / ok/error` unions are `MessageFeedba |
| `packages/fs/fs` | 3 | 有测试 | TS 类型系统 | The abstract class becomes the `FileSystem` interface plus a |
| `packages/fs/fs-local` | 8 | 有测试 | 平台差异（Win/macOS/PTY） | Watching. chokidar is replaced by `internal/fswatch` (snapsh |
| `packages/fs/fs-observation-policy` | 3 | 有测试 | TS 类型系统 | Actor narrowing. DSH reads `actor?.agent?.session` structura |
| `packages/fs/fs-patch` | 2 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | Union types become structs with a `Kind` field; `MarshalJSON |
| `packages/fs/fs-sandbox` | 3 | 点名 | 架构/接口形状 | `sandboxPolicy` is the real `sandboxpolicy.Key` (`*SandboxPo |
| `packages/fs/tool-fs` | 8 | 点名 | 其他（逐包语义细节） | `read`'s `render` ignores a failed `parseReadArgs` and falls |
| `packages/fs/tool-fs-search` | 6 | 点名 | 测试可注入点（mock/seam） | ripgrep location is `packages/util/ripgrep`'s rule: a `-rg`  |
| `packages/fs/tool-str-replace-editor` | 5 | 有测试 | 其他（逐包语义细节） | `new_str` is an `optionalString` (absent / null / string), s |
| `packages/goal/command-goal` | 3 | 有测试 | 浏览器代码不移植 | The handler reads `ctx.goals` through a small `goalDomain` i |
| `packages/goal/goal` | 5 | 有测试 | 并发与事件循环 | Concurrency. DSH mutations run synchronously on one thread.  |
| `packages/goal/goal-round-driver` | 7 | 有测试 | 并发与事件循环 | Initiator detection (the one substantive deviation). DSH dec |
| `packages/goal/tool-goal` | 5 | 有测试 | 异步与取消（AbortSignal） | `ctx.agents.currentInitiator()` (AsyncLocalStorage) is `Agen |
| `packages/guard/repeat-tool-reminder` | 4 | 有测试 | 并发与事件循环 | Chains live in a mutex-guarded `map[Agent]chain` (DSH `WeakM |
| `packages/guard/timeout-policy` | 2 | 有测试 | 异步与取消（AbortSignal） | Signals are `context.Context`; the deadline is `util/timeout |
| `packages/host/authentication-desktop` | 2 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | `Config.ReadSecret` is a Go func (`json:"-"`); `Activate` al |
| `packages/host/authentication-token` | 6 | 有测试 | 浏览器代码不移植 | Consumer-side seams. `connection.go` aliases the owning pack |
| `packages/host/directory-picker` | 1 | 有测试 | 异步与取消（AbortSignal） | The abstract Service class is the `DirectoryPicker` interfac |
| `packages/host/directory-picker-auto` | 3 | 有测试 | 模块与加载器 | The client surface packages (`@deepseek-ai/dsh-client-ui-dir |
| `packages/host/directory-picker-browse` | 3 | 有测试 | 平台差异（Win/macOS/PTY） | Name ordering (`localeCompare` with no locale) uses `golang. |
| `packages/host/directory-picker-native` | 3 | 有测试 | 并发与事件循环 | No dialog child process. DSH runs the koffi COM conversation |
| `packages/host/frontend-static` | 4 | 有测试 | 其他（逐包语义细节） | Dist is an `fs.FS`. `Plugin{FS}` serves from the given FS, d |
| `packages/host/open-in-app` | 4 | 有测试 | 正则/ICU/文本口径 | Numeric `localeCompare(…, {numeric:true})` for versioned ins |
| `packages/host/plugin-inventory` | 4 | 有测试 | 模块与加载器 | Awaiting a failed fiber is a synchronous read. DSH's `list`  |
| `packages/host/product-telemetry-otel` | 5 | 有测试 | 定时器与超时 | Transport. The OTel JS SDK is replaced by packages/telemetry |
| `packages/host/webserver` | 7 | 有测试 | 异步与取消（AbortSignal） | Peer types. `PeerID`, `Principal`, `PeerScope` and `OwnerPri |
| `packages/identity/anonymous-user-id` | 3 | 有测试 | 其他（逐包语义细节） | The home comes from `homepaths.ResolveDshHome` and so follow |
| `packages/interaction/action-cards` | 8 | 有测试 | 其他（逐包语义细节） | Kind details are validated by a Go func (`Details(raw) (type |
| `packages/interaction/commands` | 5 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | The owning context is explicit: `Register(owner, definition) |
| `packages/interaction/permission-presets` | 7 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | Preset table order. DSH orders presets by the table's JavaSc |
| `packages/interaction/tool-ask-user` | 5 | 有测试 | 定时器与超时 | `apply(ctx, config)` called directly is `Apply(ctx, Config)` |
| `packages/interaction/user-approval` | 4 | 有测试 | 其他（逐包语义细节） | `Request` returns `(ApprovalOutcome, error)`; the idle-ask p |
| `packages/interaction/user-questions` | 7 | 有测试 | TS 类型系统 | `UserQuestionError` is a `*dsherror.HarnessError` with `Name |
| `packages/jobs/jobs` | 4 | 有测试 | 字节与字符串编码 | Abstract class. `JobRegistry` is a Go interface. DSH's const |
| `packages/jobs/jobs-local` | 6 | 有测试 | 异步与取消（AbortSignal） | Accessing context. DSH's service proxy binds `this.ctx` to t |
| `packages/jobs/tool-jobs` | 7 | 点名 | 并发与事件循环 | `ctx.jobs` 绑定。DSH 的服务代理把 `this.ctx` 绑到读取者的上下文；Go 无代理， `jobs. |
| `packages/llm/deepseek-llm-api-extensions` | 8 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | Declaration-merged `DeepSeekLlmApiExtensionMap` / `DeepSeekL |
| `packages/llm/llm` | 9 | 有测试 | TS 类型系统 | Abstract `LlmAdapter` class → `LlmAdapter` interface (`Strea |
| `packages/llm/llm-deepseek` | 9 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | A 2xx response with no body (`http.NoBody`) maps to EMPTY_RE |
| `packages/llm/llm-deepseek-account` | 6 | 有测试 | 模块与加载器 | `agents` and `deepseekAccount` are read through structural i |
| `packages/llm/llm-deepseek-api-key` | 4 | 有测试 | 模块与加载器 | Package-level `HTTPClient`/`listingLoader` seams exist for t |
| `packages/llm/llm-pi-ai` | 13 | 有测试 | JSON 与字段序 | Bedrock body bytes come from a hand-written Smithy member-or |
| `packages/llm/llm-retry` | 7 | 点名 | 异步与取消（AbortSignal） | A downstream listener panic is treated like a rejection in ` |
| `packages/llm/plugin-package-inventory-deepseek` | 5 | 有测试 | 模块与加载器 | Package resolution without Node. DSH resolves a bare specifi |
| `packages/llm/token-meter` | 8 | 点名 | JS 值语义（undefined/null/Proxy/throw） | `TokenMeasurement` / `TokenMeasurementBaseline` are Go value |
| `packages/lsp/lsp` | 4 | 有测试 | 资源与生命周期 | `RegisterProvider(ctx, provider)` takes the calling fiber's  |
| `packages/lsp/lsp-stdio` | 9 | 有测试 | 并发与事件循环 | Promises → goroutines: a `future` (settle-once + `wait(signa |
| `packages/lsp/tool-lsp` | 5 | 点名 | 字节与字符串编码 | UTF-16 长度。JS 的 `.length`/`slice` 按 UTF-16 code unit 计，Go 用 ` |
| `packages/mcp/mcp-account` | 3 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | `Observe` subscribes through `ctx.On("mcp-manager/status")`  |
| `packages/mcp/mcp-client` | 10 | 有测试 | 流与背压 | OAuth 的协议细节在本地：显式授权的生命周期（`registerFlow` / `begin` / `session |
| `packages/mcp/mcp-manager` | 7 | 点名 | 异步与取消（AbortSignal） | `internal/config` 写时校验：DSH 在设置写入时用 `ctx.on('internal/config' |
| `packages/mcp/mcp-resources` | 3 | 有测试 | 其他（逐包语义细节） | 作用域层：DSH 的 `ScopedLayers`/`NamedEntries` 语义由 `packages/core/ |
| `packages/plan/plan-mode` | 5 | 有测试 | JSON 与字段序 | The projection registers before the prompt sections, so the  |
| `packages/preset/agent-preset` | 3 | 有测试 | 模块与加载器 | Tree carrier. DSH `[EntryGroup.key] = true` keeps child `!!j |
| `packages/preset/agent-preset-registry` | 10 | 点名 | 模块与加载器 | Unresolved rows (HANDOFF §7 D2). A row that never started br |
| `packages/preset/persona` | 3 | 点名 | JS 值语义（undefined/null/Proxy/throw） | `Apply(ctx, config)` returns an error instead of throwing; t |
| `packages/sandbox/sandbox` | 5 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | Errors are returned, not thrown; error classes are structs e |
| `packages/sandbox/sandbox-local` | 7 | 有测试 | 其他（逐包语义细节） | Hidden subcommands replace the shipped launcher / node runne |
| `packages/sandbox/sandbox-policy` | 6 | 有测试 | 其他（逐包语义细节） | `Resolve(SandboxPolicyRequest{Session, Mode})` returns `(pol |
| `packages/sandbox/sandbox-windows-acl` | 7 | 有测试 | 平台差异（Win/macOS/PTY） | Memory ownership. SIDs come from `windows.StringToSid`/`Crea |
| `packages/schedule/schedule` | 12 | 有测试 | 测试可注入点（mock/seam） | 时间与定时器是显式 seam（`Clock`）。DSH 的 spec 用 vitest fake timers 冻结真实 |
| `packages/schedule/tool-schedule` | 4 | 有测试 | 测试可注入点（mock/seam） | 工具注册落在 `Apply` 的 scope：DSH `apply` 里 `ctx.inject(['schedule' |
| `packages/sdk/client` | 8 | 有测试 | 并发与事件循环 | `AsyncIterable` → `Next(ctx)`. `NotificationSubscription.Nex |
| `packages/sdk/protocol` | 7 | 有测试 | 流与背压 | Node streams → `io.Reader`/`io.Writer`. `Start()` launches o |
| `packages/sdk/server` | 10 | 点名 | 异步与取消（AbortSignal） | `AsyncLocalStorage<QueryActivity>` → an explicit ownership f |
| `packages/session-query/session-log-export` | 5 | 有测试 | 异步与取消（AbortSignal） | An attachment block whose `attachment` object does not decod |
| `packages/session-query/session-query` | 12 | 有测试 | 其他（逐包语义细节） | A nil top-level filter slice counts as empty. A nil `Values` |
| `packages/session-query/session-query-sqlite` | 9 | 有测试 | 其他（逐包语义细节） | A plugin-mount failure loses the typed `SessionQueryError` c |
| `packages/session-query/tool-session-list` | 5 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | `Array.prototype.slice` → `page[T]()`：`offset` 超过长度时返回空切片（非  |
| `packages/session/session-checkpoint-policy` | 4 | 点名 | 流与背压 | `llm/stream` is a synchronous Go waterfall returning an `llm |
| `packages/session/session-format` | 16 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | Index-signature records become Go maps, which are unordered. |
| `packages/session/session-format-catalog` | 4 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | `sessionFormatCatalogOptions` is an `sf.CatalogOptions` valu |
| `packages/session/session-format-v0-to-v1` | 9 | 点名 | JS 值语义（undefined/null/Proxy/throw） | Non-throwing JSON values (replacements for two DSH-only mech |
| `packages/session/session-format-v1-to-v2` | 7 | 有测试 | 流与背压 | DSH throws; internals panic with a typed failure and every e |
| `packages/session/session-format-v2-to-v3` | 3 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | DSH throws; internals panic with a typed failure, exported f |
| `packages/session/session-format-v3-to-v4` | 9 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | + `session.RestoreSession(..., SeedDetached)`). `session/end |
| `packages/session/session-log-deepseek` | 6 | 有测试 | 字节与字符串编码 | The service and the request contribution are one Go plugin ( |
| `packages/session/session-persistence` | 7 | 有测试 | TS 类型系统 | The abstract `Service` class is a Go interface provided unde |
| `packages/session/session-persistence-jsonl` | 9 | 有测试 | 流与背压 | zstd frames are written by klauspost/compress (level SpeedDe |
| `packages/session/session-persistence-sqlite` | 6 | 有测试 | 并发与事件循环 | zstd payload bytes come from klauspost/compress (level 3, CR |
| `packages/session/session-projection` | 8 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | Generics. `ProjectionDefinition[S]` with `Register[S](owner, |
| `packages/session/session-projection-cache` | 4 | 点名 | 浏览器代码不移植 | Durable work (`sessions.flush` + table put) runs on one seri |
| `packages/session/session-stats` | 3 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | State is `*SessionStatsState` (embedding the view totals); t |
| `packages/session/session-telemetry` | 7 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | Types. `SessionTelemetryRecord` is a struct pointer; `Attrib |
| `packages/session/session-telemetry-otel` | 7 | 有测试 | 并发与事件循环 | Transport is packages/telemetry/otel's hand-written Session- |
| `packages/session/session-title` | 9 | 有测试 | 异步与取消（AbortSignal） | Methods take/return Go values: `Get` → `*SessionTitleSnapsho |
| `packages/session/session-title-first-prompt-llm` | 3 | 有测试 | 字节与字符串编码 | `EMPHASIS_WRAPPER` uses a backreference RE2 cannot express;  |
| `packages/session/session-title-llm` | 6 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | An `error` / `aborted` terminal finish is a `*FinishError{Me |
| `packages/session/session-turn-outline` | 2 | 有测试 | 字节与字符串编码 | Preview lengths count UTF-16 code units like DSH; clipping d |
| `packages/session/tool-session-control` | 4 | 有测试 | TS 类型系统 | Service seams are resolved by name and asserted to interface |
| `packages/session/working-directory` | 5 | 有测试 | 异步与取消（AbortSignal） | `Ensure`/`Set` take the cancellation first (`nil` = none) an |
| `packages/settings/settings` | 7 | 有测试 | JSON 与字段序 | Values. Configs are JSON-shaped Go values; `nil` is both `nu |
| `packages/shared-texture/shared-texture` | 4 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | The Host plugin is a no-op seam, as in DSH: a desktop shell  |
| `packages/shell/bash-local` | 5 | 有测试 | 其他（逐包语义细节） | The execution mechanics are an exported `Engine` (`ExecuteAr |
| `packages/shell/bash-sandbox` | 7 | 有测试 | 其他（逐包语义细节） | Shared core. DSH subclasses `LocalBashExecutor` and `dsh-pws |
| `packages/shell/pwsh-local` | 5 | 有测试 | 其他（逐包语义细节） | DSH duplicates bash-local's executor call-for-call; Go reuse |
| `packages/shell/pwsh-sandbox` | 3 | 有测试 | 其他（逐包语义细节） | DSH keeps a call-for-call copy of the bash-sandbox class and |
| `packages/shell/shell` | 4 | 有测试 | 异步与取消（AbortSignal） | `execute()`'s Promise and the handle's mutable fields become |
| `packages/shell/shell-env` | 5 | 点名 | 其他（逐包语义细节） | `DSH_HOME`. The managed variable keeps DSH's name `DSH_HOME` |
| `packages/shell/tool-bash` | 7 | 点名 | 其他（逐包语义细节） | Promoted detection in `presentResult`. DSH reads `result.val |
| `packages/shell/tool-bash-persistent` | 5 | 点名 | 异步与取消（AbortSignal） | Promises → blocking calls. The per-owner shell cache is a `s |
| `packages/shell/tool-pwsh` | 5 | 点名 | 其他（逐包语义细节） | Shared mechanics instead of DSH's deliberate twins. DSH ship |
| `packages/skill/skill` | 6 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | Caller context. DSH binds `this.ctx` to the caller through t |
| `packages/skill/skill-office` | 3 | 有测试 | 流与背压 | Packaged assets. DSH reads `assets/` from its npm package di |
| `packages/skill/tool-skill` | 6 | 有测试 | 字节与字符串编码 | Message sources for `skill-catalog` / `skill-invocation` rid |
| `packages/skill/tool-workspace-dependencies` | 6 | 有测试 | 字节与字符串编码 | `pythonPackages` / `pythonDistributions` are `Distributions` |
| `packages/spill/spill` | 2 | 有测试 | 异步与取消（AbortSignal） | The abstract `Service` subclass is a Go interface; `SaveText |
| `packages/spill/spill-local` | 5 | 有测试 | 其他（逐包语义细节） | `privateRoot` uses a Go `mkdtemp` that produces Node's `dsh- |
| `packages/spill/spill-policy` | 5 | 有测试 | JSON 与字段序 | `RetainableBlock` is `llm.ContentBlock` narrowed by `retaina |
| `packages/ssh/fs-ssh` | 4 | 有测试 | TS 类型系统 | `Connection` / `PolicySource` interfaces are the Go seam for |
| `packages/ssh/sandbox-ssh` | 3 | 点名 | TS 类型系统 | `Connection` interface is the Go seam for DSH's `ssh` test d |
| `packages/ssh/ssh` | 7 | 有测试 | 异步与取消（AbortSignal） | TLS 1.2 PSK-AES256-GCM-SHA384 (identity `dsh-stream`) is not |
| `packages/ssh/subprocess-ssh` | 8 | 点名 | 并发与事件循环 | `Connection` interface (`Request`, `ConnectStream`, `Dispose |
| `packages/storage/storage` | 3 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | Async methods are synchronous Go calls that return errors. |
| `packages/storage/storage-domain` | 2 | 有测试 | TS 类型系统 | The promise write queue becomes a channel-chained serial que |
| `packages/storage/storage-json` | 1 | 有测试 | 测试可注入点（mock/seam） | Write ordering and file names match DSH. Go-only test seams  |
| `packages/storage/storage-sqlite` | 3 | 有测试 | 异步与取消（AbortSignal） | The backend serializes calls with a mutex. DSH relies on its |
| `packages/subagent/subagent` | 8 | 点名 | JSON 与字段序 | `AgentOptions.subagentDepth`：DSH 用模块增强把该字段合并进 `@deepseek-ai/ |
| `packages/subagent/subagent-acp` | 4 | 有测试 | 流与背压 | `@agentclientprotocol/sdk` → `packages/sdk/protocol` 的 `Line |
| `packages/subagent/subagent-claude-code` | 6 | 有测试 | 其他（逐包语义细节） | 官方 `@anthropic-ai/claude-agent-sdk` → 包内 stream-json 客户端。DSH |
| `packages/subagent/subagent-codex` | 6 | 有测试 | 其他（逐包语义细节） | app-server 可执行文件：DSH 用 `process.execPath` + `@openai/codex`  |
| `packages/subagent/subagent-dsh-sdk` | 5 | 有测试 | 其他（逐包语义细节） | `@deepseek-ai/dsh-sdk-client` → `packages/sdk/client`：同一套 SD |
| `packages/subagent/subagent-fork-in-process` | 3 | 点名 | 其他（逐包语义细节） | 同上：provider 契约拆成可组合接口；`prepareContinuable` 的存在选择本地激活路径。 |
| `packages/subagent/subagent-spawn-in-process` | 2 | 点名 | 其他（逐包语义细节） | Go 的 provider 契约是可组合接口：`subagent.Provider`（必须有）+ `ProviderCo |
| `packages/subagent/tool-subagent` | 5 | 有测试 | JSON 与字段序 | `apply` 的两条弃用配置检查（`persona`/`toolFilter` 键存在即报错）在 Go 无对应： `C |
| `packages/subagent/tool-subagent-control` | 4 | 有测试 | TS 类型系统 | `ctx.get('agentTeams')?.isEnabled(agent)`：`packages/team/age |
| `packages/subprocess/subprocess` | 5 | 点名 | 其他（逐包语义细节） | `CollectedOutput.readFrom(offset)` is `OutputReader.ReadFrom |
| `packages/subprocess/subprocess-local` | 7 | 有测试 | 平台差异（Win/macOS/PTY） | No private Node runner. DSH launches Windows Job processes t |
| `packages/subprocess/win32-process` | 5 | 有测试 | 平台差异（Win/macOS/PTY） | FFI via koffi replaced by `x/sys/windows` syscalls; `GOOS=wi |
| `packages/team/agent-team` | 8 | 有测试 | 产品决策（品牌/遥测/插件/HMR） | Brands are identity: `TeamId = SessionId`, `TeamTaskId`/`Tea |
| `packages/team/tool-agent-team` | 6 | 有测试 | JSON 与字段序 | The `[Service.init]`-style `apply(ctx, config)` is `Plugin.A |
| `packages/telemetry/otel` | 7 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | No OTel SDK. `@opentelemetry/sdk-logs`, `otlp-exporter-base` |
| `packages/terminal/terminal` | 6 | 有测试 | 资源与生命周期 | Async → blocking. `spawn`, `kill`, `signal`, `close` and the |
| `packages/terminal/terminal-bash` | 9 | 点名 | JS 值语义（undefined/null/Proxy/throw） | Minimal query responder instead of a full emulator (D8). DSH |
| `packages/test-support/agent-loop-testkit` | 5 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | `UnsupportedInbox` / `UnsupportedModel` 用 panic 表达 DSH 的 `th |
| `packages/test-support/llm-mock-server` | 6 | 有测试 | 浏览器代码不移植 | `randomWeights` 是有序切片。 DSH 用对象并且依赖 JS 的属性插入序来保证"同一个 seed 复现同 |
| `packages/test-support/llm-replay` | 7 | 有测试 | 流与背压 | `ReplayConfig.Providers` 是 Go 结构体而不是 JSON，`ReplayModelConfig |
| `packages/test-support/loader-smoke` | 5 | 点名 | 其他（逐包语义细节） | home 变量名用 `ZEOKEEL_HOME`/`ZEOKEEL_AGENTS_HOME`（HANDOFF D15）， |
| `packages/test-support/m2-journey` | 5 | 点名 | 流与背压 | The approval ask comes from a test-support `tools/pre-execut |
| `packages/test-support/remote-mock` | 7 | 有测试 | 流与背压 | `Dispatch`/`Open` 是显式调用，不是 `mock.remote.x.y` 属性访问（见上）。 |
| `packages/test-support/session-snapshot` | 3 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | manifest 解析用 `gopkg.in/yaml.v3`（PORTING §3 允许的库），不是 `js-yaml |
| `packages/test-support/tool-testkit` | 3 | 有测试 | 测试可注入点（mock/seam） | `executeModelToolFixture` 的"批缺少结果"分支没有对应用例。 DSH 用 `vi.spyOn( |
| `packages/todo/tool-todo` | 4 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | String trimming and lengths follow JS semantics (`trimJS`, U |
| `packages/typert/loader` | 4 | 有测试 | 模块与加载器 | No dynamic import. The `./typert` export is replaced by a co |
| `packages/typert/protocol` | 6 | 有测试 | 流与背压 | No decorators. `@Remote`, `@RemoteScope`, `TypertRemoteServi |
| `packages/typert/registry` | 6 | 有测试 | Remote 与线格式 | Instance per kernel root. `Of(ctx)` returns the registry of  |
| `packages/util/atomic-write` | 6 | 有测试 | 异步与取消（AbortSignal） | `signal` → `context.Context` (first parameter); cancellation |
| `packages/util/brand` | 1 | 有测试 | 产品决策（品牌/遥测/插件/HMR） | A brand is a Go defined type (`type SessionId string`); `Bra |
| `packages/util/chunked-list` | 3 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | The empty list is `nil` (DSH `undefined`); `iterateChunkedLi |
| `packages/util/crypto` | 2 | 有测试 | 浏览器代码不移植 | `Uuid` is a string alias. The spec case "mints without the p |
| `packages/util/deque` | 1 | 有测试 | 并发与事件循环 | `PopFront` returns `(T, bool)` instead of `T / undefined`. T |
| `packages/util/error` | 2 | 有测试 | 模块与加载器 | Go package name `dsherror`. The directory-derived name `erro |
| `packages/util/file-drag` | 3 | 有测试 | 其他（逐包语义细节） | Absent `name` / `outputExtension` are `""` (identical result |
| `packages/util/home-paths` | 6 | 有测试 | 其他（逐包语义细节） | Home root (product deviation). The harness home is `$ZEOKEEL |
| `packages/util/http-proxy` | 7 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | Global dispatcher → `http.DefaultTransport`. Installing repl |
| `packages/util/launch-environment` | 3 | 有测试 | 字节与字符串编码 | `get`/`getFrom` return `(entry, ok)`; `path` absent → empty  |
| `packages/util/native-command` | 8 | 有测试 | 其他（逐包语义细节） | AbortSignal → `context.Context`, passed first: `(ctx, comman |
| `packages/util/official-bundles` | 4 | 有测试 | 日志与文案 | Names: `SCREAMING_CASE` constants become Go identifiers (`PR |
| `packages/util/output-retention` | 6 | 点名 | 字节与字符串编码 | Constructors return errors instead of throwing; messages are |
| `packages/util/package-manifest` | 4 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | `LocalizedText` (`string / { en, [locale]: string }`) is a s |
| `packages/util/plugin-detail` | 6 | 有测试 | 异步与取消（AbortSignal） | Async + AbortSignal → `context.Context`. `DetailFiles` is an |
| `packages/util/plugin-market-index` | 7 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | Input. `ParseMarketIndex(value any, indexURL)` validates a p |
| `packages/util/ripgrep` | 4 | 有测试 | 平台差异（Win/macOS/PTY） | rg location. DSH resolves, once per process: the single-file |
| `packages/util/text-search` | 5 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | API shape. `TextSearchIndex<T>` → generic `*TextSearchIndex[ |
| `packages/util/time` | 7 | 点名 | JS 值语义（undefined/null/Proxy/throw） | Epochs are `int64`. DSH takes JS numbers, so `NaN` and fract |
| `packages/util/timeout` | 4 | 有测试 | 并发与事件循环 | AbortSignal → context.Context. A signal's `reason` is `conte |
| `packages/util/values` | 10 | 有测试 | 字节与字符串编码 | UTF-16 positions. `PartialArguments` stores fragments as UTF |
| `packages/util/workspace-path` | 3 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | `undefined` arguments (`cwd`, `home`) are `""`; results that |
| `packages/web/tool-web` | 9 | 有测试 | 异步与取消（AbortSignal） | The HTML parser is `golang.org/x/net/html`, not domino. Both |
| `packages/web/web` | 5 | 有测试 | 其他（逐包语义细节） | Providers are Go interfaces (`WebSearchProvider` / `WebFetch |
| `packages/web/web-deepseek-api` | 5 | 有测试 | 其他（逐包语义细节） | Registration order: DSH's Loader applies rows as their dynam |
| `packages/web/web-fetch-http` | 6 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | Charsets. DSH decodes with Node's `TextDecoder`. `decoder.go |
| `packages/web/web-search-deepseek` | 5 | 有测试 | 异步与取消（AbortSignal） | `RecordRequest`/`resolveOptions` take a `context.Context`: t |
| `packages/workflow/tool-workflow` | 9 | 有测试 | 并发与事件循环 | `[Service.init]`-free `apply(ctx, config)` is `Plugin.Activa |
| `packages/workflow/workflow` | 4 | 有测试 | 异步与取消（AbortSignal） | Abstract class. `WorkflowEngine` is an interface; `super(ctx |
| `packages/workflow/workflow-ptc` | 12 | 有测试 | 其他（逐包语义细节） | a runtime that does not implement the capability keeps the p |
| `packages/workspace/workspace` | 10 | 有测试 | 字节与字符串编码 | Zod schemas are hand-written parsers (`ParseWorkspaceRecord` |
| `third_party/cosmokit` | 5 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | Value model. Objects are `map[string]any`, arrays `[]any`, n |
| `third_party/fetch-file` | 3 | 有测试 | 异步与取消（AbortSignal） | Returns `*http.Response` (DSH: WHATWG `Response`); `signal`  |
| `third_party/hmr` | 2 | 有测试 | 其他（逐包语义细节） | 事件名是常量而非 emit 点；监听者不会收到任何 HMR 事件。 |
| `third_party/http` | 8 | 有测试 | 字节与字符串编码 | undici is replaced by net/http: no `--expose-internals` / in |
| `third_party/include` | 5 | 有测试 | JS 值语义（undefined/null/Proxy/throw） | YAML library. DSH uses the `yaml` package (YAML 1.2 core sch |
| `third_party/loader` | 11 | 点名 | JS 值语义（undefined/null/Proxy/throw） | `!!js` evaluation is a whitelist interpreter, not `eval`. `e |
| `third_party/logger-console` | 3 | 有测试 | 其他（逐包语义细节） | Go log records arrive already rendered (`LogRecord.Message`) |
| `third_party/schemastery` | 7 | 有测试 | JSON 与字段序 | Values. Inputs are JSON-shaped Go values (see cosmokit PARIT |
| `third_party/timer` | 3 | 有测试 | 定时器与超时 | No mixins. DSH mixes `timeout/interval/throttle/debounce/set |

"对应 Go 测试"一列：**点名** = 该包偏差条目里点名了具体的 `TestXxx`（可据此直接找到断言）；
**有测试** = 包内有 Go 测试文件，但偏差条目没点名用例（测试覆盖在包级，不逐条对应）；
**无测试** = 包内没有测试文件（多为纯前端/纯适配包或由别的包覆盖）。

### 7.2 判定规则漏洞的收紧（见 CONVENTIONS.md §5.1）

审计（2026-12-03，`docs/PARITY-AUDIT-2026-12-03.md`）发现四类**机器校验看不到**的写法。到
2026-12-03 为止，其中两类已改到 `tools/dshinv` 里强制生效：

1. `## 未移植` 里的**表格行**（未启用）：`dshinv.unportedItems` 仍跳过 `|` 开头的行，表格形式的
   未移植清单不会判失败（实例：`fs/tool-fs` 曾以表格列出 6 条未移植用例）。
2. `## 未移植` 里的**散文**（未启用）：无 `-`/`1.` 前缀的段落仍不计（实例 `session/message-quotes`）。
3. PARITY.md **首行缺 `status:`（已启用）**：`goStatus` 不再退化成"进行中"并跳过 done 校验，而是
   报"缺 status"，`-check` 直接失败。当时缺行的 15 个包已逐个判定补齐（9 `done` / 6 `partial`，
   结论见审计报告 §3.7 与 CONVENTIONS §5.1）。
4. **行内 `Deviations:` 列表（已启用统计）**：偏差统计现在同时认 `## 偏差`/`## Deviations` 小节与
   行内标记；`ptc-runtime`、`ptc-runtime-node`、`skill-filesystem` 三段已改成 `## 偏差` 小节。
   本文件 §7.1 表 A/B 的人工计数与本表口径不同（前者按 25 类机制汇总），不要混用。

## 8. 测试与验收

每个包交付前必须：

```
gofmt -l <dirs>           # 无输出
go vet -tags gtk3 <pkgs>
go test -tags gtk3 -count=1 <pkgs>
go test -tags gtk3 -race -count=1 <pkgs>
```

- 移植 DSH 的 spec；没有 spec 的核心逻辑补 Go 测试。
- 有 Remote 方法的包，至少一个端到端测试走真实的 gateway（参考 `packages/api/remotes/e2e_test.go`）。
- 报告里贴测试汇总行。**不要 git commit**；协调者统一提交。
- 只改分配给你的目录。确需改别的包（缺一个导出、修一个 bug），改动要小，并在报告里逐条列出。

## 9. 报告格式（≤ 600 字）

1. 每个包：status、对应/跳过的 DSH 文件
2. 对外 Go API（服务键、导出类型、注册的 Remote 方法与行名）
3. 偏离（同步写进 PARITY.md）
4. 改动了分配范围以外的哪些文件
5. 测试汇总行
6. 发现的、需要协调者决定的问题
