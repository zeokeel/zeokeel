status: done

# PARITY — packages/experimental/text-to-speech

DSH: `packages/experimental/text-to-speech`（`@deepseek-ai/dsh-text-to-speech` v0.2.3-alpha.3），
由可选 bundle `@deepseek-ai/dsh-read-aloud-bundle` 插入（行 id `text-to-speech`，config `defaultProvider: deepseek-tts`）。

`ctx.textToSpeech`：语音合成提供方注册表（id、音频格式、文本上限、音色、可用性）。消费者按配置的提供方解析文本，
拉取 16-bit PCM；服务自己不合成，也不向非配置提供方发送文本。

| DSH file | Go file |
| --- | --- |
| `src/failure.ts` | `failure.go`（`SpeechSynthesisError{Code, Message, Cause}`、`ErrorName()`） |
| `src/types.ts` | `types.go`（`SynthesisProviderInfo`、`SynthesisAvailability` 及按变体序列化、`SynthesisSnapshot`、`AudioStream`、`SynthesisProvider`、`SynthesisRequest`/`SynthesisSpec`） |
| `src/index.ts` | `index.go`（`TextToSpeech`：`Register`/`Snapshot`/`Configure`/`Follow`/`Resolve`/`Synthesize`；`Plugin`，Loader 行 `@deepseek-ai/dsh-text-to-speech`） |

服务名 `textToSpeech`；Config：`defaultProvider`（必填，非空）、`voice`（volatile，可选）。
所有错误文案逐字照抄（`Speech synthesis provider already registered: …`、`… is unavailable: …`、
`… offers no voice …`、`… accepts at most %d characters, got %d`、`Speech synthesis selection requires the settings service and a profile entry` 等）。
文本长度按 UTF-16 code unit 计（与 JS `length` 一致）。

## 用例

DSH `tests/service.spec.ts` 10 个用例全部移植到 `service_test.go`（注册/撤回幂等、可用性发布与慢观察者只收最新快照、
解析拒绝、按已解析提供方流式合成、撤回时等待在途调用、消费者提前停止归还流、卸载后结束观察者并拒绝注册、
已保存音色/默认音色/指定音色、保存音色写入 profile 条目并通知观察者、无 settings 或 profile 条目时拒绝）。

## Deviations

1. **异步迭代器 → `AudioStream`。** DSH 提供方返回 `AsyncIterable<Uint8Array>`；Go 用 `AudioStream{Next() ([]byte, bool, error); Close() error}`，
   `Close` 对应 `return()`。语义相同：逐块拉取、消费者提前停止时归还提供方的流。
2. **AbortSignal → `context.Context`。** 取消原因用 `context.Cause` 携带，错误文本与 DSH 的 `signal.reason` 相同；调用方取消与注册生命周期
   用 `context.AfterFunc` 合并成一个 context 交给提供方。
3. **Follow 的合并方式。** DSH 用 async generator + 待处理标志；Go 用容量为 1 的唤醒 channel，慢观察者同样只收到最新快照。
4. **提供方身份。** DSH 以对象引用判定"已解析的提供方仍注册"；Go 以 `*SynthesisProvider` 指针判定，等价。
5. **settings 测试缝。** `lookupSettings` 包级变量对应 DSH 用例里的 settings 桩；生产路径读 `settings.Key`。
6. **无 Remote 面。** 本服务不注册 Remote 方法；对前端可见的部分由 `read-aloud` 的 `readAloud/*` 承载。
