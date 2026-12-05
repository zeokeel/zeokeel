status: done

# PARITY — packages/test-support/loader-smoke

DSH `@deepseek-ai/dsh-loader-smoke` (v0.2.3-alpha.3)。**测试支撑**：
`kind: package-library`、无 Loader 行，Go 侧不注册、不进 `apps/cli/plugins.go`。

## 文件对照

| DSH | Go | 说明 |
| --- | --- | --- |
| `package.json` | `package.go` | `PackageName`；无注册 |
| `src/index.ts` | `index.go` | `RunLoaderSmoke`（隔离 cwd、隔离 home、截止时间、stdin 立即关闭、退出码断言、prepare/inspect、清理）+ `LoaderSmokeOptions`/`Result` + 超时常量 |
| `src/agent-turn.ts` | `agent_turn.go` | `RunFixtureTurn`（等任务落到 durable inbox、转发 canonical 事件、`SessionStore.Flush`、汇总 usage）、`OnlyRootAgent`、`AddUsage` |
| `tests/{loader-smoke,agent-turn}.spec.ts` | `smoke_test.go` | 子进程四例（隔离 cwd 与 home、保留调用方 cwd、设计性失败退出码、超时）+ usage 求和 + 真实 agent-loop 的 fixture turn |

## 未移植（非宿主行为）

以下是构建形态与 vitest 机制差异，不是宿主行为缺失：

- **`resolveExampleLaunch` / `resolveExampleMode` / `ExampleMode`（`src` vs `lib`）**：
  DSH 用 tsx 从 TypeScript 源启动、或用纯 Node 跑构建产物 `lib/`，以此验证"安装后的
  消费路径"。Go 只有一个构建产物、没有路径映射层，这个二选一不存在。替代做法是让调用方
  直接给 `Command`/`Args`（例如 `go run ./apps/cli web`、`./bin/zeokeel web`，或
  `go test` 自身的 helper 进程），隔离与诊断逻辑完全复用。这是 DSH 的构建形态差异，
  不是宿主行为缺失。
- **`tests/fixtures/production-profile.ts`（装载 shipped profile 的测试辅助）**：它
  通过 `loadProfile` + `PluginPackages` 安装运行时解析结果。Go 的 profile 装载由
  `packages/boot/app-boot` 与 `third_party/loader` 承担，等于"直接使用产品代码"，
  不需要测试专用辅助；需要 profile 级冒烟的消费方用 `apps/cli` 的测试或
  `RunLoaderSmoke` 起真实二进制。
- **`LOADER_SMOKE_TEST_TIMEOUT_MS` 只作为常量导出**：Go 的 `go test` 没有 vitest 的
  逐用例超时声明，截止时间由 `ProcessTimeoutMs` 与 `-timeout` 共同决定。


- tsx / Node 启动器、TypeScript 类型剥离（`src`/`lib` 两种消费路径）。

## 偏离

1. **home 变量名用 `ZEOKEEL_HOME`/`ZEOKEEL_AGENTS_HOME`**（HANDOFF D15），并在子进程
   环境里**删除** `DSH_HOME`/`DSH_AGENTS_HOME`，避免子进程回落到开发者的真实 home。
   DSH 对应的是 `DSH_HOME`/`DSH_AGENTS_HOME`。
2. **代理环境清理已接上 `util/http-proxy`。** DSH 用 `clearedProxyEnv()` 清掉 HTTP(S)_PROXY 等，
   避免 fixture server 的请求被转发到代理；Go 现在调用 `httpproxy.ClearedProxyEnv()` 的同一组
   `ProxyEnvNames`（在子进程环境里逐个删除），`Env` 的显式覆盖仍然最后生效
   （`TestClearsInheritedProxyNames`）。
3. **`OnlyRootAgent` 的等待**：DSH 等 `agent/created` 首次发布；Go 用
   `coreagent.OnCreated` 监听一次，拿到信号就解除，然后重新按 origin 过滤。语义一致。
4. **`RunFixtureTurn` 的错误传播**：`Followup` 与 `WhenIdle` 的错误现在都返回
   （DSH 在 `whenIdle` 失败时抛出；Go 之前把它们吞在 `defer` 闭包里，已修）。失败不再
   退化成"空输出"。
5. **`FixtureTurnResult.Type` 固定为 `"result"`**（DSH 的可辨识联合标签），Go 结构体补上
   该字段以保持结果形状一致。

## 别的包怎么用（最小示例）

```go
// 1) 真实二进制的隔离冒烟（自带 cwd、home、截止时间、退出码断言）
result, err := loadersmoke.RunLoaderSmoke(loadersmoke.LoaderSmokeOptions{
    Label: "web-profile", Command: "./bin/zeokeel", Args: []string{"web", "--no-open"},
    TempDirPrefix: "smoke-web-", ProcessTimeoutMs: 20_000,
})

// 2) 已装配 Loader 的进程内一轮对话
turn, err := loadersmoke.RunFixtureTurn(ctx, loadersmoke.FixtureTurnOptions{Task: "hi",
    OnEvent: func(id session.SessionID, e session.SessionEvent) { /* 断言事件 */ }})
// turn.Output / turn.Usage / turn.SessionID
```

## 测试

`go test -tags purego -count=1 -p 1 ./packages/test-support/loader-smoke/` → ok（6 个用例 + 1 个 helper 进程入口，含代理清理与覆盖、隔离 cwd/homes、设计性失败退出码、超时、真实 agent-loop fixture turn）；`-race`（CGO_ENABLED=1）→ ok。