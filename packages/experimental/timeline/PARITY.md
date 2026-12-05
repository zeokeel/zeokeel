status: done

# PARITY — packages/experimental/timeline

DSH: `packages/experimental/timeline` (`@deepseek-ai/dsh-timeline` v0.2.3-alpha.3), host half.
Loader row `@deepseek-ai/dsh-timeline` → `Plugin{}` with `name: "timeline"`. Service `timeline`
(`TimelineStorage`), Session projection key `timeline` (wire view = `TimelineView`), tools
`timeline_tree` / `timeline_tasks` / `timeline_pull` / `timeline_read` / `timeline_reply`,
owner RPC channel `/timeline` (`edit`, `locale`), event `timeline/priority` (emit) and
`timeline/installation` (scope emit), prompt sections `timeline:planning` and
`timeline:state` (context), `timeline:maintenance` (context), command `/timeline`, Session record
types `plugin:timeline/{tree,select,import,import-ready,remove,report,annotation,reply,delivery,priority,request,failure}`.

Status `done`: the whole host half is ported and behavior-tested. The browser half
(`src/client/**`: panel, schedule, settings, task cards, CSS, locales dictionary) is **not ported** —
the frontend comes verbatim from the published npm package. `cordis.patch.yml` is embedded as
`Patch`/`Rows` in `rows.go`.

## File mapping

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go`, `package.go` |
| `src/config.ts` | `config.go` (`ConfigSchema`, `PluginConfig`, `Config` live view, `ParsePluginConfig`) |
| `src/policy.ts`, `src/defaults.ts` | `policy.go`, `defaults.go` |
| `src/protocol.ts` | `protocol.go` (+ `zod.go`, a Go re-implementation of the zod v4 subset this package uses) |
| `src/records.ts` | `records.go` |
| `src/checkpoint.ts` | `checkpoint.go` |
| `src/tasks.ts` | `tasks.go` |
| `src/receipts.ts` | `receipts.go` |
| `src/periods.ts` | `periods.go` |
| `src/projection.ts` | `projection.go` |
| `src/storage.ts` | `storage.go` |
| `src/tools.ts` | `tools.go` |
| `src/command.ts` | `command.go` |
| `src/controls.ts` | `controls.go` |
| `src/delegation.ts` | `delegation.go` |
| `src/guidance.ts` | `guidance.go` |
| `src/prompt.ts` | `prompt.go` |
| `src/summary.ts` | `summary.go` |
| `src/reports.ts` | `reports.go` |
| `src/reminders.ts` | `reminders.go` |
| `src/error.ts` | `error.go` |
| `Date.now` / `setTimeout` | `clock.go` (Go-only, with a test clock seam) |
| JS value semantics (`JSON.stringify`, `Math.round`, UTF-16 slicing, trim) | `js.go` (Go-only) |
| `cordis.patch.yml` | `rows.go` (`Patch`, `Rows`) |

The published package ships no `typert.remote-client.js` descriptor: Timeline's Remote face is the
connection RPC channel above, and the published client bundle (`lib/client.js`) carries the wire
contract (`/timeline`, `edit`, `locale`, the discriminated edit request and response schemas). The
Go constants and validators are pinned against that contract by
`TestProtocolMatchesThePublishedClientContract`.

## Test mapping (DSH host spec → Go test file)

| DSH spec | Go test file | Notes |
| --- | --- | --- |
| `tests/checkpoint.spec.ts` (+ `checkpoint.timeline.json`) | `checkpoint_test.go` (+ `testdata/checkpoint.timeline.json`) | all cases |
| `tests/config.spec.ts` | `config_test.go` | all cases |
| `tests/controls.spec.ts` | `controls_test.go` | all 8 cases; the concurrent duplicate-request case asserts "exactly one dispatch" instead of "first caller wins" (see Deviations, concurrent edits) |
| `tests/delegation.spec.ts` | `delegation_test.go` | all 5 cases; the program-only root is a test registry that ignores registrations |
| `tests/feedback.spec.ts` | `feedback_test.go` | all 6 cases; the one-shot `agent.inject` throw half of the expired-notice case is skipped (the Go Agent interface cannot be spied); the app language comes from the owner locale instead of a faked `settings` service |
| `tests/history.spec.ts` | `history_test.go` | all 4 cases (restart = dispose host, rebuild over the same JSONL root, `agents.Resume`) |
| `tests/periods.spec.ts` | `periods_test.go` | all cases |
| `tests/persistence.spec.ts` | `persistence_test.go` | all 3 cases |
| `tests/persistence-process.e2e.ts` + `host-process.mjs` | `persistence_test.go` (`TestPersRefusesACompetingProcessAndRestoresAcknowledgedSavesAfterKill`, helper `TestPersHostProcessHelper`) | the test binary re-executes itself as the host process and is killed with `Process.Kill`; the helper skips unless its environment variable is set |
| `tests/projection.spec.ts` | `projection_test.go`, `projection2_test.go` | all 8 cases (fork-point copy, replay/limited live view, wire view = state view are in `projection2_test.go`) |
| `tests/prompt.spec.ts` | `prompt_test.go` | all cases |
| `tests/pull.spec.ts` | `tools_test.go` (`TestPull*`), `pull_test.go` | all 6 cases (direct tool calls) plus pipeline/result-schema checks |
| `tests/receipts.spec.ts` | `receipts_test.go` | all cases |
| `tests/reminders.spec.ts` | `reminders_test.go`, `guidance_test.go` | all cases (the unavailable-persistence case lives in `guidance_test.go`) |
| `tests/reports.spec.ts` | `reports_a_test.go` (lines 1–521, 21 entries), `reports_b_test.go` (522–1012), `reports_c_test.go` (1013–end, 11), `reports_test.go` | every `it` translated one-to-one as `TestReports<it name>`; fake timers → frozen test clock (`SetClock` plus a test-only `//go:linkname` to `session.nowMillis`); a faked `settings` service → owner locale; a second module copy → a second `Plugin` installation / an unmarked `GenerateOptions` |
| `tests/storage.spec.ts` | `storage_test.go` | owner channel, edits, durable record shapes, bounds, closed storage |
| `tests/summary.spec.ts` | `summary_test.go` | all cases (the 7-case `it.each` as subtests) |
| `tests/tasks.spec.ts` | `tasks_test.go` | all cases |
| `tests/tools.spec.ts` | `tools2_test.go` (all 20 cases as `TestTools<it name>`), `tools_test.go`, `pull_test.go` | `vi.spyOn` → storage hooks; the live description is read through `tools.ProjectToolSchema` |
| `tests/transfer.spec.ts` | `transfer_test.go` | all 16 cases; the frozen-`Date.now` assertion on `activity.ranges` in draft cancellation and the non-`Error` rejection ("Timeline import failed") are not expressible (Go event times come from the Session clock; every Go error has a message) |
| — (Go-only) | `guidance_test.go`, `rows_test.go` | prompt sections; `cordis.patch.yml` rows and loader composition (`TestRowsMatchThePublishedPatch` skips when `frontend/node_modules` is absent) |

