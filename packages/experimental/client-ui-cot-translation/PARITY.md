status: done

# PARITY — packages/experimental/client-ui-cot-translation

DSH: `packages/experimental/client-ui-cot-translation`
（`@deepseek-ai/dsh-experimental-client-ui-cot-translation` v0.2.3-alpha.3）。只移植**宿主半边**：
`src/client/**`（React `.tsx`、`Translation.module.css`、`mount.ts`、浏览器 locales/preferences-form/
translation.ts）不移植——前端原样来自已发布 npm 产物。

Loader 行名：`@deepseek-ai/dsh-experimental-client-ui-cot-translation` → `&Plugin{}`（插件名
`cotTranslation`；本包不是 bundle，该行由 `cot-translation-bundle` 的 patch 以 `id: cot-translation`、
`config: { provider: bing, targetLanguage: auto }` 插入；
inject `translator`、`typert`、`sessionController`——与 DSH 的 `static inject` 同名同序；`typert` 是
Remote 方法注册的 Typert 注册表服务，缺它时该行保持未加载，与 DSH 一致）。

功能：把展开的推理（CoT）做机器翻译展示，同时**不覆盖 Session 原文**——翻译结果由
`translator` 服务按 (Session, 片段, 语言, provider, recipe) 落盘复用，本包只做偏好裁决与 Remote 面。
Remote：`cotTranslation/limits`（不发文本地读偏好、可用 provider、单请求 UTF-16 上限）、
`cotTranslation/translate`（按已接受偏好翻译一个片段；未缓存且失活的 Session 先走一次普通 GUI
Session 激活再重试一次）；任何失败都折叠成 `cotTranslation/failed`（不含原文与上游响应）。

## 文件对照

| DSH 文件 | Go 文件 |
| --- | --- |
| `src/index.ts` | `index.go`（`CotTranslationController` 服务、`Config`/`ConfigSchema`、`Limits`/`Translate`、偏好裁决、失活 Session 的一次激活重试、`cotTranslation/*` Remote 注册、settings 呈现） |
| `src/preferences.ts` | `preferences.go`（`LANGUAGE_PREFERENCE_PATTERN`、`PROVIDER_PREFERENCES`） |
| `src/types.ts` | `types.go`（`CotTranslationPreferences`、`CotTranslationSnapshot`、`cotTranslation/failed` 错误码、`cotTranslation/translate` 的 `request` 严格线编解码 `RemoteRequest`） |
| `package.json` | `package.go`（`PackageName` + `registry.Register`） |
| `src/client/**`（8 个文件，含 `*.tsx`、`.css`） | **不移植**：浏览器代码，来自已发布前端产物 |

## Go API（给使用者）

- 服务键：`cotTranslation.Key`（`*CotTranslationController`），`ServiceName = "cotTranslation"`。
- `NewController(Config, translatorOf func() (Translator, bool), agentsOf func() (AgentResolver, bool),
  warn func(string)) *CotTranslationController`（依赖以闭包传入，见「偏差」）。
- 方法：`Limits(signal context.Context) (CotTranslationSnapshot, error)`、
  `Translate(request translator.TranslationRequest, signal context.Context) (string, error)`。
- 接口：`Translator`（`MaxTextChars`/`AvailableProviders`/`Resolve`/`Translate`）、
  `AgentResolver`（`ResolveAgent`）。
- 类型/常量：`Config`（两个 `*cosmokit.Volatile`）、`ConfigSchema`、`CotTranslationPreferences`、
  `CotTranslationSnapshot`、`RemoteRequest`、`ErrorFailed = "cotTranslation/failed"`、
  `LanguagePreferencePattern`、`ProviderPreferences`。

## Remote / 事件清单（与发布产物的 `lib/typert.remote-client.js` 逐项对照）

| 端点 | 参数 | 结果 | 取消 |
| --- | --- | --- | --- |
| `cotTranslation/limits` | 无 | `CotTranslationSnapshot` 严格对象：`maxTextChars`、`preferences.{provider,targetLanguage}`、`availableProviders[]` | `signal` |
| `cotTranslation/translate` | `request`（`@deepseek-ai/dsh-experimental-translator/types#TranslationRequest` 的 **strict** 编解码：必填 `text`/`targetLanguage`，可选 `sourceLanguage`/`provider`/`sessionId`，多余键拒绝） | `string` | `signal` |

错误：`cotTranslation/failed`（message `Translation failed`，details `{}`）。本包不发事件。

## 测试对照

| DSH 测试 | Go 测试 |
| --- | --- |
| `tests/activation.host.spec.ts`（2 例 + settings 呈现） | `activation_test.go`（真实 `sessionController` + JSONL 持久 + 真实 translator + `cotTranslation/*` 端点）、`settings_test.go`（`settings` 晚挂载后仍把本插件实例挡在生成的 Settings 页之外，卸载时撤回） |
| `tests/controller.host.spec.ts`（17 个 it / it.each 变体） | `controller_test.go`（同样的偏好裁决、失活重试一次、重检偏好、取消与竞态、错误折叠） |
| `tests/mount.client.spec.ts`、`translation.client.spec.ts`、`translation-body.client.spec.tsx`、`preferences-form.client.spec.tsx` | 不移植（浏览器 spec，见下） |

