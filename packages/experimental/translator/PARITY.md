status: done

# PARITY — packages/experimental/translator

DSH: `packages/experimental/translator`（`@deepseek-ai/dsh-experimental-translator` v0.2.3-alpha.3）。
Loader 行名：`@deepseek-ai/dsh-experimental-translator` → `&Plugin{}`（插件名 `translator`，无 inject；
服务键 `translator`）。本包不是 bundle（没有 `cordis.patch.yml`），该行由
`cot-translation-bundle` 的 patch 以 `id: translator` 插入。

功能：把一段有界文本（UTF-16 上限，默认 4000）经 **Bing**（默认）或 **Google** 匿名端点翻译，
或显式选用**付费原生** `deepseek-account` / `deepseek-official` 的固定 `deepseek-flash` 路线
（thinking 关闭、只发一个独立片段、绝不带 Agent 历史）；给了 Session 就在派发前把
`plugin:translator/request` 落盘、返回前落 `plugin:translator/result`，相同
（provider, text, source, target, recipe）命中缓存时不再发请求；卸载时中止已接收工作并 join 其结算。

## 文件对照

| DSH 文件 | Go 文件 |
| --- | --- |
| `src/index.ts` | `index.go`（`Translator` 服务、`Config`/`ConfigSchema`、`Resolve`/`Translate`/`AvailableProviders`/`MaxTextChars`、生命周期与 pending 结算） |
| `src/provider.ts` | `provider.go`（`AnonymousRecipe`、`TranslateText`、Bing/Google 请求与响应解析、语言标签归一、字节上限与超时分类） |
| `src/storage.ts` | `storage.go`（`TranslationStorage.Run`、`TranslationLog`、按 key 的串行 admission、写入校验、历史回放与缓存查找） |
| `src/deepseek.ts` | `deepseek.go`（原生 owner 准入、`DeepseekRecipe`、凭据/目录复检、`internal/status` 观察、一次审计请求与流式结论） |
| `src/error.ts` | `error.go`（`TranslationError`、`AsTranslationError`） |
| `src/types.ts` | `types.go`（4 个 provider、`TranslationRequest`/`TranslationSpec`/`TranslationIdentity`、两个 plugin 记录、10 个错误码） |
| `package.json` | `package.go`（`PackageName` + `registry.Register`） |
| —（Go 专用） | `url.go`：`provider.ts`/`index.ts` 依赖的 WHATWG `URL`/`URLSearchParams`（`href` 指纹、`delete`/`set`、表单序列化）的有序实现 |

非移植文件：`src/client/**` 不存在（本包没有浏览器半边）；`locale/*.json`、`README*`、`tsconfig.json`、
`tsdown.config.ts` 随发布产物提供（见下「未移植（非宿主行为）」）。

## 测试对照

| DSH 测试 | Go 测试 |
| --- | --- |
| `tests/translator.spec.ts` | `translator_test.go`（匿名 provider 全部用例 + `fixtures/cordis.yml` 真实 Loader 组合） |
| `tests/deepseek.spec.ts` | `deepseek_test.go`（原生选择、独立请求、审计先于 I/O、取消与拆除） |
| `tests/audit.spec.ts` | `audit_test.go`（付费请求/结果跨重启持久、不污染主对话输入） |
| `tests/storage.spec.ts` | `storage_test.go`（持久结果复用、缓存键、存储守卫） |
| `tests/storage-lifecycle.spec.ts` / `storage-helper.spec.ts` / `storage-settlement.spec.ts` | `storage_lifecycle_test.go`（`vi.spyOn` → 包的 `flushHook`/`wrapPersistence` seam） |
| `tests/fixtures/`（`paid-fixture.ts`、`storage-fixture.ts`、`cordis.yml`） | `paid_fixture_test.go`、`storage_fixture_test.go`、`fixture_test.go`（真实 Loader 行 + 真实 JSONL 存储 + 回环 Messages wire；不触外网） |

`it.each` 变体用表驱动或子测试展开；断言按 DSH 的可观察结果（落盘记录、HTTP 方法/头/体/查询、
错误码与文案、可用 provider 顺序）逐条对齐。

## Go API（给使用者）

