status: done

# PARITY — packages/context/file-reference-local

DSH: `packages/context/file-reference-local` (`@deepseek-ai/dsh-file-reference-local` v0.2.3-alpha.3).
Loader row `@deepseek-ai/dsh-file-reference-local` (web-app / sdk-app profiles, id
`file-reference-local`) → `&Plugin{}` (`LocalFileReferenceService`, injects `agents`,
`workingDirectory`; provides `fileReferences` via `filereference.Key`). No Remote surface.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `package.go`, `index.go` |
| `src/search.ts` | `search.go` |
| `tests/service.spec.ts` | `service_test.go` |
| `tests/search.spec.ts` | `search_test.go` |

## Deviations

1. **Async → blocking.** `list` is `List(signal context.Context, …)`; the shared traversal runs in a
   goroutine and each caller's wait is cancelled by its own context (DSH `waitForPromise`).
   `context.Cause` is the abort reason; a bare `context.Canceled` (DSH: a non-`Error` reason)
   becomes `file search aborted`.
2. **Agent-scoped prompt fibers** are created with `agent.Ctx().Inject(['systemPrompt'], …)` and
   disposed in a tracked goroutine on `agent/disposed`; failures are logged with DSH's
   `file-reference-local: prompt cleanup failed: …` text, and service disposal joins them.
3. **Test seams.** `vi.mock('node:fs/promises')` / `vi.spyOn(WorkspaceFileSearch.prototype, …)` become
   an unexported `ReadDirFunc` hook and direct inspection of the service's per-agent caches.
   The "defers guidance" case provides a zero `*WorkingDirectoryService` (DSH: a stub object);
   the cleanup-rejection logging case asserts teardown completes without forcing a fiber failure.
4. Sorting uses UTF-16 code-unit order and UTF-16 lengths (JS `<` / `.length`); lower-casing is
   Go `strings.ToLower`.
5. `activeAtToken` / `formatFileMention` are re-exported as `ActiveAtToken` / `FormatFileMention`
   (the file-reference Go signatures: `*ActiveAtToken`, `(string, bool)`).
