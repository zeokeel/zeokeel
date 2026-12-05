status: done

# PARITY — packages/experimental/speech-to-text-sensevoice

DSH: `packages/experimental/speech-to-text-sensevoice`（`@deepseek-ai/dsh-experimental-speech-to-text-sensevoice`
v0.2.3-alpha.3），由可选 bundle `@deepseek-ai/dsh-experimental-voice-input-bundle` 插入（行 id `speech-to-text-sensevoice`）。

本地识别提供方 `sensevoice-local`：注册 `SenseVoiceSmall (INT8|FP32)`（`host-local`，语言
`auto/zh/en/yue/ja/ko`），激活时只查磁盘缓存（不下载、不加载模型），准备流程负责 HEAD 竞速优选镜像、下载并校验
ONNX 模型/tokens/Silero VAD、然后托管一个私有识别子进程，按队列串行转写、空闲回收。
Config：`providerId`（默认 `sensevoice-local`）、`dataRoot`（必填、绝对路径）、`modelDirectory`、`vadModelPath`、
`precision`（`int8`|`fp32`）、`modelOrigin`/`modelOrigins`（默认 `https://huggingface.co` 与 `https://hf-mirror.com`）、
`modelProbeTimeoutMs`、`threads`、`segmentSeconds`、`vadThreshold`、`minSpeechSeconds`、`minSilenceSeconds`、
`vadOnsetPaddingSeconds`、`maxAudioBytes`、`prepareTimeoutMs`、`inferenceTimeoutMs`、`idleTimeoutMs`、`maxPending`、
`graceMs`、`maxLogBytes`、`maxResponseBytes`、`progressIntervalMs`。

> **本包唯一的实质缺口**：DSH 的识别子进程是 Node 进程，加载 `sherpa-onnx-node`（原生 ONNX Runtime 绑定）里的
> SenseVoice + Silero 做推理；本仓库禁 cgo（HANDOFF §7 D24）、不随包附带 Node（D9），也没有可用的等价 Go 推理库，
> 因此那半边**不随本构建发布**（C 类：单二进制里不成立的运行时代码）。宿主侧行为（注册、准备状态机、下载/校验、
> 队列、超时、取消、worker 协议客户端、空闲回收）全部移植；见偏差 1 的用户可见后果。

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go`（路径/来源校验、注册、`setupEstimate`、`downloadSources`、`Inspect()`、撤销顺序；Loader 行 `@deepseek-ai/dsh-experimental-speech-to-text-sensevoice`） |
| `src/config.ts` | `config.go`（`Config` schema、`PluginConfig`、`ParseConfig`、`origins()`） |
| `src/input.ts` | `input.go`（`Languages`、`SpeechInputError`、`ValidateInput`） |
| `src/download-error.ts` | `download_error.go` + `errno_other.go`/`errno_windows.go`（分类表、`CodedError`、errno→Node code、`SpeechDownloadError`） |
| `src/model-sources.ts` | `model_sources.go`（`OrderModelSources`：HEAD 竞速、单源不探测、全部失败保留配置序） |
| `src/runtime.ts` | `runtime.go`（`Asset`/`RuntimeLock`、`inspectRuntime`、`downloadAsset`、`prepareRuntime`、平台表、`runtime/assets.json` 内嵌） |
| `src/recognizer.ts` | `recognizer.go`（`SenseVoiceWorker`：准备状态机/步骤、`ReadReady`、`ReadTranscript`、队列、空闲回收、超时、dispose） |
| `src/process-server.ts` | `process_server.go`（`StartRecognitionServer`：loopback + Bearer + `/transcribe` + 413/400/500 形状） |
| `runtime/assets.json` | `runtime/assets.json`（`//go:embed`，逐字节同名同内容） |
| `src/worker.ts` | 不移植（子进程入口；见偏差 1、2） |
| `src/inference.ts` | 不移植（原生 ONNX 推理；见偏差 1） |
| `package.json` | `package.go`（`PackageName` + `registry.Register`） |

`inject`：`speechToText`、`subprocess`（照 DSH）。

## 端口协议（宿主对 worker）

