status: done

# PARITY — packages/context/agent-instructions

DSH: `packages/context/agent-instructions` (`@deepseek-ai/dsh-agent-instructions` v0.2.3-alpha.3).
Loader row `@deepseek-ai/dsh-agent-instructions` → `&Plugin{}` (name `agent-instructions`, inject
`agents`, `workingDirectory`; optional `fs`). Config (Schemastery, same shape as DSH):
`projectRootMarkers` (default `['.git']`), `maxBytes` (required), `maxSourceBytes` (step 1, min 1,
default 1048576), `instructionFileCandidates` (default `AGENTS.md`, `CLAUDE.md`),
`localInstructionFileCandidates` (default `AGENTS.local.md`, `CLAUDE.local.md`).
Listeners: `agent/pre-step` (waterfall, not prepended), `tools/result`, `session/event` (`step/end`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`Plugin`, `Inject`, compose / inbox sync / projection queue), `package.go` |
| `src/config.ts` | `config.go` (`Config` schema, `PluginConfig`, `ResolveConfig`, `ResolveDiscoveryConfig`, `WorkspaceBaselineIdentity`) |
| `src/digest.ts` | `digest.go` (`InstructionContentSha1`, `TrimmedInstructionDigest`) |
| `src/files.ts` | `files.go` (discovery, `FindProjectRoot`, `AncestorChain`, `DescendantDirsBetween`, `LoadBaselineInstructions(Set)`, `ProbeScopeInstruction`, `ReadScopeInstruction`, `DedupInstructionFilesByCandidateGroup`) |
| `src/render.ts` | `render.go` (`RenderAgentInstructions(Set)`, `RenderInstructionChanges`, scope keys) |
| `src/state.ts` | `state.go` (`AgentInstructionSource`, `InstructionVersionCache`, `BaselineInstructionStateOf`, `ReconcileInstructionContext`, `ApplyInstructionVersionUpdates`) |
| `tests/agent-instructions.spec.ts` | `render_test.go`, `files_test.go`, `plugin_test.go`, `config_test.go` |
| | `harness_test.go` (stub Agents over real Sessions, recording provider), `resume_harness_test.go` (durable inbox + resumed Agents) |
| | `loop_test.go` (session recovery, plugin reload, compaction re-arm, inbox settling), `pipeline_test.go` (real tool pipeline + `tools/post-execute`), `reconcile_test.go` / `reconcile_resume_test.go` (baseline reconciliation across configs and resumes), `nested_test.go` (nested sibling scopes) |

## Ported specs

`tests/agent-instructions.spec.ts` — **every case**. Grouped by the spec's describes:

- **Discovery** (§`workspace context instruction discovery`): every case (two POSIX permission
  cases skip when running as root; the no-marker case passes an absent marker name, because
  `t.TempDir()` may live inside a checkout whose `.git` would otherwise be found above the fixture).
