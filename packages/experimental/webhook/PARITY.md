status: done

# PARITY — packages/experimental/webhook

DSH: `packages/experimental/webhook` (`@deepseek-ai/dsh-webhook` v0.2.3-alpha.3). Loader 行
`@deepseek-ai/dsh-webhook` → `Plugin{}`；插件名 `webhook`，服务名 `webhookRuntime`
（`ServiceName`、`webhook.Key`）。无 Remote 方法。inject：`agents`、`agentDefaultModel`、
`agentPresets`、`permissionPresets`、`sessionTitle`、`workspaceRegistry`。

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go`（`WebhookRuntime`、`Dispatch`、`Register`、`Plugin`）+ `package.go` |
| `src/brand.ts` | `brand.go` |
| `src/types.ts` | `types.go` |
| `src/session.ts` | `session.go` |
| — | `deps.go`（Go-only：六个宿主服务的窄接口接缝，见偏差 1） |
| `tests/runtime.spec.ts` | `runtime_test.go` |
| `tests/session.spec.ts` | `session_test.go` |
| `tests/loader-composition.spec.ts` | `loader_composition_test.go` |
| `locale/*.json`、`README*`、`package.json`、`tsconfig.json` | —（前端/包元数据） |

## API

| DSH | Go |
| --- | --- |
| `ctx.webhookRuntime` | `webhook.Key`（`cordis.NewServiceKey[*WebhookRuntime]("webhookRuntime")`） |
| `WebhookRuleId` / `WebhookSourceId` / `WebhookDeliveryId` | `WebhookRuleID` / `WebhookSourceID` / `WebhookDeliveryID` + `NewWebhookRuleID` / `NewWebhookSourceID` / `NewWebhookDeliveryID` |
| `VerifiedWebhookDelivery` | 同名结构体（`Kind`、`Source`、`DeliveryID`、`Event any`、`ReceivedAt float64`） |
| `WebhookSessionRequest` / `WebhookModelSelection` | 同名结构体（`Model` 为 `*WebhookModelSelection`） |
| `WebhookRule { id, kind, run }` | `WebhookRule { ID, Kind, Run func(ctx, delivery) (*WebhookSessionRequest, error) }` |
| `register(rule) => () => Promise<void>` | `Register(rule) (func() error, error)` |
| `dispatch(delivery): void`（同步抛） | `Dispatch(delivery) error`（同步返回） |
| `createWebhookSession(...)`（私有） | `CreateWebhookSession(ctx, deps, delivery, ruleID, request any, signal)` |
| `MessageSourceMap.webhook` | `MessageSourceKindWebhook = "webhook"`；source 形状 `{kind, provider, source, deliveryId, ruleId, form:"notice", summary}` |

## 偏差

1. **依赖改为显式 `Deps` 接缝（`deps.go`）。** DSH 直接从 `ctx.agents` 等取服务，spec 用
   `ctx.provide('agents', {...})` 塞替身。Go 的服务键是具体类型（`*agent.AgentRegistry` 等），
   无法在同一键下挂替身。做法：`WebhookRuntime` 依赖六个窄接口（`AgentCreator`、
   `AgentDefaultModelReader`、`AgentPresets`、`PermissionPresets`、`SessionTitles`、
   `WorkspaceRegistry`），生产路径由 `RuntimeDeps(ctx)` 用薄适配器绑定真实服务；测试直接传假实现。
   `Plugin.Deps` 非 nil 时跳过 `RuntimeDeps`（仅测试用，生产留 nil）。用户可见后果：无——生产行
   仍按 DSH 的 `inject` 等齐六个服务后才激活，行为与文案不变。
2. **`WebhookRule.Run` 返回 `*WebhookSessionRequest`**（DSH 类型上返回 `WebhookSessionRequest | null`）；
   `createWebhookSession` 的 `request` 形参是 `any`，因为 DSH 对未类型化的规则结果逐字段校验（spec
   用 `as never` 塞垃圾）。Go 同时接受 `*WebhookSessionRequest` 与 `map[string]any`：前者按 JSON
   往返后与 DSH 走同一套校验，因此 `{"model": null}` 只有当调用方传原始 map 时才可表达（`nil` 指针
   等于"省略"）。用户可见后果：类型化路径上 `model: null` 与 `model` 缺省等价；错误文案逐字保留。
3. **`dispatch` 的"启动顺序"不再保证。** DSH 用微任务按注册顺序启动回调；Go 每个命中规则起一个
   goroutine，启动顺序不定。`runtime.spec.ts` 的排序断言因此改为"两个兄弟都独立启动、抛错的那个被
   吞掉并记 warn、另一 kind 的规则不启动"。用户可见后果：规则之间的启动先后不受约束（本来也不该
   被依赖），失败仍然只记日志不外抛。
4. **深冻结 → 分离快照。** 投递在 `Dispatch` 里先 `values.SnapshotJsonValue` 深拷贝再共享给各规则，
   调用方随后修改自己的对象不影响规则（spec 的"detached immutable snapshot"断言只保留前半"detached"）；
   Go 无 `Object.freeze`，冻结语义不可表达。用户可见后果：规则不会看到调用方的后续修改，但也**不能**
   靠写回投递对象来传播状态（本来也不允许）。
5. **取消用 `context.Context`。** `signal.throwIfAborted()` → `context.Cause(signal)` 判定，删除注册时
   cause 为 `webhook rule "<id>" was disposed`（文案与 DSH 相同）。`runtime.spec.ts` 里
   "在 permission 设置后排队一次取消"（JS 微任务）在 Go 无对应调度点：取消在 `Set` 内同步发生，
   提示词仍然照常入队（spec 断言的实质结论——permission 设置与提示词之间没有取消检查点——保持不变）。
6. **生命周期挂在构造函数。** DSH 在 `WebhookRuntime` 构造函数里 `ctx.effect(...)` 注册关闭逻辑；Go
   `NewWebhookRuntime` 同样在传入的 ctx 上注册异步 effect（关闭 → 置 closing、abort 并 drain 所有
   注册）。正在活动的回调若在 drain 中仍要访问即将卸载的 fiber，会按内核的有界 teardown 处理（与
   DSH"await 到底"的差别仅出现在有人自引用式卸载时）。
7. **规则注册的 disposer** 返回 `func() error`（DSH 的 `() => Promise<void>`）；重复调用幂等（第二次
   直接等第一次结束）。用户可见后果：可以 await 语义退化为同步等待，行为一致。
8. 无 remotes/存储：与会话事件、去重、重试、执行状态无关的机器保持"不存在"（`runtime_test.go`
   逐文件断言这些机制没有被引入，替代 spec 的源码扫描 regex）。

## 未移植（非宿主行为）

- `locale/*.json`（8 种语言）：前端 i18n 资产。
- `README.md`、`README.zh.md`、`README.i18n.yaml`、`package.json`、`tsconfig.json`：文档与包元数据。

## 未移植

无。`tests/runtime.spec.ts`（9 条）、`tests/session.spec.ts`（6 组 + 表驱动 10 条 malformed、
6 条 preflight 失败、3 条 post-attach 失败、3 条 abort 位置、1 条排队取消）、
`tests/loader-composition.spec.ts`（1 条）全部移植。