`argv = [<worker argv 前缀>, <launch JSON>]`，launch JSON = 配置 + `{model, tokens, vad, worker}`；环境
`DSH_SPEECH_TOKEN=<64 hex>`、`ELECTRON_RUN_AS_NODE=1`；`cwd = dataRoot`；stdout 见首个 `{"port":N}\n`
（有界、严格 schema），stderr 收集到 `maxLogBytes`；随后宿主 `POST http://127.0.0.1:<port>/transcribe?language=…`
带 `Authorization: Bearer <token>`、`content-type: audio/wav`、原始 WAV；响应 `{text, audioSeconds, inferenceSeconds}`
（strict），失败 body `{error, code?}`，`(400|413) && code=="invalid-input"` 归类为 `SpeechInputError`（不重启 worker）。

## 用例

- `tests/runtime.spec.ts` 5 个 + `tests/installer.spec.ts` 9 个 → `runtime_test.go` 13 个 + `installer_test.go` 6 个
  （Go 把"缓存检查/精度/离线路径/最终校验"留在 `runtime_test.go`，"下载→校验→原子发布/镜像回退/中断清理"归到
  `installer_test.go`；断言条数不减，只是分工）
- `tests/model-sources.spec.ts` 6 个 → `model_sources_test.go` 6 个
- `tests/download-error.spec.ts` 1 个 → `download_error_test.go` 4 个：同一分类表在 Go 里还要覆盖 errno/DNS/x509
  到 Node 诊断码的映射（3 个 Go 专属用例，见偏差 6）
- `tests/process-server.spec.ts` 1 个 → `process_server_test.go` 1 个
- `tests/protocol.spec.ts` 5 个 → `protocol_test.go` 6 个（`invalid-input` 分类拆成独立用例）
- `tests/provider.spec.ts` 1 个 + `tests/provider-queue.spec.ts` 1 个 `it.each`（2 组参数）→ `provider_test.go` 4 个
- `tests/worker.spec.ts` 28 个 → `worker_test.go` 29 个（`tests/worker.fixture.mjs` → `fixture_test.go` 的
  `runFixtureWorker`：本测试二进制重执行为真实子进程，提供真实的端口/HTTP/退出生命周期；多出的一条是
  `worker-entry.spec.ts` 里"宿主把配置与运行时路径作为 JSON 传给 worker"）

## 按产品决定不做（C 类）

- **识别子进程的原生 ONNX 推理（`src/worker.ts`、`src/inference.ts`）。** 2026-12-04 所有者决定："语音识别不用做"——
  本构建不随包附带 ONNX 运行时（DSH 依赖 `sherpa-onnx-node` 在 Node 子进程里跑 SenseVoice + Silero VAD；本仓库禁 cgo（D24）、
  不随包附带 Node（D9））。用户可见后果：`sensevoice-local` 可注册、可准备（下载/校验模型），但启动识别时报
  `Local speech inference is unavailable: this build does not bundle the sherpa-onnx native runtime`，不会完成转写；
  语音输入使用云端 `deepseek-asr`（自动选择回落到它，已完整移植）。

## 未移植（非宿主行为：worker 半边的原生推理）

- `tests/inference.spec.ts` 4 个用例（模型对加载与语言切换、非法输入拒绝、VAD onset 恢复与 Electron 缓冲拷贝）：
  测的是 `inference.ts` 里 sherpa-onnx 的具体行为，该代码不随本构建发布（偏差 1，C 类）。
- `tests/worker-entry.spec.ts` 的其余用例（worker 进程对 launch 参数/bearer token 的校验、`--import tsx/esm` 的
  仓库 ESM 启动、就绪前退出码 1 与 stderr 形状）：测的是 Node 进程入口本身，Go 侧只把它的"宿主发给 worker 的
  argv/launch JSON/env"半边固定下来（`TestLaunchesTheWorkerWithTheConfigurationAndRuntimePathsAsJSON`）。
- `tests/local.e2e.ts`：需要真实 ONNX 模型与原生运行时的本机端到端，环境不具备（同上）。
- `locale/*.json`、`README*`、`tsconfig.json`、`tsdown.config.ts`：前端文案与构建脚本。

## 偏差

