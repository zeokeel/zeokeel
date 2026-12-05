status: done

# PARITY — packages/client/ui-trajectory (Host half)

DSH: `packages/client/ui-trajectory` (`@deepseek-ai/dsh-client-ui-trajectory` v0.2.3-alpha.3).
Only the Host half is ported; `src/client/**` ships as the embedded DSH build.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` (`SessionToolResults`, `Config`) | `index.go` |
| `src/types.ts` | `types.go` |
| `@deepseek-ai/dsh-session` / `-tools` types | `seams.go` (typed bindings: `session.Key`/`Get`, `session.OnEvent`/`OnDisposed`, `tools.ToolExecution`/`ToolExecutionResult` with the canonical `Value`) |
| `tests/tool-results.host.spec.ts` | `index_test.go` (real `sessions` store, real `tools/result` payload types and `Append`-published events, real `agenttest` agents; every case except the post-execute replacement one, plus Remote through the Gateway) |
| — | `interop_test.go` (Go-only: the typed bindings bound to the real `sessions` store, and `toolResults/watch` over the real transport) |

## Go API

Loader row `@deepseek-ai/dsh-client-ui-trajectory`; inject `sessions`, `typert`; service
`sessionToolResults` (`Key`, `*SessionToolResults.Watch(request, signal, yield)`); Remote
`toolResults/watch(request)` (stream of `{available:false}` | `{available:true, value}`; strict
request codec). `Config`: `maxResultsPerSession` natural ≥1, default 1000.

## Deviations

1. Sequence keys are `float64` (JS numbers); call-id keys are strings.
2. Values are decoded from `tools.ToolExecutionResult.Value` (`json.RawMessage`, DSH's
   `result.value: JsonValue`) into `any`; a result without a canonical value retains nothing.
3. `session/event` payloads are read through `session.SessionEvent` (`Type`, `Seq`,
   `Data.message.toolCallId`, `Data.subCallId` as `sessionformat.Value`) rather than a re-decoded JSON
   copy.
4. **Post-execute replacement case** (`observes the final post-policy value…`): the `tools/post-execute`
   replacement is applied by the tools pipeline before `tools/result`; the Go test drives `tools/result`
   directly with the final result, so the replacement step itself is exercised by
   `packages/core/tools`' own tests, not here.

## 未移植（非宿主行为）

- `src/client/**` 与 `*.client.spec.ts(x)`（浏览器半边：轨迹单元、代码检查器、虚拟行、快照构建）
  由已发布的 DSH 前端产物提供，按 CONVENTIONS §3 不移植。