- 服务键：`translator.Key`（`*Translator`），`ServiceName = "translator"`。
- `NewTranslator(ctx, Config) (*Translator, error)`；`Config` + `ConfigSchema`（与 DSH 同字段/默认值/校验：
  `provider` 联合默认 `bing`，两个端点经 `endpoint()` 归一，`timeoutMs` 1..2^31-1 默认 10000，
  `maxTextChars` ≥2 默认 4000，`maxResponseBytes` ≥1 默认 1MiB，`deepseekTimeoutMs` 默认 60000，
  `deepseekMaxOutputTokens` ≥1 默认 8192）。
- 方法：`MaxTextChars() int`、`AvailableProviders(signal context.Context) ([]TranslationProvider, error)`、
  `Resolve(TranslationRequest) (TranslationSpec, error)`、`Translate(TranslationSpec, context.Context) (string, error)`。
- 类型/辅助：`TranslationRequest`、`TranslationSpec`、`TranslationIdentity`、`TranslationRequestRecord`、
  `TranslationResultRecord`、`RecordRequest`/`RecordResult`、`TranslationErrorCode` 与 10 个 `Code*`、
  `TranslationError`/`AsTranslationError`、`AnonymousRecipe`、`TranslateText`、`DeepseekRecipe`、
  `TranslationStorage`/`NewTranslationStorage`/`TranslationLog`、`IsTranslationProvider`/`TranslationProviders`。

本包没有 Remote 方法（DSH 同样没有）：它只向宿主提供 `ctx.translator` 服务，由
`client-ui-cot-translation` 的 `cotTranslation/*` Remote 面消费。

## 偏差

- **异步拆除 → 同步 join**：DSH 的 `ctx.effect(() => async () => ...)` 返回 Promise；Go 的
  `cordis.Effect` 的清理函数同步阻塞到 `pending` 集合结算完。二者都在“所有已接收工作结算后才算卸载完成”，
  差别只是 Go 的卸载调用会阻塞该 goroutine。用户可见后果：无（卸载耗时相同）。
- **AbortSignal → context**：`AbortSignal.any`/`addAbortListener` 换成 `context.WithCancelCause` +
  `context.AfterFunc`，取消原因仍是调用方给的任意 `context.Cause`（DSH 保留任意 abort reason）。
  `Translate` 用 `select` 双检“已结算结果优先于取消后的返回”，复刻 DSH 的 promise 结算与 abort 监听顺序。
  用户可见后果：无（同一 reason 对象原样返回）。
- **`deadline()` 的 `timeoutOf` 语义**：DSH 的 `dsh-timeout` 用 `using` 自动释放；Go 用
  `newDeadline`/`Dispose`（`packages/util/timeout` 的 `timeout.TimeoutOf`/`NewTimeoutReason`）。
  超时文案 `${provider} translation timed out after ${ms}ms` 与 `TRANSLATION_TIMEOUT` 码不变。
- **WHATWG URL 子集**：DSH 的 `new URL(...)`/`URLSearchParams` 有完整 WHATWG 解析（IDNA、点段、
  非特殊 scheme）。Go 的 `net/url` 会**排序**查询键且不按 `application/x-www-form-urlencoded`
  序列化器重写，而 recipe 指纹是对 `href` 做 sha256，所以 `url.go` 自写有序查询与 href 归一
  （http(s) 的 host 小写、默认端口省略、IPv6 方括号、path 百分号编码、`#` 判定）。
  用户可见后果：只有把非 http(s) 或异常写法（反斜杠、点段、非 ASCII host）配进 `googleEndpoint`/
  `bingEndpoint` 时，算出的 recipe 指纹才可能与 DSH 不同——这类值在 DSH 侧也会被 `endpoint()`
  拒绝或改写；两个端点默认值逐字一致，正常部署的缓存键因此相同。
- **`structuredClone` + `deepFreeze` 写盘快照 → 有序 JSON 拷贝**：Go 用 `*sf.Object`
  （`session-format`，JS 属性序与 `JSON.stringify` 规则）生成快照并按值比较。
  用户可见后果：无（落盘的 `plugin:translator/*` 数据形状与键序一致）。
- **`text.length` / `Buffer.byteLength(text,'utf8')`**：UTF-16 码元长度用 `sf.UTF16Length`，
  输出字节上限用 `len(string)`（Go 的 UTF-8 字节数，与 `Buffer.byteLength` 同口径）。
  用户可见后果：无（补充平面字符的限额判定与 DSH 相同）。
