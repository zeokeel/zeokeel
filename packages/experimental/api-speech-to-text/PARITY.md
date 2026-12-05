status: done

# PARITY — packages/experimental/api-speech-to-text

DSH: `packages/experimental/api-speech-to-text`（`@deepseek-ai/dsh-experimental-api-speech-to-text` v0.2.3-alpha.3），
由可选 bundle `@deepseek-ai/dsh-experimental-voice-input-bundle` 插入（行 id `api-speech-to-text`）。

`ctx.speechController`（`SpeechController`）：把有界、一次性的语音转写暴露成受认证的 Web Remote 命名空间 `speech`。
它是纯宿主包，没有 client 半边；`src/client` 不存在，浏览器侧来自各 `client-ui-*` 包。
Config：`maxAudioBytes`（默认 4 MiB，最小 46）、`maxDurationSeconds`（默认 120，最小 1）。

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go`（`SpeechController`、gateway 注册、`Plugin`；服务键 `speechController`，命名空间 `speech`） |
| `src/types.ts`（子路径导出 `/types`） | `types.go`（`TranscriptionRequest`、`SpeechCatalog`、RemoteError 码 `speech/invalid-audio`、`speech/transcription-failed`） |
| `package.json` 的 `./remote`（`lib/typert.remote-client.js`） | 线形状的唯一依据，由 `e2e_test.go` 经真实 gateway 断言 |
| `package.json` | `package.go`（`PackageName` + `registry.Register`） |

`inject`：`speechToText`、`typert`（照 DSH `static inject`）。

## Remote 面（与 `lib/typert.remote-client.js` 一致，服务 `speechController`）

| 方法 | 模式 | 参数 | 结果 | resources |
| --- | --- | --- | --- | --- |
| `speech/catalog` | unary | — | `{providers, selection, maxAudioBytes, maxDurationSeconds}` | — |
| `speech/follow` | stream | — | 同上（初始 + 后续完整就绪快照） | — |
| `speech/configure` | unary | `patch {providerId?, language?}` | void | — |
| `speech/prepare` | unary | `providerId`, `options?{downloadSource?}`（可 `undefined`） | void | — |
| `speech/cancelPreparation` | unary | `providerId` | void | — |
| `speech/transcribe` | unary | `request {audioBase64, providerId?, language?}` | `{text, audioSeconds, inferenceSeconds}` | — |

`make wire-audit`（`go run ./tools/wireaudit`，读发布产物的 Typert 描述符）对 6 个方法的结论：
`speech/cancelPreparation|configure|prepare|transcribe` 参数与结果**一致**；`speech/catalog`/`speech/follow` 的
`providers[].preparation` 在 Go 侧是多态的 `SpeechPreparationState`（自定义 `MarshalJSON` 按 `phase` 写各自变体），
静态审计只能记为"部分无法比对"的提示项，不是线格式差异（`e2e_test.go` 断言
`catalog`/`follow` 的线上 JSON 与错误形状；`packages/experimental/voice-input-bundle/rows_test.go` 在真实组合里断言
`preparation` 的两个变体：`deepseek-asr` 的 `ready` 只有 `phase`，`sensevoice-local` 的 `unprepared` 带 `steps`）。

错误：`speech/invalid-audio`（details `{reason}`，`reason:"encoding-or-size"` 用于 base64 长度前置门）、
`speech/transcription-failed`（details `{reason, code?}`，`code` 仅在提供方给出 `SpeechTranscriptionError` 时出现）。
调用方取消/Remote 贡献物 dispose 时返回取消的 cause，不包装成 RemoteError（与 DSH 的 `signal.throwIfAborted()` 两处一致）。

## 用例

- `tests/controller.spec.ts` 4 个 → `controller_test.go`（limits 与显式 provider/语言转发、下载源转发给注册的准备归属者、
  超限/非规范 base64/畸形/超长音频在识别前被拒、保留取消并报告识别器失败）
- `tests/wave.spec.ts` 2 个 → `wave_test.go`（合法 PCM 与超时长、每个不一致 RIFF 字段与截断录音）
- `e2e_test.go`（Go 专有，DSH 无对应 spec）：经真实 gateway（HTTP + `/api/remote.mux`）跑全部 6 个方法，
  断言线上字段名、`result.value` 形状与 `speech/transcription-failed` 的 `code` 细节。

## 未移植

无。

## 未移植（非宿主行为）

- `locale/*.json`、`README*`、`tsconfig.json`、`tsdown.config.ts`：前端文案与构建脚本。
- `package.json` 的 `./typert` 主机侧描述符（`lib/typert.host.js`）由 `make wire-audit` 从发布产物读取后与 Go 的
  `gateway.Unary/Stream` 注册配对，不逐行移植成 Go 代码（与其它 Remote 包相同做法）。

## 偏差

1. **`TypertRemoteService` + `@Remote` 装饰器 → 显式注册。** DSH 在构造函数里 `super(ctx,'speechController',{namespace:'speech'})`
   并由装饰器元数据生成描述符；Go 用 `gateway.Register(ctx, controller.methods()...)` 显式声明 `Unary`/`Stream`、
   `gateway.WithService("speechController")`、stream 的 `gateway.WithCancellation()`。用户可见后果：无——线名、参数顺序、
   结果 JSON 形状与 typert 描述符一致，由 `e2e_test.go` 与 `make wire-audit` 双重校验。
2. **base64 规范性的判法。** DSH `Buffer.from(encoded,'base64')` 宽松解码后重新编码比较；Go 用
   `base64.StdEncoding.DecodeString` 严格解码再重新编码比较，任何失败都归为同一文案
   `Audio must use canonical base64 encoding`。用户可见后果：同样的输入（含空白、缺填充、URL-safe 字母表）被同等拒绝。
3. **前置长度门。** `encoded.length > Math.ceil(maxAudioBytes/3)*4` → `ceil()` 辅助函数，浮点上限按 `float64` 计算。
   用户可见后果：无（同一阈值，早于解码返回 `speech/invalid-audio`）。
4. **`RemoteError` 的 details。** DSH 的 `RemoteErrorDetailsMap` 是类型层声明；Go 用 `map[string]any{"reason":…}`
   再按需加 `code`。用户可见后果：details 的键与值逐字相同，前端 zod 严格模式通过。
5. **`AbortSignal` → `context.Context`。** `transcribe` 的 `signal` 是 `gateway.Invocation.Signal`；
   调用方取消时 `Transcribe` 返回 `context.Cause(signal)`，与 DSH 先 `signal.throwIfAborted()` 再抛出同一 cause 等价。
   用户可见后果：无（取消仍绕过 `speech/transcription-failed` 分类）。
6. **`<async generator>` → `yield` 回调。** `follow` 在 Go 里是 `gateway.Stream` + `Follow(signal, yield)`，把
   `SpeechCatalog`（`SpeechSnapshot` 内嵌 + 两个上限）逐帧产出。用户可见后果：帧序列同 DSH（初始快照 + 每次变化后的最新快照）。
7. **结果字段序。** `SpeechCatalog` 内嵌 `SpeechSnapshot`，Go 的 `encoding/json` 先输出内嵌结构字段，故线上序为
   `providers, selection, maxAudioBytes, maxDurationSeconds`，与 DSH 的 `{...snapshot, ...config}` 展开序一致。
   用户可见后果：无（前端不依赖顺序，但写盘/轨迹比对依赖它）。