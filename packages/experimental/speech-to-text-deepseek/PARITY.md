status: done

# PARITY — packages/experimental/speech-to-text-deepseek

DSH: `packages/experimental/speech-to-text-deepseek`（`@deepseek-ai/dsh-speech-to-text-deepseek` v0.2.3-alpha.3），
由可选 bundle `@deepseek-ai/dsh-experimental-voice-input-bundle` 插入（行 id `speech-to-text-deepseek`）。

云端识别提供方 `deepseek-asr`：每次录音 POST 到所选凭据部署的 `/v1/tools/asr`，鉴权经 `ctx.deepseekAuth`——
先 DeepSeek 账号登录，其次 API key；激活不发音频、不接触任何服务，只按凭据刷新就绪状态。
Config：`providerId`（默认 `deepseek-asr`）、`timeoutMs`（默认 30000，上限 `MAX_TIMER_DELAY_MS`）、
`maxRequestBytes`（默认 8 MiB）、`maxDurationSeconds`（默认 120）、`maxResponseBytes`（默认 64 KiB）。

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go`（`apply` → `Plugin.Activate`；注册、凭据候选、就绪、失败分类；Loader 行 `@deepseek-ai/dsh-speech-to-text-deepseek`） |
| `src/config.ts` | `config.go`（`Config` schema、`PluginConfig`、`ResolvedOptions`） |
| `src/availability.ts` | `availability.go`（`CloudReadiness`：最新一次检查胜出、dispose 后不再发布、失败即 `failed`） |
| `src/audio.ts` | `audio.go`（`RecordingSeconds`、`EncodeMultipart`、`randomUUID`） |
| `src/request.ts` | `request.go`（`AttemptTranscription`、状态分类表、`readBounded`、`DescribeTransport`） |
| `package.json` | `package.go`（`PackageName` + `registry.Register`） |

`inject`：`speechToText`、`deepseekAuth`（照 DSH）。本包没有 Remote 方法。

## 线上形状（测试用 `httptest` 假服务端逐条断言，不触外网）

- 请求：`POST <凭据部署 origin>/v1/tools/asr`；`redirect: 'error'`（Go `CheckRedirect` 一律报错）；
  `content-type: multipart/form-data; boundary=dsh-speech-<uuid-v4>`；单一表单字段 `file`，
  `filename="recording.wav"`、`Content-Type: audio/wav`、WAV 字节原样；其余头由 `deepseekAuth` 给出
  （账号：`x-dsh-auth-token`；API key：`authorization: Bearer <key>`）。
- 成功：`200` + `{text, duration_ms?}` → `Transcript{text, audioSeconds: duration_ms/1000 或录音时长, inferenceSeconds}`。
- 失败：`{error:{message}}` 的 message 截到 200 个 UTF-16 单元后进 diagnostic；状态码映射
  `400/413→invalid-audio`、`402→quota-exceeded`、`404→service-unavailable`、`408/504→timeout`、`429/503→rate-limited`，
  其余 `service-error`；`401` 只看状态码、不读 body；超过 `maxResponseBytes` → `service-error`（"response exceeds N bytes"）。
- 断言点：`payload_test.go`（multipart 单字段与字节）、`provider_test.go`（路径、账号头、API key 头、响应时长）、
  `request_test.go`（状态分类、401 优先、body 上限、超时/断连/坏 body、撤销、调用方取消）。

## 用例

- `tests/payload.spec.ts` 4 个 → `payload_test.go`
- `tests/request.spec.ts` 8 个 → `request_test.go`
- `tests/availability.spec.ts` 2 个 → `availability_test.go`
- `tests/provider.spec.ts` 9 个 → `provider_test.go`（`tests/service-double.ts` → `service_double_test.go`）

## 未移植

无。

## 未移植（非宿主行为）

- `locale/*.json`、`README*`、`tsconfig.json`、`tsdown.config.ts`：前端文案与构建脚本。
- `tests/service-double.ts` 的 `vi.spyOn(globalThis,'fetch')` 注入位在 Go 里下移成包级 `send` 变量
  （`TestReportsATransportFailureThatCarriesNoCauseByItsMessage` 用），其余用例走真实 `httptest`。

## 偏差

1. **`fetch` → `net/http`。** 用 `http.Client{CheckRedirect: 报错}` 复刻 `redirect:'error'`；传输失败按 Node 的
   `fetch failed (<cause>)` 形状由 `DescribeTransport` 命名（`url.Error` 的 `Err` 即底层原因），否则用错误自身文案。
   用户可见后果：diagnostic 文本与 DSH 同形（`request failed: fetch failed (…)`），仅底层原因的措辞取自 Go 网络栈。
2. **`AbortSignal.any([signal, timeout, revoked])` → `context`。** 三个来源合成一个可取消 context；`interrupted()` 的判序
   照 DSH：调用方取消优先（返回 cause，不分类），其次凭据撤销（`revoked`），其次超时（`timeout`），最后
   `service-unavailable`。用户可见后果：分类结果与 DSH 一致；`AbortSignal.timeout` 的 `TimeoutError` 换成
   `context.WithTimeoutCause(…, errTimeout)`。
3. **zod → 手写 JSON 形状。** `recognized` 要求对象且 `text` 为字符串、`duration_ms` 为可选数字；`failure` 要求
   `{error:{message:string}}`；`isObject` 排除数组与原始值（对应 `z.object` 的拒绝）。用户可见后果：非服务应答的
   body（网关 HTML、截断 JSON）仍不进入 diagnostic，文案 `recognition result is invalid` 相同。
4. **`error instanceof Error ? message : String(error)`。** Go 的错误值总是 `error`，因此不存在"抛非 Error 值"分支；
   `TestReportsATransportFailureThatCarriesNoCauseByItsMessage` 的第二半用 `errors.New("offline")` 覆盖同一可观察结果
   （`request failed: offline`）。
5. **`randomUUID()` + `Buffer.concat`。** Go 用 `crypto/rand` 生成 v4 UUID、`bytes.Buffer` 拼 body；边界名
   `dsh-speech-<uuid>`、头顺序、前后缀 CRLF 逐字节相同。用户可见后果：无（服务端只看 multipart 结构）。
6. **`console.error(LOG_TAG, …)` → `consoleError` 写 stderr。** 文案与拼接方式（空格连接）照抄；Go 宿主没有 Node 的
   console 对象，日志目的地是标准错误的同一行。用户可见后果：诊断行文本相同，去向是进程 stderr。
7. **`performance.now()` → `time.Since(started)`。** `inferenceSeconds` 仍以秒为单位、含鉴权与请求时间。
   用户可见后果：数值口径相同（墙钟秒），精度取自 Go 单调时钟。
8. **凭据候选来自 `deepseekAuth` 的 Go 端口。** DSH `ctx.deepseekAuth.candidates({consumer,accepts,billing,destination})`
   → `deepseekauth.DeepSeekAuth.Candidates(DeepSeekAuthRequest{…})`；`unresolved` 与 `DeepSeekAuthError.code==='INVALID_CREDENTIAL'`
   的判定逐条对应（`api-key-invalid`）。用户可见后果：无（失败码与文案相同）。
9. **`assertNever` 的闭合联合守卫。** DSH 的 `default:` 分支在 Go 里是 `switch` 的 `default`（未知 outcome 按 `failed`
   处理并记录），因为没有穷尽性检查可移植。用户可见后果：无（四种 outcome 都由 attempt 产生）。