status: done

# PARITY — packages/client/ui-connector-account (Host half)

DSH: `packages/client/ui-connector-account` (`@deepseek-ai/dsh-client-ui-connector-account` v0.2.3-alpha.3).
Only the Host half is ported; `src/client/**` ships as the embedded DSH build.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` (`ConnectorAccounts`) | `index.go` |
| `src/types.ts` | `types.go` |
| `tests/registry.host.spec.ts` | `index_test.go` (+ `start`/`cancel`/`watch` through the Gateway) |

Not ported: `*.client.spec.ts(x)` (browser).

## Go API

Loader row `@deepseek-ai/dsh-client-ui-connector-account`, service `connectorAccounts` (`Key`,
`*ConnectorAccounts`): `Register(ConnectorAccountRegistration) (func(), error)`,
`Watch(ctx, yield)`, `Start(key, operation)`, `Cancel(key, id)`. Remote `connectorAccounts/watch`
(stream), `connectorAccounts/start(key, operation)` → id, `connectorAccounts/cancel(key, id)`.

## Deviations

1. TypeScript generics over the account view become one `ConnectorAccountView{Account any, Operation,
   Result}`; operation kinds and phases are strings; `LocalizedText` is `any` (string or language map).
2. `ConnectorAccountSource.Start` returns `(id, error)` and may block (DSH `id | Promise<id>`);
   `Register` returns an error instead of throwing (DSH texts).
3. A display's nil `buttons`/`notes` are sent as `[]`.
4. `ConnectorAccountCommand.Operation` 没有 `omitempty`：描述符把 command 写成三个分支的联合，其中
   `start` 分支必带 `operation: string`。Go 用一个结构体表示该联合（PARITY 上一条的同一取舍），
   因此 `kind` 为 `cancel`/`open` 时也发送该键（空串），另外两个分支忽略它——`start` 时与描述符逐字段一致。
