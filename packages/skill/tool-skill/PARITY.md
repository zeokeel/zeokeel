status: done

# PARITY — packages/skill/tool-skill

DSH: `packages/skill/tool-skill` (`@deepseek-ai/dsh-tool-skill` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-tool-skill` → `&Plugin{}` (name `tool-skill`, inject `agents`, `tools`, `skills`,
`workingDirectory`). Registers the `skill` tool and two `agent/pre-step` listeners (user `/name`
invocation injection, then the durable `skill-catalog` publication). No Remote methods.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go`, `package.go` |
| `tests/tool-skill.spec.ts` | `tool_skill_test.go` (all cases but one, see below) |

## Deviations

1. Message sources for `skill-catalog` / `skill-invocation` ride `llm.MessageSource.Raw`, encoded in DSH
   literal field order (`kind, form, update?, entries, incomplete?`) without HTML escaping.
2. `SKILL_GESTURE` (`(^|\s)\/name(?=\s|$)`, JS `\s`) is an explicit scanner (`gestureNames`) because RE2
   has no lookahead; it is equivalent because backtracking the name group can never satisfy the lookahead.
3. `catalogDescription` collapses JS `\s` runs and truncates by UTF-16 code units like DSH; when the cut
   would split a surrogate pair, the high surrogate is dropped (Go strings cannot hold a lone surrogate).
4. The catalog digest uses `JSON.stringify`-compatible string quoting; it is only compared in-process.
5. Signal checks (`signal.throwIfAborted()`) return `context.Cause` of the listener context.
6. The resource base is copied as `skill.SkillResourceBase` (fields with `omitempty`), not as an open
   object spread: an unknown kind with no other fields still fails `INVALID_TOOL_OUTPUT` at
   `value.resourceBase` as in DSH.

## Not ported (not host behavior / not expressible in Go)

- `tests/tool-skill.spec.ts` — `rejects a missing event below the current Session length` —
  **not expressible in Go**: the case replaces the `session.eventAt` method on the Session instance
  (`vi.spyOn`) so a lookup below the current length returns nothing. Go `*session.Session` methods
  cannot be replaced and `EventAt` is total below `Seq()`, so the branch it targets
  (`catalogHistory`'s "skill catalog cannot read seq %d below the current Session length") is
  unreachable; the surrounding malformed-history behaviour is covered by
  `TestTreatsAMalformedDurableCatalogAsUnrecognizableInsteadOfFailingTheStep`.
- The DSH stub agents' fake `workingDirectory` (returns `header.cwd` without I/O) — **not a host
  behaviour**; the Go tests mount the real `working-directory` service instead, so `/workspace`-style
  paths are real temp directories.