- **Rendering** (§`workspace context rendering`): every case, exact texts and byte counts.
- **Request injection** (§`workspace context request injection`): baseline through durable history,
  single commit, resume retention (also with an unavailable source and a budget-omitted file),
  session recovery of an inserted-but-unadmitted baseline and its offline replacement, the
  "does not requeue recovered workspace contexts" table (budget disabled / provider missing),
  stale row home, rejected step, prompt-adjacent folding, offline edit replacement, independent
  pre-step contribution, replacement/removal after a later touch, user-global and harness/shared
  dedup, provider reads (provider-only files, size cap before read, streamed cap, abort of an
  in-flight stream, non-file / unstattable / unreadable siblings, marker lookup failure), disabled
  budget, no files, custom home label, listener cleanup on dispose, no repeated candidate probe,
  the `agents-global`-named project directory, multi-session cwd isolation, and the shared-agents
  group cases (changed / removed / promoted / delta rendering, cold groups, retained-budget
  removal, precedence changes, tombstones, superseding an incompatible baseline, the duplicate
  cache and promotion tables, and `AgentInstructions`'s baseline reconciliation across resumes).
- **Dynamic nested context** (§`dynamic nested workspace context injection`): every case — attach
  after a descendant touch, base + local overlay, no re-attach, version fast path and re-read,
  per-session cache isolation, remove / tombstone / reload, unavailable scope (no removal),
  ignored results (failed, aborted, agentless, malformed args, non-file tool), deferral until
  `step/end` incl. nested executions merged into their parent token, closed-step history,
  notice-only retry, concurrent results merge, reusable duplicate context, version cache
  create/release, sibling-scope reconciliation and dedup, resumed nested history, markdown-heading
  and spoofed-metadata resistance, omitted nested files, absolute touched paths, unreadable nested
  files, and the `tools/post-execute` cases (downstream canonical value replacement, downstream and
  outer `block`, nested result independent of a blocked composite, a sibling aborting the step
  through a real AgentLoop, a projection that outlives the tool signal, a failing projection that
  warns).
- **Inbox synchronization** (§`workspace context inbox synchronization`): every case — reusable
  desired context, the one-byte budget hold-back, same-scope settlement against files, a completed
  projection surviving an aborted pre-step, concurrent final results, a recovered pending context
  merged with a fresh touched scope, and the offline correction entering right after its claimed
  stale context.
- Go-only: Schemastery `toJSON` shape, baseline identity bytes, WHATWG UTF-8 decoding, and one
  end-to-end case through the real tool pipeline + tool-fs `read` + working-directory service.

## Deviations

1. **Home labels.** `$DSH_HOME` / `~/.dsh` are `$ZEOKEEL_HOME` / `~/.zeokeel` (util/home-paths
   product deviation); `$DSH_AGENTS_HOME` / `~/.agents` are unchanged. Render tests use
   `~/.zeokeel/AGENTS.md`; DSH expectations that depend on its length are shifted by the 4-byte
   difference (documented inline as `d`).
2. **Concurrency.** DSH promise chains become per-agent goroutine chains (`queueProjection`); one
   composition per Session runs at a time (a mutex held across compose + inbox sync), which DSH
   gets from single-threaded `await` ordering. Dispose aborts the lifecycle and waits for running
   projections. Per-Session state is dropped on `session/disposed` (DSH WeakMaps).
3. **Working directory.** `Plugin.Ensure` is an optional seam standing in for DSH's
   `provideWorkingDirectoryFixture`; nil (the Loader row) uses `ctx.workingDirectory.Ensure`.
4. **Types.** `undefined` → nil slices / pointers / `""` (`Digest`, `Version`, `BaselineIdentity`).
   `RenderedAgentInstructions.Omitted` is `[]InstructionFile` (DSH returns the loaded files, with
   content, when the budget is disabled). Option bags are structs (`DiscoverOptions`,
   `LoadOptions`, `ReconcileOptions`); `signal` is a `context.Context`.
5. **Host reads** (no provider) read the file and decode WHATWG UTF-8 (one U+FFFD per maximal
   invalid subpart, as Node's stream decoder); the source cap is checked on raw bytes first (a
   decoded string is never shorter) and again on the decoded length.
6. The durable source JSON keeps DSH field order (`kind, form, baseline?, baselineIdentity?,
   changes`) without HTML escaping; `sameContextPayload` compares content JSON and the decoded
   source value (`isDeepStrictEqual`).
7. A missing `maxBytes` fails activation; the kernel reports `invalid config`, Schemastery's
   message names `$.maxBytes`.
8. **Test fixtures.** The spec builds its fixtures with the agent-loop testkit (`stubAgent(root,
   snapshotEvents)`, `claimInbox`, `agentEvents(...).serial('agent/created', …)`). The Go tests keep
   stub Agents over real Sessions but make their inbox durable (`resume_harness_test.go`): every
   mutation also logs the same `agent/inbox/spliced` event the production driver writes, and a
   resumed Agent's pending input is rebuilt by the production inbox projection
   (`agentloop.InboxProjectionDefinition`) over that log. Recovery therefore replays the same
   durable record a real loader/profile recovery would, without standing up a persistence backend
   per case. The plugin has no `agent/created` listener (DSH's `src/index.ts` registers
   `session/event`, `agent/pre-step`, `tools/result` only), so the spec's resume announcement is
   ordering noise; the resume cases assert its effects.
9. **Live-model case.** `tests/agent-instructions.e2e.ts` needs a real DeepSeek model and is kept
   in the table below (HANDOFF §7 D13); the same wiring is exercised with a scripted adapter by
   `TestProjectsFileResultWhenLaterSiblingAbortsTheStep`, which runs a real `AgentLoop`.

## Not ported

| DSH spec | Reason |
| --- | --- |
| `tests/agent-instructions.e2e.ts` | 需真实模型（D13）: a live DeepSeek model and a real agent loop. Runs only when `DEEPSEEK_API_KEY` exists; the same mounting is covered with the scripted adapter (`TestProjectsFileResultWhenLaterSiblingAbortsTheStep`). |

## Not ported (not host behavior / not expressible in Go)

- "has the namespace-plugin export shape" — **not a host behaviour**: it asserts the shape of the
  package's exported namespace object, which Go expresses with `Plugin`/`package.go` instead.
- `vi.doMock('node:os')` module-isolation mechanics — **not expressible in Go**: the cases replace
  the `node:os` module to steer `os.homedir()`. Go has no module-mocking layer; the label cases are
  covered by pointing `$HOME` at a fixture.
- `locale/*.json` (only `meta.title`/`meta.description`) — **not a host behaviour**; served from the
  npm build.