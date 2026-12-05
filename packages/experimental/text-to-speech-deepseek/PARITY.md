status: done

# PARITY — packages/experimental/text-to-speech-deepseek

DSH: `packages/experimental/text-to-speech-deepseek`（`@deepseek-ai/dsh-text-to-speech-deepseek` v0.2.3-alpha.3），
由可选 bundle `@deepseek-ai/dsh-read-aloud-bundle` 插入（行 id `text-to-speech-deepseek`）。

注册 `deepseek-tts` 提供方（name `DeepSeek`，location `cloud`，`pcm-s16le` 24000 Hz，上限 5000 字符，音色 `stella`、`tide`）：
把文本 POST 到 DeepSeek 的 `/v1/tools/tts`，拿回流式 PCM；通过 `ctx.deepseekAuth` 逐请求鉴权（账号登录优先，其次 API key）。

| DSH file | Go file |
| --- | --- |
| `src/availability.ts` | `availability.go`（`CredentialAvailability`：Snapshot/Subscribe/Refresh/Stop） |
| `src/config.ts` | `config.go`（`providerId` 默认 `deepseek-tts`；`idleTimeoutMs` 1..MaxTimerDelayMs 默认 30000） |
| `src/request.ts` | `request.go`（`OpenSynthesis`：请求体、状态码分类、错误体截断、传输错误描述） |
| `src/index.ts` | `index.go`（`Plugin`，name `text-to-speech-deepseek`，inject `textToSpeech`、`deepseekAuth`；Loader 行 `@deepseek-ai/dsh-text-to-speech-deepseek`） |

线上形状逐字一致：请求体 `{"text","voice_id","format":"pcm","filter_markdown":false}`（不转义 HTML、无尾随换行），
拒绝重定向（DSH `redirect: 'error'`），401 → `credentials-rejected`，其余状态码按 DSH 映射到失败码；错误体最多读 16 KiB，
消息截到 200 个 UTF-16 code unit；空闲看门狗错误码 `TTS_AUDIO_IDLE`；日志前缀与错误文案照抄。

## 用例

全部移植，外部 API 用 `httptest` 假服务端（`double_test.go`，对应 `tests/service-double.ts`）逐条断言请求路径、头、体：
- `tests/availability.spec.ts` 2 个 → `availability_test.go`
- `tests/request.spec.ts` 5 个 → `request_test.go`
- `tests/provider.spec.ts` 11 个 → `provider_test.go`（账号优先/API key 回退、等待凭据并跟随变化、账号部署设置无法解析、
  API key 不可用与凭据库故障、被拒凭据失效、服务失败/空回复/不可达不重试、中途断开保留已交付音频、首字节前与块间空闲超时、
  调用方取消/消费者提前停止/账号登出结束请求、卸载撤回注册）

测试不访问外网。

## Deviations

1. **fetch → `net/http`。** 同一请求形状；`CheckRedirect` 返回错误等价 `redirect: 'error'`；传输错误包成 `FetchError`，
   描述为 `fetch failed (cause)`，与 DSH undici 的 `fetch failed` + cause 文案一致。
2. **流与取消。** 响应体以 `AudioStream` 懒拉取（见 text-to-speech 的 Deviations 1/2）；空闲看门狗用 `timeout.NewIdleWatchdog`。
3. **可用性刷新并发。** DSH 在事件回调里启动 Promise；Go 在凭据事件与 `deepseekAccount` 内部服务变化时起 goroutine 刷新，
   以轮次号丢弃过期结果，对外快照语义不变。
4. **日志测试缝。** `logError` 包级变量（默认写 stderr，前缀 `[text-to-speech-deepseek]`），对应 DSH 用例对 `console.error` 的 spy。
