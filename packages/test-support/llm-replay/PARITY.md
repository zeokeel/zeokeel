status: done

# PARITY — packages/test-support/llm-replay

DSH `@deepseek-ai/dsh-llm-replay` (v0.2.3-alpha.3)。**测试支撑，但是 Loader 行**：
DSH 的 snapshot 场景 profile（`snapshots/session/*/cordis.snapshot.yml`）把它作为
`@deepseek-ai/dsh-llm-replay` 挂载，所以 Go 侧在 `internal/registry` 注册同名行（产品
bundle 不引用它，`apps/cli/plugins.go` 不导入）。

## 文件对照

| DSH | Go | 说明 |
| --- | --- | --- |
| `package.json` | `package.go` | `PackageName` + `registry.Register`（Loader 行） |
| `src/index.ts` fixture 半边 | `fixture.go` | `ParseSessionLog` / `ParseSessionHeader` / `PrepareSessionSnapshotFixtureForComparison`；投影行补 seq/time、`{{cwd}}`/`{{tools}}` 归一化、format catalog 迁移 |
| `src/index.ts` script 半边 | `script.go` | `ReplayEntry`、`DeriveReplayScript`、override 文档（整脚本替换 / `{patches}`）、`ResolveScriptedEntry`、`MaterializeSessionTokens` |
| `src/index.ts` replay 半边 | `install.go` | `InstallLlmReplay`、replay adapter（`ProviderInfo`/`RetryPolicy`/`ImageRequestPricing`/`ListModels`/`ResolveModel`/`Stream`）、按首次调用顺序绑定、`paceMs`、`AssertConsumed` |
| `src/index.ts` plugin 半边 | `plugin.go` | `Plugin{Name, Inject: ["llm"], Activate}`、`Config`/`ConfigSchema`、`DSH_SNAPSHOT_*` 环境缺省、provider 目录校验 |
| `tests/llm-replay.spec.ts` | `replay_test.go` | 用例见下 |
| —（Go 补充） | `replay_test.go` 末例 | 用**真实 agent-loop**（经 `agent-loop-testkit`）回放整条录制旅程：2 个 model call、`PARENT_DONE`、`AssertConsumed` 通过 |

测试覆盖：投影 fixture 解析/seq 补齐/时间戳归零、坏 fixture 拒绝、按记录推导 model
call、缺 finish chunk 拒绝（要求 override）、经真实 `llm` 运行时回放（工具名
`subagent`、文本 `PARENT_DONE`）、脚本耗尽与未录制会话的 fail-loud、父子脚本按
`createdAt` 排序、override 整替换/patches（含 `at == length` 追加、越界、重复、字段
校验）、`{{fromRequest:…}}`（取最后一次匹配、无匹配/非法模式报错）、`{{session:N}}`
替换与未绑定报错、provider 目录校验、插件挂载后 `ListModels`/`ResolveModelInfo`/`Stream`。

## 未移植（非宿主行为）

- TypeScript 的 `assertNever` 分支与 `v8 ignore` 注释（类型级穷举，Go 用 default 分支）。
- `badge.text` 的诊断文案差异：DSH 用 `Reflect.get` 直接读任意对象；Go 解码为
  `llm.LlmModelBadge`（`LocalizedText` 接受字符串或本地化字典）后由 `displayableBadge` 判定，
  两种写法都能通过，拒绝文案与 DSH 逐字相同。

## 偏离

1. **`ReplayConfig.Providers` 是 Go 结构体而不是 JSON**，`ReplayModelConfig` 的
   `ContextWindow`/`DefaultMaxTokens`/`ImageRequestTokens` 用 `*int` 区分"未设置"。
2. **`{{session:N}}` 与 `{{fromRequest:…}}` 的处理顺序**：DSH 先 materialize session
   token 再解析 fromRequest；Go 相同。两者都用"先编码为规范化 JSON 再递归替换"的
   方式，因此 `[]llm.StreamChunk` 这类具体切片也能被遍历（DSH 依赖普通对象）。
3. **catch-all 监听用 `ctx.OnWaterfall(llm.EventStream, …)`**（Go 的完整签名是
   `func(args []cordis.Value, next *cordis.WaterfallNext) cordis.Value`）；语义与 DSH 的
   `ctx.on('llm/stream', (options, next) => replay(options))` 相同——直接返回回放流、
   不再 `next()`。
4. **`paceMs` 的中止**：Go 用 `select` 等 timer 或 `signal.Done()`；中止时 yield 一个
   `aborted` 错误，与 DSH 的 `reject(new Error('aborted'))` 等价。
5. **`hang` 没有 signal 时立即返回**（DSH 会永远挂住）。Go 的 `GenerateOptions.Signal`
   可以是 nil；测试里挂死进程没有价值，所以视为已取消。这是唯一的语义偏差，记为
   保守选择。
6. **插件配置校验错误的暴露方式**：Go 的 `ctx.Plugin` 在配置非法时返回 pending/failed
   fiber 而非直接 error（内核现状），消费方需读 `fiber.Error()`。
7. **`eventCompactionSummary` 常量在本包内联**（不 import `packages/compaction`），
   因为测试支撑包不应依赖产品包；值仍是 `"compaction/summary"`。

## 别的包怎么用（最小示例）

```go
// 1) 直接装回放（catch-all，不需要 provider 目录）
handle, err := llmreplay.InstallLlmReplay(root, llmreplay.ReplayConfig{File: "snapshots/x/session.v4.jsonl"})
defer handle.Dispose()
// ... 跑真实 agent ...
if err := handle.AssertConsumed(); err != nil { t.Fatal(err) }

// 2) 作为 Loader 行（snapshot 场景 profile）
//   - id: llm-replay
//     name: '@deepseek-ai/dsh-llm-replay'
//     config: { file: <fixture>, providers: [{ id: deepseek-official, models: [{ id: deepseek-v4-flash }] }] }
```

## 测试

`go test -tags purego -count=1 -p 1 ./packages/test-support/llm-replay/` → ok（32 个
用例，含真实 agent-loop 回放、badge 两种写法、`{{tools}}`/`{{cwd}}` token 保持）；
`-race`（CGO_ENABLED=1）→ ok。