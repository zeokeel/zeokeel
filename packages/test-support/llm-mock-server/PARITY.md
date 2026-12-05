status: done

# PARITY — packages/test-support/llm-mock-server

DSH `@deepseek-ai/dsh-llm-mock-server` (v0.2.3-alpha.3)。**测试支撑**：DSH 里是
`kind: package-library`，没有 `dsh.client`、没有 Loader 行、README 明确说"不导出可安装
二进制"，所以 Go 侧不注册行、不进 `apps/cli/plugins.go`；供 `llm-deepseek` /
`llm-pi-ai` 的传输层与恢复策略测试使用。

## 文件对照

| DSH | Go | 说明 |
| --- | --- | --- |
| `package.json` | `package.go` | `PackageName`；无注册 |
| `src/index.ts` | `index.go` | `Behaviors` / `Options` / `Start` / `Server`（`BaseURL`/`Port`/`RandomSeed`/`Requests()`/`Close`）/ 24 种行为 / 种子随机 / 遥测 |
| `src/cli.ts` | `cli.go` | `ParseCLIArgs` / `MockLlmCLIUsage` / `ConnectionRefusedBehavior` / `CLIConfig` |
| `src/bin.ts` | `cli.go` `RunCLI` | JSONL 遥测循环（`unavailable` → `ready` → `request`/`result`），不再 `process.exit` |
| `tests/server.spec.ts` | `server_test.go` | 全部 18 个用例（含表驱动子用例） |
| `tests/cli.spec.ts` | `cli_test.go` | 全部 6 个用例 + 20 条 argv 拒绝用例 |
| —（Go 补充） | `integration_llm_test.go` | 把**真实** `llm-deepseek` adapter 指向 mock：`success` 流、`tool_call_success`、`partial_disconnect` 传输失败三条端到端。DSH 没有这条（它的 spec 只测原始线字节），但本包的存在理由就是喂真实传输层，所以补上作为"覆盖 SSE 流式帧"的证据 |

线格式逐字节照搬：`event: <type>\ndata: <json>\n\n`（`message_start` /
`content_block_start|delta|stop` / `message_delta` / `message_stop`）、字段顺序、
`content_block:{type:'tool_use',id:'mock-call-1',name,input:{}}`、错误体
`{"error":{"message","type","code"}}`、`retry-after` 向上取整、`x-request-id`。
`chunksSent` 计数与 DSH 一致（`success` 默认 8、`partial_disconnect` 3、`empty_body` 0
等，用例逐条断言）。

## 未移植

无。

## 未移植（非宿主行为）

- npm 的 `tsdown.config.ts` 打包配置与 `execa` 脚本入口（`pnpm run mock:llm`）：
  Go 侧由 `RunCLI` 承担，不再有 npm 脚本层。

## 偏离

1. **`randomWeights` 是有序切片。** DSH 用对象并且依赖 JS 的属性插入序来保证"同一个
   seed 复现同一串选择"；Go 的 map 无序，所以 API 是 `RandomWeights []RandomWeight`，
   `DefaultRandomWeights()` 保留 DSH 的顺序。种子 PRNG（xorshift 风格的 32 位混合）
   与 `chooseRandomBehavior` 的浮点累减逐位照搬，因此同 seed 同权重下选择序列与 DSH
   一致。
2. **空字符串无法表达"显式给空值"。** DSH 对 `host`/`apiKey`/`successText`/
   `partialText`/`reasoningText`/`toolName`/`requestId` 的空串抛错（`undefined` 才是
   "未设置"）。Go 的 option 结构体没有"未设置"态，`""` 一律按未设置处理并用 DSH 的
   默认值。数值类校验（`port`/`chunkSize`/`chunkDelayMs`/`disconnectDelayMs`/
   `retryAfterMs`/`randomWeights`/`toolArguments`/`sequence`）与 CLI 的空串校验
   （`--sequence` 逐项）完全保留；`ChunkDelaySet`/`DisconnectDelaySet`/
   `RetryAfterSet` 三个显式开关用来区分"未设置"与"显式 0"。
3. **连接销毁分两种。** Node 的 `socket.destroy()` 在 Go 里要么是 RST（`SetLinger(0)`，
   用于 `connection_reset` 的"尚无 HTTP 字节"），要么是写完已 flush 的 SSE 后的优雅
   FIN（`stream_disconnect` / `partial_disconnect`）。这样客户端行为与 DSH 一致：
   前者 `Do()` 直接失败，后者先拿到响应头再在 body 上失败（用例分别断言）。
4. **请求头用 Go 的规范形式记录。** DSH 记录 Node 的小写键名；Go 侧 `http.Header` 是
   `X-Api-Key` 这类规范键，按大小写不敏感读取结果一致。
5. **`Server.Requests()` 返回快照并按每条记录加锁。** Node 是单线程、返回活数组；
   Go 的 handler 并发写 `chunksSent`/`outcome`，所以内部是 `recordState`（记录 + 互斥
   锁），对外给值拷贝。`-race` 已覆盖。
6. **CLI 的 `RunCLI` 取代 `bin.ts`。** 退出码沿用 bin 的语义（帮助 0、解析失败 1、
   信号 130），但不再调用 `process.exit`，由调用方决定。

## 别的包怎么用（最小示例）

```go
server, err := llmmockserver.Start(llmmockserver.Options{
    APIKey: "mock-key", Sequence: []string{"partial_disconnect", "success"},
    SuccessText: "recovered", PartialText: "half",
})
defer server.Close()
// 把 adapter 的 baseURL 指到 server.BaseURL，请求打到 <baseURL>/v1/messages
records := server.Requests()  // 逐次请求的 behavior/path/body/chunksSent/outcome
```

失败序列 + 记录观察：

```go
opts := llmmockserver.Options{Sequence: []string{"rate_limit"}, RetryAfterMs: 1001, RetryAfterSet: true}
if srv, err := llmmockserver.Start(opts); err == nil { /* 429 + retry-after: 2 */ }
```

## 测试

`go test -tags purego -count=1 -p 1 ./packages/test-support/llm-mock-server/` → ok
（含真实 `llm-deepseek` adapter 的 2 个端到端用例）；`-race`（CGO_ENABLED=1）→ ok。