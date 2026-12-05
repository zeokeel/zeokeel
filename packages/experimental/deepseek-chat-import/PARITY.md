status: done

# PARITY — packages/experimental/deepseek-chat-import

DSH: `packages/experimental/deepseek-chat-import` (`@deepseek-ai/dsh-deepseek-chat-import` v0.2.3-alpha.3), Host half. Optional
bundle (`cordis.patch.yml` inserts row `deepseek-chat-import`); row registered; provides `deepseekChatImport`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`Plugin`, `Config`/`ConfigSchema` with DSH defaults and descriptions, `DeepseekChatImportService`, Remote `deepseekChatImport/limits`, single import slot, upload route registration on `connection`, unload effect that aborts and awaits the running import) |
| `src/upload.ts` | `upload.go` (`CreateUploadRoute`: 415/400 text answers, `busy`/`workspace-not-found`/`too-large` outcome lines, bounded body read, NDJSON progress/outcome stream, cancellation by body close, request end, or unload) |
| `src/importer.ts` | `importer.go` (`ImportDeepseekChatExport`: manifest/index gates, update-order selection, image pass, conversation pass, replacement chain, seed validation, persistence, projection cache, Workspace membership) |
| `src/conversation.ts` | `conversation.go` (`SelectBranch`, `MessageTime`, `ConvertConversation`, step splitting, web tool replay, synthetic file cards, excluded replies) |
| `src/archive.ts` | `archive.go` (`OpenExportArchive`, `ExportArchive.Stream`/`Read`, `ExportSourceError`, `ExportEntryError`) |
| `src/format.ts` | `format.go` (export schemas, `ParseKnownFragment`, `ParseExportTime`) |
| `src/protocol.ts` | `protocol.go` (`UploadPath`, `UploadRoute`) |
| `src/types.ts` | `types.go` (wire types, `CodeOwnerOnly`, failure reasons) |
| `cordis.patch.yml` | `testdata/cordis.patch.yml` (verbatim copy, mounted by the composition tests) |
| `tests/helpers/zip.ts` | `zip_test.go` (fflate `zipSync` emulation and the damaged/duplicate/misdeclared/local-name/local-size fixtures) |
| `tests/archive.host.spec.ts` | `archive_test.go` (all 21 cases) |
| `tests/conversation.host.spec.ts` | `conversation_test.go` (all 24 cases) |
| `tests/importer.host.spec.ts` | `importer_test.go` (all 28 cases) |
| `tests/upload.host.spec.ts` | `upload_test.go` (all 8 cases) |
| `tests/composition.host.spec.ts` | `composition_test.go` (both cases, plus the logged-failure step as its own test) |
| `tests/resume.host.spec.ts` | `resume_test.go` |

The Remote descriptor matches `lib/typert.remote-client.js`: `deepseekChatImport/limits`, service `deepseekChatImport`,
direct invocation, no parameters, a cancellation signal, result `{maxUploadBytes: number}`; a caller that is not the owner gets
`deepseekChatImport/owner-only` / `only the owner may import DeepSeek chat exports` with details `{}`.

## 未移植

## 未移植（非宿主行为）

- `src/client/**`（侧栏“导入会话”入口、上传与进度界面、locale）与 `tests/import-sessions.client.spec.tsx`、
  `tests/mount.client.spec.ts`、`tests/upload.client.spec.ts`、`tests/generated-remote-stub.ts`：浏览器半边，
  由已发布的 DSH 前端产物提供，按 CONVENTIONS §3 不移植。

## 偏差

- ZIP 读取用标准库 `archive/zip`（目录、`OpenRaw`）加手写的本地记录遍历代替 fflate 的 `Unzip` 流；所有报错文本逐字照抄。
  流式遍历在每个条目处理完后检查取消（DSH 在条目内的每个解压块之间也检查）；按名读取在每次 `Read` 时检查。
- 校验用手写校验器代替 zod，会话文件的 issue 文案按 zod 4 照抄（`invalid conversation file: …` 以 `; ` 连接）。唯一差别：
  有附件服务时，图片计划（`imagePlan`）先于转换解析 USER 消息的已映射片段；遇到畸形片段，DSH 的跳过原因是
  `ZodError.message`（issue 数组的 JSON），Go 给出 issue 文案以 `; ` 连接。仅影响该会话 `skipped[].reason` 的诊断文本。
- `Date.parse` 只模拟 ECMAScript 日期时间字符串格式（含 ±YYYYYY、任意位小数截到毫秒、无时区的日期时间按本地时区）。
  V8 额外接受的非 ISO 旧格式（如 `Nov 11 2026`）在 Go 里视为无效时间戳；导出文件只写 RFC 3339。
- `vi.mock('../src/archive.ts')` 改为包级变量 `openArchive`，测试替换它来记录按名读取，组合测试用它制造“归档之外的失败”。
- DSH 组合用例通过 spy 让 `workspaceRegistry.get` 第二次调用抛错；Go 的 `WorkspaceRegistry.Get` 不会失败，改由
  `TestCompositionLogsAFailureOutsideTheArchive` 经同一路由让导入在归档之外失败，断言宿主日志
  `deepseek-chat-import: import failed`（错误在 fields `value`）与响应体以该错误结束。组合用例的 `connection` 是真实
  Host 连接服务（DSH 用路由表替身），路由注册通过 `RequestBodyMode` 断言为 streaming。
- `resume.host.spec.ts` 依赖的 `@deepseek-ai/dsh-agent-loop-testkit` 在 Go 没有导出包；`resume_test.go` 直接挂载同一组真实服务
  （llm、session、projection、system-prompt、tools、tool-registry-native、agent、JSONL persistence、agent-loop）和脚本化适配器。
- importer.ts 与 types.ts 都导出名为 `DeepseekChatImportLimits` 的类型；Go 同包不能重名，importer 的那个叫 `ImportLimits`。
- 依赖用 Go 形状表达：`ImportPersistence.Create(ctx, header)` 返回 `SessionWriter`（`Append`/`Flush`/`Close`），真实
  `SessionPersistence` 经适配器接入；投影缓存是可选函数（包装 `ColdSnapshot(header, 0, events)`）；Workspace 是
  `{ID, Path, AttachSession}`；`AbortSignal` 是 `context.Context`，取消原因经 `context.Cause` 传出。
- `limits` 的 Remote 处理函数接收 `*gateway.Invocation`（DSH 读 `this.ctx.invocation`）；无调用时（进程内）视为 owner。
- 上传体读取：Go 的 HTTP 服务端可能把 `content-length` 头折进 `Request.ContentLength`，头缺失时用它作为声明长度；
  非数值头按 `Number()` 规则解析（空串为 0，非法为 NaN）。卸载、请求结束或响应体关闭时关闭请求体以结束挂起的读取。
- 响应体是无界队列（与 ReadableStream 一样导入不会因读取方慢而阻塞），`Close` 等同 `body.cancel()`；
  非归档错误让 `Read` 返回该错误（DSH `controller.error`）。
- 测试里 DSH 的 “non-Error storage rejection” 在 Go 无对应（Go 只有 error），用 `errors.New("quota")` 断言同样的原因文本。
