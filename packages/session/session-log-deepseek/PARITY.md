status: done

# PARITY — packages/session/session-log-deepseek

DSH: `packages/session/session-log-deepseek` (`@deepseek-ai/dsh-session-log-deepseek` v0.2.3-alpha.3).
Loader row `@deepseek-ai/dsh-session-log-deepseek` (base, sdk-minimal) → `&Plugin{}` (name
`session-log-deepseek`, inject `deepseekLlmApiExtensions`, `sessions`); service `sessionLogDeepSeek`
(`Key`, `*SessionLogDeepSeekService`).

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go` |
| `src/index.ts` | `index.go` (`Config`, `AcceptedThrough`, `SessionLogDeepSeekService.RegisterExclusion`, `Plugin`) |
| `src/types.ts` | `types.go` (wire DTOs with DSH member order, `DeliveryAcceptedData`, `EventDeliveryAccepted`) |
| `tests/config.spec.ts` | `config_test.go` |
| `tests/subagent-headers.spec.ts` | `subagent_headers_test.go` |
| `tests/upload.spec.ts` | `upload_test.go` (+ `helpers_test.go`) |
| `tests/feedback-composition.spec.ts` | `feedback_composition_test.go` (all 3 cases over the Loader-composed official upload route) |

## Deviations

1. The service and the request contribution are one Go plugin (DSH `apply` mounts the service class
   as a child plugin); unloading the row withdraws the field, headers and service together, as in DSH.
2. `RegisterExclusion(ctx, fn)` takes the owner context explicitly and returns `(dispose, error)`;
   an exclusion returns `(bool, error)` — an error is DSH's throw (the registry omits the field and
   warns). A panic is contained by the extension registry the same way.
3. `AcceptedThrough` returns `(cursor, error)`; its per-Session fold cache and the once-per-event
   blocked warning use `weak.Pointer` maps with `runtime.AddCleanup` (DSH WeakMaps).
4. Wire values serialize through `sf.MarshalJS` (JS `JSON.stringify` text: member order, escaping
   of `<>&`/U+2028), so `maxBytes` budgeting counts DSH's exact UTF-8 bytes. The extension registry
   then detaches the field into a plain JSON tree (map member order is not preserved there).
5. Header/field absence uses Go zero values: an empty `parentSession` is absent, so a subagent with
   `parentSession: ''` sends only the type header (same visible result as DSH).
6. Serialization failure (DSH `RangeError: Invalid string length`) is only reachable through
   `sf.MarshalJS` errors; the "too large to serialize" warning path is kept but untested.
7. `Entry.Fiber()` returns a fresh Go wrapper around the same kernel fiber on each call, so the
   spec's `entry.fiber === fiber` identity assertion is expressed as the fiber's stable `ID()`.
   A config-only `EntryTree.Update` keeps that id, i.e. the row is not re-created.

## Tests

`status: done` — `src/`, `upload.spec.ts` (including the V3 watermark hand-off) and
`feedback-composition.spec.ts` are ported.

`feedback_composition_test.go` boots DSH's official upload route through the real Loader
(`dsh-session`, `dsh-session-persistence-jsonl`, `dsh-message-feedback`, `dsh-llm`,
`dsh-deepseek-auth`, `dsh-llm-deepseek-api-key`, `dsh-deepseek-llm-api-extensions`, this row) and
drives real Messages requests against `packages/test-support/llm-mock-server` (this build's port of
`@deepseek-ai/dsh-llm-mock-server`). Ported cases:

- `uploads a migrated V3 log from the beginning before resuming current-generation
  acknowledgements` — **ported** as `TestUploadsMigratedV3LogFromTheBeginning`: a released-v3
  artifact is migrated by the first-party catalog, adopted detached
  (`session.RestoreSession`), entered with `SessionStore.Enter`/`Announce`, and drives two
  prepare/accept rounds. The v3-generation delivery marker does not count as a current
  acceptance, so the first upload starts at seq 0 and includes it; the second resumes from the
  accepted watermark. The untagged `session/end-seed {}` marker that `Session.fromRestore`
  appends is produced by the same Go constructor, so the event counts match DSH.
- `uploads freeform feedback and message put/edit/delete through the unchanged provider route` —
  **ported** as `TestUploadsFreeformFeedbackAndMessageEditsThroughTheRoute`: the first routed
  request fails (`invalid_request`) and leaves `acceptedThrough` at -1, the retry re-sends the
  identical field, `feedback/record` + `feedback/message-put` ride the uploaded prefix, the edit and
  delete land in the next suffix behind a `delivery-accepted` marker, the derived transcript is
  unchanged, and no `dsh_feedback` ever reaches the wire.
- `drains a Session log above the configured maxBytes across consecutive routed requests` —
  **ported** as `TestDrainsALogAboveMaxBytesAcrossConsecutiveRoutedRequests`: each upload is
  `maxBytes`-bounded, `afterSeq` chains from the previous `throughSeq` starting at -1, and the
  concatenated uploads (minus delivery markers) reproduce the backlog exactly.
- `changes API log upload on the next request without replacing the plugin fiber` — **ported** as
  `TestChangesAPIUploadOnTheNextRequestWithoutReplacingTheFiber`: a config-only `EntryTree.Update`
  keeps the fiber identity, the disabled generation sends no field and keeps the watermark, and
  re-enabling resumes from it with the recorded feedback event.

## Not ported (not host behavior / not expressible in Go / covered elsewhere)

- `tests/upload.spec.ts` — the `expectTypeOf` assertions in `publishes raw numeric sequence fields on
  its external wire DTO` and in `requires surface placement and restricts sources to non-assistant
  surface wire events` — **not host behavior**: TypeScript type assertions with no runtime subject.
- `tests/upload.spec.ts` — `omits the field without failing the request when the next pending event
  exceeds the string limit` (the `JSON.stringify` spy) — **not expressible in Go**: the case mocks
  `JSON.stringify` to throw V8's `RangeError: Invalid string length` and counts the attempts. Go has
  no global stringifier to replace and no V8 string limit; the equivalent failure is only reachable
  through `sf.MarshalJS` errors (deviation 6), so the warning path stays untested.
- `tests/upload.spec.ts` — `uploads developer changes with their placement and source-event
  references` and `uploads Assistant provider metadata only through its embedded stream` —
  **covered elsewhere**: same wire path as the system/opaque cases, which are ported as
  `TestUploadsSystemAppendAndReplacementWithSources` and
  `TestUploadsOpaqueIgnorableEventsWithoutInterpretingMetadata`.