- **服务身份比较**：DSH 比较 `sessionPersistence.identity` 与 `sessions.get(id) !== session`
  （对象身份）；Go 用接口指针比较（`sameService`）与 `*session.Session` 指针。
  fiber 身份用内核的 `fiber.ID()`（每个 fiber 唯一 id，等价于 DSH 的对象身份）。
  用户可见后果：无。
- **Schemastery volatile → `cosmokit.Volatile`**：`config.modelOverrides.get()` / `models.get()` /
  `apiKeyEnv.get()` 读活单元格，Go 用 `volatileValue` 读 Loader 条目 `ActiveConfig()` 里的
  `*cosmokit.Volatile`（与 DSH 同一份活值）。该 config 经 `sf.Members` 读取：D12 之后从 YAML/JSON
  来的 config 是 `*sf.Object`（有序），`sf.Members` 让有序对象与普通 Go map 一样按键取值（活单元格
  本身仍是 `*cosmokit.Volatile`，身份比较 `sameSnapshot` 不受影响）。用户可见后果：无。
- **launch environment 查询**：DSH 用 `launchEnvironmentOf(ctx).get(apiKeyRef)`；`dsh-launch-environment`
  未移植（见其 PARITY），Go 走 `credentials.CredentialRefConfigured` 的 ambient 分支（`os.LookupEnv`）。
  用户可见后果：环境变量形式的凭据只在进程环境里查，不读 DSH 的 launch 环境快照文件。
- **`assertNever` 分支**：闭合联合的兜底返回 `fmt.Errorf("unexpected translation provider %q")`
  （内部不可达，仅防御性）。用户可见后果：无。
- **pending 集合与按 key 串行队列**：DSH 靠单线程事件循环 + Promise 链；Go 用
  `sync.Mutex` + channel 队列（`pendingWork`、`admission`），同一 (Session, identity) 仍严格串行，
  不同 key 仍并行。用户可见后果：无。
- **`TranslationError` 的 `name`**：DSH 是 `class ... extends Error` 带 `name`；Go 是结构体 +
  `errors.As`，`Name()` 返回 `"TranslationError"`。用户可见后果：无（文案与错误码是宿主对外面）。
- **HTTP body 为空的状态 → `http.NoBody`**：DSH 判 `response.body === null`（204/205/304）；
  Go 判 `response.Body == nil || Body == http.NoBody`（同一批状态）。用户可见后果：无。
- **测试 seam**：DSH 的 `vi.spyOn(ctx.llm, ...)` / `vi.spyOn(ctx.sessionPersistence, 'open')` /
  `vi.spyOn(sessions, 'flush')` 映射为包的 `wrapLlm` / `wrapPersistence` / `flushHook`
  （生产全为 nil，由 `runtimeView` 直连真实服务）。用户可见后果：无。

## 未移植

（无）

## 未移植（非宿主行为 / 环境与测试机制）

- `README.md` / `README.zh.md` / `README.i18n.yaml` / `locale/*.json`：包说明与 Loader UI 文案元数据，
  随已发布前端产物原样提供，不是宿主行为。
- `tsconfig.json` / `tsdown.config.ts`：构建配置（Go 由 `go build` 取代）。
- `tests/upstream.e2e.ts`（4 例，`DSH_TRANSLATION_LIVE=1` 才跑）：真实 Bing/Google 端点。
  类别：**环境（B 类）**——PORTING §3 要求测试不触外网，CI 无外网访问；同一协议路径（请求形状、
  语言归一、分段拼接、4000 CJK 上限）已由 `translator_test.go` 用 `httptest` + DSH 录制样本覆盖。
  用户可见后果：上游若改变响应形状，CI 只会在真实部署时表现为 `TRANSLATION_INVALID_RESPONSE`，
  而不会提前失败。
- `tests/deepseek.e2e.ts`（1 例，需 `DSH_TRANSLATION_DEEPSEEK_LIVE=1` 与 `DEEPSEEK_API_KEY`）：
  真实付费 Flash 冒烟。类别：**环境（B 类，D13）**——凭据不得落盘/打印，CI 无 key；同一旅程
  （真实 `llm` + `deepseek-auth` + JSONL 存储 + 脚本化 Messages wire、thinking 必须为 off、
  `deepseek-flash` 目录身份、审计记录）由 `deepseek_test.go` / `audit_test.go` 覆盖。
  用户可见后果：真实计费链路未在 CI 验证；配额/鉴权类上游错误只在部署时以
  `TRANSLATION_REQUEST_FAILED` 呈现。