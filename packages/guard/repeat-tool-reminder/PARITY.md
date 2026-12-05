status: done

# PARITY — packages/guard/repeat-tool-reminder

DSH: `packages/guard/repeat-tool-reminder` (`@deepseek-ai/dsh-repeat-tool-reminder` v0.2.3-alpha.3).
Loader row `@deepseek-ai/dsh-repeat-tool-reminder` → `&Plugin{}` (name `repeat-tool-reminder`, no
inject, config schema `ConfigSchema` identical to DSH `Config`). Listens on `tools/post-execute` and
`agent/pre-step`. No service, no Remote methods.

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go` |
| `src/index.ts` | `index.go` (`Config`, `ConfigSchema`, `SourceKind`, `Apply`, `Plugin`) |
| `tests/repeat-tool-reminder.spec.ts` | `repeat_tool_reminder_test.go` (every case, see Tests) |
| `locale/*.json` | not ported (front-end metadata only) |

## Deviations

1. Chains live in a mutex-guarded `map[Agent]chain` (DSH `WeakMap`). To avoid retaining disposed agents,
   the Go port also drops an agent's chain on `agent/disposed` (Go-only listener; no behaviour change,
   since a disposed agent never calls tools again).
2. Canonicalization parses arguments with `session-format`'s JS-semantics JSON (`ParseJSON`,
   `SortedKeys` by UTF-16 code units, JS integer-key ordering, `Stringify`), so canonical strings and
   the chain key (`JSON.stringify([name, canonical])`) match DSH byte for byte. Argument previews are cut
   in UTF-16 code units; a cut inside a surrogate pair yields U+FFFD (DSH: a lone surrogate).
3. The reminder's source is an opaque `llm.MessageSource{Kind: "repeat-tool-reminder", Raw:
   {"kind","form":"notice","summary"}}` (DSH field order, no HTML escaping), the same shape
   `core/agent` uses for its `model-selection` notice.
4. Wildcards compile to Go `regexp` with DSH's escape set (`|\{}()[]^$+?.`); `*` → `.*`, anchored.

## Tests

Two Go drivers cover the spec, because DSH's cases assert at two different layers:

1. **Seam driver** (`repeat_tool_reminder_test.go`) — `internal/agenttest` stub agents: every scripted
   `toolCallResponse` is one model-direct call through the real tool pipeline with `Agent` set, every
   user prompt is a direct `agent/pre-step` dispatch (`coreagent.AgentEvents` + `coreagent.Waterfall`)
   carrying a user message, and the logged reminders are read from each result's
   `AdditionalContexts`. "Drops an agent chain on disposal" checks a fresh agent with the reused id
   and the Go-only `agent/disposed` cleanup.
2. **Loop driver** (`loop_test.go`) — the real `agentLoop` mounted through
   `packages/test-support/agent-loop-testkit` with `agent-loop-testkit.MockAdapter` (DSH's shared
   `core/agent-loop/tests/mock-adapter.ts`) and `tool-testkit`'s `DefineContentToolFixture` /
   `ExecuteToolFixture`. It covers the previously unported half of the nested-call case: the
   per-request message lists sent to the adapter
   (`adapter.requests.map(request => request.messages.filter(...))`), i.e. the reminder becomes
   visible to the model only from the next request on and the second reminder joins it — asserted
   request by request for both `composite` and `other` nested names.

Every DSH case is now covered; `## 未移植` is empty.