Not ported (not host behavior): `tests/*.client.spec.ts(x)` (browser half), `tests/fixture.ts` / `tests/execute-tool.ts` (replaced by `fixture_test.go`).

## Not ported (not host behavior: browser half and docs)

- `src/client/**` (all `.tsx`, `timeline.css`, `locales.ts`): the browser half ships from the
  published npm package unchanged. Its dictionaries and client-side protocol constants are read
  only as the reference for the Go protocol/Remote surface.
- `docs/` and `README*`: documentation only.

## Deviations (host, wire-compatible)

- Single-threaded event loop → one scheduler mutex plus one goroutine per admitted report check
  (`reports.go`). Ordering guarantees DSH gets from the loop are reproduced explicitly: per-Session
  write queue for edits, admission counter for `maxConcurrent`, timers paused/resumed with Agent
  status. User-visible consequence: two *simultaneous* `timeline_tasks` calls from independent
  HTTP clients may land in either order (DSH would keep call order); both still apply atomically and
  never interleave, and the Agent's own sequential tool calls keep their order.
- `AbortSignal` → `context.Context` with cause; timer source is `clock.go` instead of global
  `setTimeout`. User-visible consequence: none; report deadlines and the one-minute retry behave the
  same (tests drive them with a manual clock).
- Per-turn plan snapshot uses a `sync.Map` keyed by the turn signal instead of DSH's `WeakMap`; the
  entry is removed with `context.AfterFunc`. Same observable text within a turn.
- `Intl.DateTimeFormat().resolvedOptions().locale` → the first of `LC_ALL`/`LC_MESSAGES`/`LANG`
  (`systemLocale`). User-visible consequence: on a host without a locale preference, fixed report
  text and the default output language follow the process locale instead of the browser locale;
  the owner Client's `/timeline` `locale` message and the `locale` settings page still win.
- `zod` is re-implemented in Go (`zod.go`) for the schemas this package uses; issue messages,
  paths and strictness match zod 4.6.6. User-visible consequence: none on valid data; invalid
  request/record error text follows DSH's wording (`zod` prefix wording is not reproduced
  verbatim inside nested paths).
- Report request recording and the summary call are wired through the ported `packages/llm/llm`
  runtime; the port therefore sends the same `purpose: "timeline-report"` auxiliary request.
- `TimelineStorage` exposes DSH's `vi.spyOn` seams (`flush`, `stateOf`, `available`, `edit`,
  `append`, plus `liveAgentHook`/`controllerHook` for `ctx.agents.get` and `sessionController`) as unexported test hooks instead of monkey-patching; production code paths are
  unchanged.

## Deliberately not B-class

No remaining item needs a Windows/macOS machine or external credentials: Timeline runs entirely in
the host process (no native helper), and its only network surface is the profile's own model route.