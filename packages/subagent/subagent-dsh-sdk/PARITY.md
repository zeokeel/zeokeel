status: done

# PARITY — packages/subagent/subagent-dsh-sdk

DSH: `packages/subagent/subagent-dsh-sdk` (`@deepseek-ai/dsh-subagent-dsh-sdk`
v0.2.3-alpha.3), 561 宿主 TS 行。Loader 行 → `&Plugin{}`（name
`subagent-dsh-sdk`，inject `subagents`）。配置 `providerName`（默认 `dsh-sdk`）、
`dshBin`（可选，加载期解析并校验为普通文件）、`profile`（默认 `sdk`）、
`patches`（默认 `[]`，加载期逐个解析校验）、`dshHome`（必填、绝对路径）、
`provider`（默认 `deepseek-official`）、`model`（默认 `deepseek-v4-flash`）、
`maxTokens`（可选，正整数）、`env`（默认 `{}`）、`shutdownTimeoutMs`（默认 1000）、
`disposeEofGraceMs`（默认 6000）、`disposeGraceMs`（默认 3000）。无服务、无 Remote。

| DSH 文件 | Go 文件 |
| --- | --- |
| `src/index.ts` | `index.go`（`Config`/`ConfigSchema`、`SdkSubagentProvider`、`resolveSdkRoute`、`resolveConfiguredFile`、`Plugin`） |
| `src/run.ts` | `run.go`（`SdkRunSpec`、`SdkFailureFacts`、`SdkChildOutcome`、`StartSdkRun`） |
| `tests/subagent-dsh-sdk.spec.ts`（994） | `dsh_sdk_test.go` + `sdk_internal_test.go` |

## 已移植的宿主行为

- 能力：`NO_START_CAPABILITIES` + `agentOptions: true`（只接受 provider/model/
  reasoningEffort/maxTokens 路由子集），`inheritsParentContext = false`，
  `agentRouteDefaults` = 配置的 `{provider, model}`。
- 路由合并：请求的 `agentOptions` 覆盖实例默认值；`maxTokens` 缺省回退实例值；
  `cwd` 校验失败映射为 `stage: initialize; category: configuration`。
- 生命周期：`harness.start()`（握手）→ `session/working-directory/set` →
  `client.prompt` → `session/wait`，订阅 `session.event` 折叠答案与
  `turn/end.reason`；终态映射 `completed`/`max-tokens`/`blocked`→`refusal`/
  `aborted`（`disposed` 附诊断）/`error`（附 `child-error`）/`interrupted`→error/
  缺失→`missing-terminal`/未知→`child-unknown`。
- 取消：本地取消立即结算 `aborted`（无 wire 级 prompt 取消），随后有界的
  `shutdown` + dispose 阶梯收敛；启动期取消先关 harness 再抛固定文案。
- 失败分类：`TransportClosedError`→`transport`、`SdkProtocolError`/JSON-RPC 错误→
  `protocol`，失败消息只含固定安全事实（`provider: DSH SDK; stage; category`）。
- 环境：`ScrubbedParentEnv()` 之上叠加显式 `env`（不泄漏环境凭据）。

## 未移植用例（非宿主行为 / 环境与测试机制）

> 宿主行为（provider 行、SDK 驱动、路由、终态映射、处置）已完整移植并逐条有 Go 用例。下表是
> 没有逐条翻译的 spec 用例与类别：

- **环境（D13）**：`tests/nested-delegation.e2e.ts` 与 `tests/loader-composition.e2e.ts`
  需要真实的嵌套 ZeoKeel 运行时（`dsh` 二进制 + profile）与 DSH loader 夹具；本机无、且不
  访问外网。落地位置：`real_runtime_test.go`（`TestRealNestedRuntime`，按
  `ZEOKEEL_REAL_DSH_SDK=1` + 可达的 `ZEOKEEL_DSH_BIN` 才运行，否则以环境原因跳过并注明）；
  同一协议面（握手、prompt、终态映射、取消、处置）由 `dsh_sdk_test.go` 的假运行时覆盖
  （测试二进制自身以 `-test.run=TestFakeSdkRuntimeMain` 重执行）。
- **不可表达（假时钟）**：shutdown 超时与 dispose 阶梯的逐级计时（DSH 用
  `vi.useFakeTimers()`；Go 用真实子进程断言分级结果与有界收敛，见
  `TestDisposeSdkChildTiers` / `TestSdkLocalCancellation`）。
- **覆盖在别处**：`dshBin`/`patches` 加载期解析的失败矩阵——`sdk_internal_test.go` 直接调用
  `resolveConfiguredFile` 覆盖同一校验（缺失、目录、非普通文件、相对 `dshHome`）与
  `patches` 非列表拒绝。
- **不可表达（内部状态）**：嵌套 run 的取消竞态需要 DSH `internals` 的包内状态；Go 的可观察
  结果（aborted 立即结算 + 有界处置 + 无残留）由 `spec_more_test.go` 的并发隔离用例覆盖。

- 本轮新增 `spec_more_test.go`：两个并发子 run 各自的完整路由覆盖（provider/model/effort/
  maxTokens 逐字段，`initialize` 记录排序后逐一断言）、ambient 凭证被 scrub 而显式 config env
  透传、以及并发 run 的 child-error / child-unknown 诊断隔离。
- 仍未逐条翻译：shutdown 超时与 dispose 阶梯的逐级计时（DSH 用假时钟；Go 断言分级结果）、
  `dshBin`/`patches` 加载期解析的失败矩阵（`sdk_internal_test.go` 覆盖同一校验面）、
  嵌套 run 的取消竞态（需要 DSH `internals` 的内部状态）。
- 本轮新增 `spec_extra_test.go`：默认值与显式 route/maxTokens/patches 的配置面、缺 dshHome/非正整数 maxTokens/
  patches 非列表/相对 dshHome 拒绝、named 实例互不影响、重复 provider 名失败且不替换第一个实例。

## 偏差

1. **`@deepseek-ai/dsh-sdk-client` → `packages/sdk/client`**：同一套 SDK 协议（Go 端已有
   移植）；`internals.createHarness` 这个测试替换点在 Go 里叫
   `SetHarnessFactory`（包级函数，测试专用）。
2. **`childSessionId` 的 mint**：DSH 生成 `session-<uuid 去横线>`；Go 同形。
3. **`env` 形态**：DSH 传 `{...scrubbedParentEnv(), ...spec.env}` 对象；Go 的
   `sdkclient.Options.Env` 是完整环境数组，故在 `environmentList` 里合并并排序。
4. **`Unix` 信号与 dispose 阶梯**：沿用 `packages/sdk/client` 的既有实现（该包 PARITY
   已记录），本包只负责在 `ShutdownTimeoutMs`/`DisposeEofGraceMs`/`DisposeGraceMs`
   之间传参。
5. **provider 注册随 fiber 释放**：同 codex 包。

## 测试

`dsh_sdk_test.go`：真实子进程旅程（happy / 五种终态 / 提前退出 / 预取消 / 本地取消 /
路由与 cwd 握手载荷 / 插件行注册与路由默认值/配置校验）；
`sdk_internal_test.go`：路由合并、配置文件校验、环境合并、终态映射。

假二进制 = 测试二进制自身以 `-test.run=TestFakeSdkRuntimeMain` 重执行，经
`NewHarnessWithRuntime` 驱动（与 DSH 的 package-local fake-runtime 夹具同构）。
