status: done

# PARITY — packages/client/ui-deliverables

DSH: `packages/client/ui-deliverables` (`@deepseek-ai/dsh-client-ui-deliverables` v0.2.3-alpha.3), **Host half**
(461 lines: `src/index.ts`, `src/changes.ts`, `src/presented.ts`, `src/present-open.ts`).
Loader row `@deepseek-ai/dsh-client-ui-deliverables` → `Plugin{}` (name `ui-deliverables`, inject
`connection`, `sessionQuery`, `sessionController`, `workspaceFiles`, `fs`, `sandboxPolicy`,
`workspaceChanges`). No Remote methods: the plugin registers four exact Connection Fetch routes and
nothing else.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (plugin declaration), `package.go` (`PackageName` + registry row) |
| `src/changes.ts` | `changes.go` (routes, `ChangesSummary`/`ChangesDiff`/`ChangesReviewCoordinates`, `IsChangedFile`/`IsChangesSummary`/`IsChangesDiff`/`IsChangesEvent`, URL builders, review address mint/parse) |
| `src/presented.ts` | `presented.go` (routes, `PresentedAction`/`PresentedHost`, `IsPresentedHost`/`IsPresentedFile`/`IsPresentedData`, `PresentedFileURL`, `Basename`) |
| `src/present-open.ts` | `present_open.go` (`RegisterPresentOpen`: the four routes, `failureStatus`, `openVerified`, the four handlers) |
| `tests/changes-open.host.spec.ts` | `changes_test.go` (all 10 cases: summary route, comparison route + validation, changed-file open, invalid-coordinate table, refusals, desktop/mapping/launcher failures, served-record validation, association-then-open, unsupported action) |
| `tests/present-open.host.spec.ts` | `present_open_test.go` (all 17 cases: current bytes + disposal, inherited fork declaration, invalid-coordinate table, refusals, malformed delivery data table, removed files/directories, external/relative/symlink, failures without leaking paths, cancellation, disposal awaiting a pending launch, desktop metadata + reveal, unavailable desktop, missing Host mapping, child Session, unknown Session, deployment root without a header directory, association-then-open); shared fixtures in `support_test.go` |

## 未移植（非宿主行为）

- `src/client/**` and `tests/*.client.spec.ts(x)` (`deliverables.client.spec.tsx`,
  `changed-files-hover.client.spec.tsx`, `review-tab.client.spec.tsx`, `present-row.client.spec.tsx`,
  `present-open.client.spec.ts`, `changes-diff.client.spec.ts`, `turn-tail-spacing.client.spec.ts`,
  `file-actions.tsx`): the changed-files card, delivery cards, review tab, and inline mentions are
  browser code and ship unchanged as the embedded DSH build (CONVENTIONS.md §3).

## Deviations

1. `ctx.sessionController` and `ctx.workspaceFiles` are concrete Go types (`*SessionController`,
   `*WorkspaceFiles`), so the consumer side names exactly the members it calls (`SessionController`,
   `WorkspaceFileService`) and resolves them through `ctx.GetNamed` + assertion, as other consumers do;
   `connection`, `fs`, and `workspaceChanges` use their exported keys. DSH types these structurally.
2. `SessionController.WorkspacePathApplications`/`OpenWorkspacePath` take a `*gateway.Invocation` rather
   than a bare signal, so the routes synthesize `&gateway.Invocation{Signal: signal}`.
3. DSH's `AbortSignal.any([request.signal, lifetime.signal])` becomes a per-request
   `context.WithCancelCause` linked to both the carrier request and the plugin lifetime
   (`context.AfterFunc`); `throwIfAborted()` rethrows `context.Cause`, and the disposal abort uses
   `errors.New("This operation was aborted")` (Node's AbortError message).
4. The registered promise set and its `AbortSignal` become an in-flight counter plus one lifetime: the
   effect cleanup cancels the lifetime and waits for every in-flight handler, so disposal still aborts and
   awaits a pending native launch, and handlers refuse new work once the tracker is closed.
5. Route handlers are synchronous `(*connection.Response, error)` functions; DSH's `try/catch` around a
   handler maps to the same three branches (abort cause, `failureStatus` + fixed message).
6. `failureStatus` additionally treats the Go filesystem codes `FS_NOT_FOUND`, `FS_NOT_DIRECTORY`, and
   `FS_NOT_REGULAR_FILE` as missing (404), the equivalents of DSH's `ENOENT`/`ENOTDIR` errno check; the
   composed `workspaceFiles` service already reports these as `workspace-file/not-found` /
   `workspace-file/not-regular-file`, which the port also matches.
7. `isChangedFile`/`isChangesSummary`/`isChangesDiff`/`isChangesEvent`/`isPresentedHost`/`isPresentedFile`/
   `isPresentedData` take the lossless JSON value model (`session-format.Value`) instead of `unknown`, and
   the two guards that return their input return Go values (`IsPresentedFile` → `toolpresent.PresentedFile`,
   `IsPresentedData` → `PresentedEventData`).
8. `ChangesSummary`, `ChangesHost`-style literal objects become typed structs whose field order is DSH's
   literal order; `ChangesDiff` is a type alias of `workspacechanges.WorkspaceFileDiff` (its own
   `MarshalJSON` already emits DSH's per-kind member order).
9. DSH's SCREAMING_SNAKE constants keep DSH's names in Go casing (`ChangedFilesPath`, `ChangesDiffPath`,
   `ChangesOpenPath`, the three `…Route` forms, `PresentOpenPath`, `PresentHostPath`, `PresentOpenRoute`,
   `PresentHostRoute`); the `CHANGES_REVIEW_ADDRESS` prefix is `ChangesReviewAddressPrefix` because
   `ChangesReviewAddress()` is DSH's builder function of that name.
10. Text bodies carry `text/plain;charset=UTF-8` and JSON bodies `application/json` (Node's `Response`
    defaults); `cache-control: no-store` is set exactly where DSH sets it. A JSON marshal failure (DSH
    cannot fail) surfaces as the route's normal failure response.
11. `parseChangesReviewAddress` reads the sequence and turn with `strconv.ParseInt`, so a minted address
    whose numbers exceed the int64 range is refused; DSH returns them as unbounded JS numbers, which the
    Go `session.SessionSeq`/`Turn` cannot carry.
12. DSH's `ctx.effect(() => async () => …)` cleanup is a synchronous `cordis.Effect` cleanup that blocks
    until the in-flight handlers settle.

## Wiring

`apps/cli/plugins.go` needs one blank import (sorted between `client/ui-context-menu` and
`client/ui-conversation`… alphabetically after `packages/client/ui-context-menu`):
`_ "github.com/zeokeel/zeokeel/packages/client/ui-deliverables"` — not added by this port, per the task
instruction.