status: done

# PARITY — packages/experimental/read-aloud

DSH: `packages/experimental/read-aloud`（`@deepseek-ai/dsh-read-aloud` v0.2.3-alpha.3），
由可选 bundle `@deepseek-ai/dsh-read-aloud-bundle` 插入（行 id `read-aloud`）。

`ctx.readAloud`（`ReadAloudController`，inject `textToSpeech`、`typert`、`sessions`、`sessionPersistence`）：在已存储的会话日志里
定位一条已完成的助手消息，把 Markdown 降成要念的文本，按目标时长切段，逐段经 `ctx.textToSpeech` 合成，供浏览器边播边取。
Config：`segmentSeconds` 5..300 默认 30，`dispatchBelowSeconds` 1..300 默认 15。

| DSH file | Go file |
| --- | --- |
| `src/types.ts` | `types.go`（错误码 `readAloud/message-not-found|stale-plan|synthesis-failed`、`ReadAloudStatus`、`ReadingPlan`、`SegmentRequest`、`AudioFrame` 等） |
| `src/speech-text.ts` | `speech_text.go`（`SpeechText`、公式处理）+ `markdown.go`（见 Deviations 1） |
| `src/segments.ts` | `segments.go`（`SpeechEstimateMs`、`SegmentSpeech`，UTF-16 偏移） |
| `src/frames.ts` | `frames.go`（`PCMFrames`） |
| `src/message.ts` | `message.go`（`FindReply`、`ReplyAt`，窗口 256） |
| `src/index.ts` | `index.go`（`ReadAloudController`、Remote 注册、`Plugin`；Loader 行 `@deepseek-ai/dsh-read-aloud`） |

## Remote 面（与 `lib/typert.remote-client.js` 一致）

服务 `readAloud`，命名空间 `readAloud`：

| 方法 | 模式 | 参数 | 结果 | resources |
| --- | --- | --- | --- | --- |
| `follow` | stream | — | `{state, synthesis?{voices, voice, sampleRate}}` | — |
| `configure` | unary | `selection {voice}` | void | — |
| `plan` | unary | `target {sessionId, messageId}` | `{seq, segments[{start,end}], dispatchBelowMs, sampleRate, voice}` | `session` |
| `synthesize` | stream | `request {seq, voice, sessionId, messageId, start, end}` | `{pcm}`（base64，每帧 200 ms 整样本） | `session` |
| `sample` | stream | `request {voice, language}` | `{pcm}` | — |

RemoteError 的 code、message 与 details（`reason`、分类失败时的 `code`）照抄 DSH；试听句子 zh/en/ja 与英文回退照抄。
`e2e_test.go` 经真实 gateway（HTTP + `/api/remote.mux`）验证 `plan`、`follow`、`sample`、`synthesize` 的线上形状。

## 用例

全部移植：
- `tests/speech-text.spec.ts` 7 个 → `speech_text_test.go`（另加 1 个 Go 专有用例覆盖 Markdown 子集）
- `tests/segments.spec.ts` 8 个、`tests/frames.spec.ts` 2 个 → `segments_test.go`
- `tests/message.spec.ts` 4 个 → `message_test.go`（`tests/log-double.ts` → `log_double_test.go`）
- `tests/controller.spec.ts` 12 个 → `controller_test.go`

跳过的子断言：`controller.spec` "reports a classified provider failure…" 中 `throw 'boom'`（抛非 Error 值）在 Go 无对应物；
"saves the voice through the synthesis registry" 的 `vi.spyOn(tts.configure)` 改为断言委托结果与 `tts.Configure` 一致（见 Deviations 4）。

## Deviations

1. **Markdown 解析。** DSH 用 mdast（remark-parse + remark-gfm）；go.mod 不能改，Go 在 `markdown.go` 自带 CommonMark + GFM 子集解析器
   （缩进/围栏代码、ATX/setext 标题、分隔线、HTML 块 1–7 型、列表与任务标记、脚注定义、GFM 表格、引用及惰性续行、链接引用定义；
   行内转义、代码、自动链接、行内 HTML、实体、图片、各种链接、脚注引用、强调定界符算法含 3 的倍数规则与删除线、软/硬换行）。
   只用于"念什么"，产出的纯文本与 DSH 在全部 spec 用例上一致；极端 Markdown 写法可能与 mdast 有细微差异，只影响朗读文本，不影响线上协议。
2. **公式正则。** DSH 的 FORMULA 正则用到后行断言，RE2 不支持；Go 用等价扫描器实现，规则相同（`$$…$$` 块级、单行 `$…$` 行内且遵循 Pandoc 金额规则、反斜杠转义不算定界符、超过 20 个 UTF-16 单元的行内公式略过）。
3. **流与取消。** 合成结果是 push 式 `yield`（gateway stream handler 的形状），帧切分 `PCMFrames` 拉取 `AudioStream`；取消用 `context` cause，
   调用方取消时返回其 cause 而不是 synthesis-failed，与 DSH 相同。
4. **测试缝。** `ReadAloudController.live` 对应 `ctx.sessions.get/flush` 的桩；Configure 用例因 Go 不能 spy 方法，改为断言错误来自 `tts.Configure`。
