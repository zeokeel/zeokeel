status: done

# PARITY — packages/experimental/speech-to-text

DSH: `packages/experimental/speech-to-text`（`@deepseek-ai/dsh-experimental-speech-to-text` v0.2.3-alpha.3），
由可选 bundle `@deepseek-ai/dsh-experimental-voice-input-bundle` 插入（行 id `speech-to-text`，见
`packages/experimental/voice-input-bundle`）。

`ctx.speechToText`（`SpeechToText`，Cordis `Service`）：命名转写器注册表。它做注册/撤销、`autoOrder` 自动选择、
语言提示归一、准备任务与取消的归属、以及"解析后只交给你选中的那个提供方、绝不回退"的转写执行；自己不识别任何音频。
Config：`defaultProvider`（必填、volatile、`auto` 表示跟随 `autoOrder`）、`autoOrder`（默认 `[]`，不得含 `auto`）、
`language`（默认 `auto`、volatile）。

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go`（`SpeechToText` 服务体 + `Plugin`；Loader 行 `@deepseek-ai/dsh-experimental-speech-to-text`，服务键 `speechToText`） |
| `src/types.ts`（子路径导出 `/types`） | `types.go`（`SpeechProviderID`、`SpeechProviderInfo`、`SpeechPreparation`/`SpeechPreparationState`、`SpeechSnapshot`、`SpeechSelection`、`SpeechFailureCode`、`SpeechSpec`、`Transcript`、JSON 编解码） |
| `src/wave.ts`（子路径导出 `/wave`） | `wave.go`（`ValidateWave`、`JSNumber`） |
| `src/failure.ts` | `failure.go`（`SpeechTranscriptionError`：`Code`/`Message`/`Cause`，`ErrorName()=="SpeechTranscriptionError"`） |
| `package.json` | `package.go`（`PackageName` + `registry.Register`） |

导出面：`Register`（返回幂等 disposer）、`ListProviders`、`Follow`、`Snapshot`、`Configure`、`Prepare`、
`CancelPreparation`、`Resolve`、`Transcribe`，以及 `Key`/`ServiceName`/`Config`。
本包没有 Remote 方法（消费方是 `api-speech-to-text` 的 `speech` 命名空间）。

## 用例

DSH 三个 spec 全量移植，测试名保持一一对应：

- `tests/service.spec.ts` 11 个 → `service_test.go`（准备共享、profile 写入、settings/entry 缺失、dispose 结束观察者、
  解析与显式选择、撤销先于 join、预取消与撤销的排队工作、随贡献 fiber 撤销、语言拒绝、默认提供方必填、
  卸载结束观察者）
- `tests/automatic.spec.ts` 9 个 → `automatic_test.go`（保留 `auto`、可用性驱动路由、优先可立即录音者、语言保存与
  `auto` 回退、无准备即 ready、撤销后回退自动检测、必须接受 `auto`、只检查已注册的自动提供方、活配置变成自动却无顺序）
- `tests/configuration.spec.ts` 1 个 → `configuration_test.go`（真实 Loader + config-editor + settings 的补丁
  `tests/fixtures/selection.patch.yml` 等价物：保存不重挂、重启后恢复、已保存提示在提供方缺失时报 `auto`）

## 未移植

无。

## 未移植（非宿主行为）

- `locale/*.json`、`README*`、`tsconfig.json`、`tsdown.config.ts`：前端文案与构建脚本，随内嵌 DSH 前端发布。
- `tests/fixtures/selection.patch.yml` 作为数据被 `configuration_test.go` 的等价补丁字符串复用（不单独落文件）。

## 偏差

1. **volatile 配置值。** DSH 的 `Volatile<string>` 是 schemastery 包装的可变引用；Go 用 `*cosmokit.Volatile`
   （`PluginConfig.DefaultProvider`/`Language`），由 `Configure` 经 `ctx.settings.Update` 写 profile、再由
   `loader/volatile-update` 事件触发 `changed()` 让 `follow` 观察者拿到新选择。用户可见后果：无——选择仍即时生效、
   仍持久化到 profile 的 `defaultProvider`/`language` 键。
2. **`follow` 的异步迭代器。** DSH `async *follow(signal)`；Go 是 `Follow(ctx, yield func(SpeechSnapshot) error) error`，
   内部用一个容量 1 的唤醒 channel 合并中间进度（与 DSH "慢读者只看到最新快照"一致），`yield` 返回错误即结束。
   用户可见后果：帧内容与合并语义相同；`for await` 的语法换成回调。
3. **`transcribe` 的微任务落点。** DSH 用 `Promise.resolve().then(...)` 把提供方调用推到下一个微任务，所以"同一同步段内
   撤销注册"会在识别器启动前被拒绝；Go 没有事件循环，直接在调用方 goroutine 上先检查注册与信号再调用。可观察差异只有
   "同一同步段内"这一不可表达的时序，可观察结果（预取消的调用、已撤销的注册都不调用识别器）由
   `TestRejectsPreAbortedAndWithdrawnWorkBeforeTheRecognizerStarts` 的两半断言固定。
4. **撤销时的工作 join。** DSH `await Promise.allSettled(registration.pending)`；Go 用 `sync.WaitGroup.Wait()` 阻塞等待
   已接受的工作结算（disposer 因此是同步 `func()` 而不是返回 Promise 的异步函数）。用户可见后果：撤销在"已接受工作结算后"
   才完成，与 DSH 相同；调用方只少一次 `await`。
5. **`ctx.settings` 的取用方式。** DSH `this.ctx.get('settings')` 拿具体服务；Go 声明本服务需要的成员接口
   `SettingsUpdater{ Update(ns string, patch any, expectedRevision *int) error }` 并用同名的服务键读取，便于测试替身与
   避免包依赖环。`*settings.SettingsForms` 满足该接口。用户可见后果：无（写入路径与错误文案相同：
   `Speech selection requires the settings service and a profile entry`）。
6. **profile entry id。** DSH `ctx.fiber.entry?.options.id`；Go 由 `loader.EntryAware.BindEntry` 拿到 `loader.Entry`
   并取 `LocalID()`（Loader 行 id，如 `speech-to-text`）。用户可见后果：无——`configure` 写的就是该行的 profile 补丁。
7. **错误传播形态。** DSH 构造器/方法 throw（`Speech provider already registered: …`、`Speech provider is unavailable: …`、
   `No registered speech provider supports language: …` 等）；Go 返回同文案的 `error`。用户可见后果：错误类型从异常换成
   返回值，文案逐字相同，消费方（`api-speech-to-text`）仍把它们转成 DSH 的 `speech/transcription-failed` 细节。
8. **`SpeechPreparation` 接口。** DSH 是可选结构体成员；Go 用 `Preparation *SpeechPreparation` 指针 + 方法集
   （`Snapshot`/`Subscribe`/`Prepare`/`Cancel`），nil 表示"无需准备、立即可用"（`preparationOf` 回填 `{phase:"ready"}`）。
   用户可见后果：无（`snapshot()` 仍把无准备提供方报成 ready）。