`controller_test.go` 的夹具用真实 `translator.TranslationError`/真实 `gatewaytest` 传输；
需要注入“失活 / 存储错误 / 目录挂起”的位置与 DSH 的 stub translator 等价，断言仍落在
“是否派发、调用几次、返回什么错误码”这些可观察结果上。

## 偏差

- **依赖以闭包注入**：DSH 用 `this.ctx.translator` / `this.ctx.sessionController` / `this.ctx.logger`
  （Cordis 隐式接收者 + `static inject`）；Go 没有隐式 `ctx`，`NewController` 接收
  `translatorOf`/`agentsOf`/`warn` 三个访问器，`Activate` 里捕获真实服务。
  用户可见后果：无（服务解析时机与 DSH 一致：每次调用都重新取，不缓存指针）。
- **`TypertRemoteService` 基类 → `gateway.Register` + `ctx.Provide`**：DSH 继承基类在构造时注册
  namespace；Go 显式 `gateway.Unary(ServiceName, "limits"/"translate", ...)` 并带
  `gateway.WithService`/`WithCancellation`（注册进 inject 声明的 `typert` 注册表）。用户可见后果：无（线名、参数序、取消参数名一致，
  由 wire-descriptor 对照与 `TestRemoteLimitsWireShape` 固定）。
- **严格请求编解码**：DSH 由 typert 生成器输出 `z.strictObject(...)`（`additionalProperties: false`）；
  Go 手写 `RemoteRequest.UnmarshalJSON`（同一组必填/可选键与 provider 枚举、拒绝多余键）。
  用户可见后果：非法参数仍被拒绝，但浏览器看到的 zod 报错文案与 Go 的
  `request.<key> ...` 文案不同（都是参数校验错误，DSH 前端不解析该文案）。
- **`Promise.withResolvers` + `Promise.race` / `addAbortListener` → goroutine + channel + `select`**：
  `Translate` 用一条 goroutine 跑 `ResolveAgent` 并通过 buffered channel 回传，调用方取消立即返回
  取消原因（保留任意 reason 对象），共享激活继续在后台结算——与 DSH 的“取消只停止等待，不停止
  共享激活”一致。用户可见后果：无（`activation` 之后已取消时仍会按 DSH 记一条 warn 日志）。
- **`ctx.inject(['settings'], child => child.effect(() => child.settings.configure({auto:false}, ctx.fiber)))`**
  → `dshsettings.ConfigurePresentation(ctx, Presentation{Auto: false})`（同一条 `Inject` + `Effect`
  语义，settings 晚到也会挂上）。用户可见后果：无（`settings_test.go` 固定“不进生成页 + 卸载撤回”）。
- **logger**：`this.ctx.logger.warn('…')` → `logger.Warn(message, nil)`（Go 日志记录为已渲染文本，
  无 Node 格式化器）。用户可见后果：日志文本形式不同，产品文案不变。
- **错误折叠**：`new RemoteError('cotTranslation/failed','Translation failed',{})` →
  `gateway.NewRemoteError(ErrorFailed, "Translation failed", map[string]any{})`。
  用户可见后果：无（错误码、message、details 形状逐字节一致）。
- **`readonly TranslationProvider[]` → `[]TranslationProvider`**：Go 返回副本切片。
  用户可见后果：无。
- **偏好活值**：`z.union(PROVIDER_PREFERENCES).default('bing').volatile()` →
  `schemastery.Union(...).Default("bing").Volatile()` + `*cosmokit.Volatile`，每次 `limits`/`translate`
  读当前值（插件页改配置立即生效）。用户可见后果：无。

## 未移植

（无）

## 未移植（非宿主行为 / 前端）

- `src/client/index.ts`、`locales.ts`、`mount.ts`、`preferences-form.ts`、`translation.ts`、
  `TranslationBody.tsx`、`TranslationSettings.tsx`、`Translation.module.css`（共 8 个浏览器文件）：
  属于 `src/client/**`，按 CONVENTIONS §3 不移植；前端原样来自已发布 npm 产物，`package.json` 的
  `dsh.client`（`platform: web` 与 5 个前端依赖）随该产物提供，由前端模块加载器解析，不经 Go。
- `tests/mount.client.spec.ts`、`tests/translation.client.spec.ts`、
  `tests/translation-body.client.spec.tsx`、`tests/preferences-form.client.spec.tsx`：浏览器组件测试，
  随前端产物；Go 侧没有 DOM/React，宿主面行为已由 `activation_test.go`/`controller_test.go` 覆盖。
- `locale/*.json`（8 语言）、`README.md`/`README.zh.md`/`README.i18n.yaml`、`tsconfig*.json`、
  `tsdown.config.ts`、`src/css-modules.d.ts`：Loader UI 元数据与构建配置，不是宿主行为。