1. **识别子进程的原生推理不随本构建发布（C 类）。** DSH `recognizer.start()` 用 `process.execPath` 跑 `worker.ts`，
    由 `sherpa-onnx-node` 在进程内加载 ONNX 模型与 Silero VAD 做 CPU 推理。本仓库禁 cgo（D24）、没有允许的 ONNX 运行时
    依赖、也不随包附带 Node 运行时（D9），`runtime.go` 的 `workerCommand` 因此为空：`start()` 在发布 `loading` 之后
    以 `Local speech inference is unavailable: this build does not bundle the sherpa-onnx native runtime` 失败。
    **用户可见后果**：下载/校验、缓存检查、准备步骤、镜像优选、状态机、队列与取消全部照常工作，但**没有任何本地转写
    能真正完成推理**——本地提供方永远停在"未准备/失败"，语音输入只能靠 cloud provider（`deepseek-asr`）或自动选择
    回落到它。补齐需要发布随包的 ONNX 运行时（打破 D24）或允许新的纯 Go 推理依赖（需所有者决策）。
2. **`Worker` 路径是 argv 前缀而不是单个脚本。** DSH `paths.worker` 是 `worker.ts`/`worker.js` 的文件路径；Go 的
    `RuntimePaths.Worker` 是 `[]string`（argv 前缀），空表示本构建无 worker。用户可见后果：无（内部形状；launch JSON 的
    其余字段逐字相同）。
3. **`StartRecognitionServer` 作为库保留。** 它是 worker 半边的 HTTP 服务；Go 里没有产品调用方，但完整移植并由
    `process_server_test.go` 与 `fixture_test.go`（真实子进程）驱动，用来固定与 DSH worker 的线协议。用户可见后果：无。
4. **`fetch` → `net/http`。** 下载（含重定向后的 `source` 以 `response.url` 为准）、HEAD 探测、worker 调用都用标准库；
    重定向后的来源用 `resp.Request.URL` 复刻。用户可见后果：诊断里的 `source` 仍是重定向后的 origin。
5. **`AbortSignal`/`deadline` → `context` + `util/timeout`。** `SPEECH_PREPARE_TIMEOUT`、`SPEECH_INFERENCE_TIMEOUT`、
    `SPEECH_SOURCE_PROBE_TIMEOUT` 三个原因名照抄；`signal.throwIfAborted()` 改为 `context.Cause`。
    用户可见后果：超时与取消的分类相同（例如取消不被当作下载失败重试）。
6. **Node 错误码分类。** DSH 读 `error.code` 字符串（含 `AggregateError` 的 `errors[]`）；Go 把 `syscall.Errno`、
    `net.DNSError`、`x509.*`、`url.Error` 等节点映射到同一张 `code` 表（`errnoCodes` + Windows 的 `windowsCodes`），
    分类结果（`dns`/`timeout`/`certificate`/`storage`/`network`/`unknown` + `code`）与 DSH 相同。
    用户可见后果：下载失败的 `reason`/`code` 与 DSH 一致，个别 Go 专有的底层错误措辞不同（原始原因不外泄，只留在本地 cause）。
7. **`randomUUID()`/`randomBytes(32)` → `crypto/rand`。** `.part` 唯一后缀与 64 位 hex token 的形状不变。
    用户可见后果：无（仍不可预测、仍用完即删）。
8. **`mkdir(...,{recursive:true})` → `os.MkdirAll(0o777)`。** 权限位与 DSH 相同（受 umask）。
    用户可见后果：无。
9. **`ctx.logger.warn` → `ctx.Logger().Warn`。** 空闲回收失败仍记一条警告（文案 `Speech worker idle cleanup failed`），
    错误以 `message: err` 拼接。用户可见后果：日志文本同形，字段是结构化属性。
10. **`zod` 的 `strict()` 校验 → 手写形状检查。** worker 就绪帧 `{port:int 1..65535}`、transcript
    `{text, audioSeconds≥0, inferenceSeconds≥0}`（拒绝多余键）、失败 body `{error, code?}` 的严格性由
    `parseReady`/`ReadTranscript` 逐字段复刻。用户可见后果：畸形 worker 输出仍按同一文案失败。