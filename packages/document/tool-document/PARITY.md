status: done

# PARITY — packages/document/tool-document

DSH: `packages/document/tool-document` (`@deepseek-ai/dsh-tool-document` v0.2.3-alpha.3).
Loader row `@deepseek-ai/dsh-tool-document` → `*Plugin{}` (plugin name `tool-document`, inject
`['tools', 'fs', 'workingDirectory', 'agents']`, Config = `activationSkills` + the four render bounds).
Registers the Agent-scoped tools `document_render`, `document_convert`, `document_recalculate`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` — `Plugin`, `Config`/`ConfigSchema`, `apply` (skill admission, request-header restore, definitions, inclusion), `prepareInput`, `readableInput`, `assertUnchanged`, `authorizeContent`, `officeSource`, `officeFailure`, `assertRenderRoute`, `render`, `outputOwner`, `convertFile` |
| `src/formats.ts` | `formats.go` — families, `CONVERSION_OUTPUTS`, output/recalculation formats, `checkParameterNames`, `extensionOf`, `inputFamily`, `checkRenderArguments`, `checkConversionArguments` |
| `src/error.ts` | `error.go` — `OFFICE_TOOL_ERROR_CODES`, `OFFICE_KIT_FAILURE_CODES`, `OfficeToolError` |
| `src/content.ts` | `content.go` — `OfficeRenderedImage`, `OfficeRenderValue`, `OfficeFileValue`, `renderImagesContent`, `renderFileContent` |
| `tests/tool-document.spec.ts` (declaration, presenter, argument-rule, unavailable cases) | `index_test.go`, `formats_test.go` |
| `tests/tool-document.spec.ts` (content cases) | `content_test.go` |
| `tests/activation.spec.ts` | `index_test.go` — skill-result and session-event admission, request-header restore, disposal (through the registries); `activation_loop_test.go` — the two REAL-AgentLoop cases (`admits all tools on the step after the model loads office`, `observes successful nested PTC results and admits the next step bindings`) |
| `tests/fixtures/fake-kit.ts` | — (the fake Kit lives one layer lower: a scripted `dsoffice` CLI, see `index_success_test.go`) |
| `tests/tool-document.spec.ts` (successful render/convert/recalculate cases) | `index_success_test.go` — over the real local fs, the real attachment store, a routed vision model, and the Office provider driving a scripted Kit CLI; `TestTheRealKitRendersAndConvertsThroughTheTool` repeats render + convert over the published Kit CLI and its real engine (skipped when absent) |
| `tests/tool-document.spec.ts` (engine limits: `input-too-large`, `output-too-large`, `timeout`, cancellation, per-image byte limit, image count) | `index_limits_test.go` — the real provider and Kit CLI transport with tight engine/attachment limits; the tool classifies each failure with DSH's message. The count gate runs three ways: the deployment's `maxImagesPerMessage` composes into the engine page limit and the real store refuses the surplus batch, this row's `maxImages` does the same, and the published Kit CLI with its real engine refuses more pages than the composed limit |
| `tests/tool-document.spec.ts` (cache hit; source changed after authorization; cached result after denied reads) | `index_source_test.go` — a counting Kit proves a second conversion of an unchanged source never starts the engine; the route check rewrites the source between the authorizing stat and the deferred read (`OFFICE_SOURCE_CHANGED`); a delegating backend denies content reads while metadata answers, and the call is refused before the cache can answer |
| `tests/tool-document.spec.ts` ("refuses conversions when the execution world cannot read Host files") | `index_workspace_test.go` — a delegating backend models a workspace on a remote host (`ProcessPathFromHostPath` refuses, `ProcessPath` is the remote path): conversions report `OFFICE_UNSUPPORTED_REMOTE_WORKSPACE` before the engine runs, renders still work and report the remote path |
| `tests/tool-document.spec.ts` ("reports attachment refusals and passes other storage failures through") | `index_attachments_test.go` — the real store's aggregate byte limit is composed into the engine's byte budget (the engine refuses first); a delegating store fails `SaveImages` with an unclassified error, which reaches the model unchanged; a store whose home cannot be created reports the classified `ATTACHMENT_WRITE_FAILED` rethrow. The attachment refusal this row rethrows itself (the batch count) is the case in `index_limits_test.go` |
| `tests/tool-document.spec.ts` ("output lifetime") | `index_lifetime_test.go` — the real subagent runtime, its real in-process spawn provider and the real output store: a subagent's conversion survives the child's disposal and leaves with the root Session, and an unowned delegated Agent owns its output itself |
| `tests/tool-document.spec.ts` ("records nested render images and applies execution policy to the nested call") | `index_ptc_test.go` — the real PTC registry over a scripted program runtime: the nested render is logged on the `tool/ptc-dispatch` event of the calling Agent's Session, the program result carries no image, the images arrive as `ptc-mode` deferred context and reach the next step; a second case runs the program inside a real subagent and proves the images stay on the child's Session. The policy half of that case (`tools/pre-execute` denying the nested call) is generic registry behaviour owned by `packages/core/tool-registry-ptc` (`ptc_approval_test.go`) and not ported again here |

## Go API

Row + `Config`/`ConfigSchema`; the three `tools.ToolDefinition`s carry DSH's names, descriptions,
parameter descriptions/enums/requiredness, output schemas, presenters (`generic` card with the input
file location) and concurrency classification (`document_render` safe, the two file operations not).

## Deviations

1. **`officeKit` is a concrete service, not an interface.** DSH's tests substitute a fake Office
   service; the Go port talks to `*officekit.OfficeKit` (`packages/document/office-kit`), whose Kit seam
   is a package-level `KitLookup`. A test therefore substitutes the Kit one layer lower — the
   deployment's Kit CLI (`officekit.KitCLI`, discovered from `ZEOKEEL_OFFICE_KIT`) — and drives the real
   provider: admission, cache, output store, attachment limits, and content projection all execute.
   Without a Kit (no knob, no `dsoffice`) the same calls report DSH's `unavailable` path.
2. **`AbortSignal` is `context.Context`.** `ToolExecution.Signal` is read directly; `signal.throwIfAborted`
   becomes the ordinary error return of the Office service call.
3. **Argument keys keep wire order.** DSH iterates `Object.keys(arguments)`; Go decodes the raw JSON
   object's member order with `encoding/json`'s streaming decoder, so a refusal names the first
   undeclared key in the order the model wrote it.
4. **Schema encoding of requiredness.** `tools.ParameterSchemaSpec` hoists a nested property's
   `required: true` into the enclosing object's `required` array, so an output schema renders
   `"required":["attachmentId", …]` where DSH writes `required: true` inline. The JSON Schema is
   equivalent and is host-side only (parameters reaching the model keep DSH's shape).
5. **Number checks use Go integer types.** DSH validates `Number.isSafeInteger`; the decoded `int`
   fields cannot hold a fraction, and `dpi` keeps its 24..600 bounds.
6. **Logger warnings.** A refused per-Agent addition (a name conflict after registration) is logged
   through `ctx.Logger().Warn` instead of propagating out of the `tools/result`/`session/event` listener,
   because DSH's listener errors are contained by the emitter as well.
7. **Test seams where DSH spies on internals.** DSH injects failures with `vi.spyOn` on the mounted
   `ctx.fs`/`attachments` methods and with a fake `subagents` service. Go has no module-level mocks and
   its `subagents` service is a concrete type, so each case pushes the substitute one layer down and
   keeps the production code path: a delegating `fs` backend (denied content reads; a workspace on a
   remote host), a delegating attachment store (an unclassified `SaveImages` failure), the row's own
   model-route resolution for a between-stat-and-read rewrite, and the real subagent runtime with its
   real spawn provider for the tree-root ownership. Every substitute is an `fs.FileSystem` /
   `attachment.AttachmentStore` implementation over the real backend, so reads, versions, the output
   store and the tool's classification all execute.
   DSH's third output-lifetime case (another `SubagentError` rethrown unchanged) has no Go
   counterpart: `RootOf` reports `UNAUTHORIZED` for a caller without a live owner and otherwise only
   succeeds, so the row's rethrow branch (a panic, as DSH's `throw`) is unreachable with the concrete
   runtime; `packages/subagent/subagent`'s own `RootOf` tests cover the refusals.
8. **The engine owns three of the four render bounds.** `maxImages`, `maxPixels`, `maxDimension` and
   `maxBytes` are composed into the provider request; the provider enforces bytes itself and the engine
   enforces the rest, so a refusal names the engine's own message (for example `Selected page count
   exceeds maxPages`) rather than a tool-side check. The attachment store's count limit still refuses a
   batch whose surplus images the engine did not bound.

## 未移植

无。

## 未移植（非宿主行为）

无（`locale/*.json`、README 由 DSH 前端/文档产物提供）。

## Audit 2026-12-03（补 spec 时发现的真缺陷）

`tests/activation.spec.ts` 的两条真实 AgentLoop 用例一开始失败，根因是本包的两个准入监听器
用 `ctx.On(tools.EventResult, ...)` / `ctx.On(session.EventSessionEvent, ...)` 直接读
`args[0]`，而真实管道 `emit` 时首参是 `scope.ScopeTarget(...)` 的 scope carrier
（`packages/core/tools/pipeline.go` 的 `Emit(EventResult, scope.ScopeTarget(...), exec, result, report)`、
`packages/core/session/index.go` 的 `Emit(EventSessionEvent, entry.carrier, session, event)`）。
于是**真实循环里的技能加载永远不会准入 Office 工具**（只有测试里手工 `Emit` 的裸参数能命中）。
已改用会剥离 carrier 的 `tools.OnResult` 与 `session.OnEvent`；两个新用例（含 PTC 嵌套子调用）
现在都真跑通过。

同一类模式仍在 `packages/client/ui-trajectory/index.go`（`SessionToolResults` 的
`ctx.OnWithOptions(tools.EventResult, global, ...)` 读 `args[0]` 为 `*tools.ToolExecution`），
不在本包范围内，未改，已上报协调者。
