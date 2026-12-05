status: done

# PARITY — packages/mcp/mcp-account

DSH: `packages/mcp/mcp-account` (`@deepseek-ai/dsh-mcp-account` v0.2.3-alpha.3). Loader row (web-app
profile) `mcp-account` → `Plugin{}`, inject `mcpManager`, `connectorAccounts`; service
`mcpAccounts` (`Key`, `*McpAccounts`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (+ `Plugin` glue) |
| `src/account.ts` | `account.go` (`ServerAccount`, `Present`, `SectionCopy`) |
| `src/locales.ts` | `locales.go` (generated verbatim from the TS dictionaries, 8 languages × 24 keys) |
| `src/types.ts` | `types.go` |
| `tests/fixture.ts`, `tests/account.spec.ts`, `tests/registry.spec.ts` | `account_test.go` (all cases) |

## 契约

`types.go` 不再镜像管理器的类型，而是**别名** `dsh-mcp-client` / `dsh-mcp-manager` 的真实声明
（`McpOAuthAttemptView`、`McpManagedServerStatus`、`McpManagedServerView`、phase 常量），所以它
无法与所调用的服务漂移（DSH 导入同一批声明）。`McpManager` 是结构接口（`List`、
`StartAuthorization`、`CancelAuthorization`、`SignOut`、`Restart`，以及 `OnStatus`——DSH 的
`ctx.on` 订阅面），服务名 `mcpManager`；`*McpServerManager` 六个方法签名逐一满足，`var _` 断言见
`account.go`。

## Deviations

- `Register` returns `(dispose, error)` instead of throwing; connector text uses
  `packagemanifest.LocalizedText` (shared copy has en, zh, ja, es, fr, de, ru, pt in DSH order).
- `ServerAccount.Start`/`Cancel` are blocking calls; unknown kinds/states panic (DSH `assertNever`).
- `Observe` subscribes through the manager's `OnStatus` (DSH: `ctx.on("mcp-manager/status")`) and
  filters by server name; the manager's dispatch is the aggregation surface, so a failing page
  callback counts like any other listener failure (`TestObservedListenerFailureIsAggregated`),
  exactly as DSH's `ctx.on` closure does.

## Linking

`apps/cli/plugins.go` blank-imports this package, and the `mcp-account` row lives in the web-app
profile, so the service is live on the Plugins page once `mcp-manager` and `ui-connector-account` are
mounted (both are).
