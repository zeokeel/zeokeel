status: done

# PARITY — packages/experimental/llm-mock

DSH: `packages/experimental/llm-mock` (`@deepseek-ai/dsh-llm-mock` v0.2.3-alpha.3). Loader 行
`@deepseek-ai/dsh-llm-mock` → `Plugin{}`；插件名 `llm-mock`，inject `llm`。无服务、无 Remote 方法。
keyless 假模型路由：注册 provider `mock` 与唯一 model `mock`，每次调用把配置的回复作为**一个文本块**
流式吐出后停止，不发网络请求、不读凭据。

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` + `package.go` |
| `tests/llm-mock.spec.ts` | `llm_mock_test.go` |
| `locale/*.json`、`README*`、`package.json`、`tsconfig.json` | —（前端/包元数据） |

## API

| DSH | Go |
| --- | --- |
| `name = 'llm-mock'` / `inject = ['llm']` | `Name` / `Inject` |
| `MOCK_PROVIDER = 'mock'` / `MOCK_MODEL = 'mock'` | `MockProvider` / `MockModel` |
| `Config { reply }`（`z.string().min(1).default('This is a mock model reply.')`） | `Config{Reply string}` + `ConfigSchema`（`String().Min(1).Default(DefaultReply)`，描述文案逐字相同） |
| `apply(ctx, config)` | `Plugin.Activate` |
| `providerInfo` → `{id: provider, name: 'Mock'}` | `mockAdapter.ProviderInfo` |
| `listModels` → `[{provider, id: 'mock', name: 'Mock model', inputModalities: ['text']}]` | `mockAdapter.ListModels` |
| `stream` → `block-start(0,'text')`, `text-delta(0,reply)`, `block-end(0,{type:'text',text:reply})`, `finish(reason:{kind:'stop'})` | `mockAdapter.Stream` 用 `llm.BlockStartChunk`/`TextDeltaChunk`/`BlockEndChunk`/`FinishChunk` 逐帧一致 |

## 偏差

- `async *stream()` → `iter.Seq2[StreamChunk, error]`（`llm.ChunkStream`）。DSH 在流开始前
  `options.signal?.throwIfAborted()`；Go 里若 `options.Signal` 已取消，先 yield 一个
  `context.Cause(Signal)` 错误帧再结束（分片序列对未取消调用完全一致）。用户可见后果：取消后才开始的
  调用得到一条终止错误帧，而不是零输出——与 DSH 抛 AbortError 的可观察结果等价。
- 适配器注册经 `llm.RegisterAdapter(ctx, []string{"mock"}, adapter)`，随插件 fiber 卸载自动撤销
  （对应 DSH 的 effect-owned `registerAdapter`）。`Config.reply` 的 `min(1)` 由 schemastery 端口按
  UTF-16 长度校验，与 DSH 的允许/拒绝集合一致。
- `locale/*.json` 与 README 不移植（前端 i18n 资产与文档）。

## 未移植（非宿主行为）

- `locale/*.json`（8 种语言）、`README.md`、`README.zh.md`、`README.i18n.yaml`、`package.json`、
  `tsconfig.json`。

## 未移植

无。`tests/llm-mock.spec.ts` 的 2 条用例全部移植（注册/列模型/流分片/卸载后 provider 消失；无配置时的
默认回复）。