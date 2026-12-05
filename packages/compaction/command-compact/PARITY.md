status: done

# PARITY — packages/compaction/command-compact

DSH: `packages/compaction/command-compact` (`@deepseek-ai/dsh-command-compact` v0.2.3-alpha.3).
Loader row → `&Plugin{}` (name `command-compact`, inject `commands`, `compaction`): registers the
argument-free `/compact` command (definition id `@deepseek-ai/dsh-command-compact`) that calls
`compaction.CompactNow` and maps `ManualCompactionError` codes to the DSH texts.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`Plugin`, `ManualCompactAgent`), `package.go` |
| `tests/command-compact.spec.ts` | `command_compact_test.go` |
| `tests/loader-composition.spec.ts` | `command_compact_test.go` (registration/dispose; the Loader `unwrapExports` export-shape check and the YAML Include composition have no Go counterpart) |

## Deviations

1. **Agent → compaction capability.** DSH passes the Agent itself to `compactNow`; Go builds a
   `compaction.ManualCompactAgentContext` (`ManualCompactAgent`): the session, the provider/model
   read from `agent.Options()` at call time, and `agent.RunMaintenance`.
2. **Drain.** DSH collects in-flight handler promises and awaits them in a yielded disposer;
   Go tracks running handlers with a WaitGroup and waits in a fiber effect registered before
   the command, so teardown unregisters `/compact` first and then waits for running handlers.
3. The `assertNever` backstop panics (an unknown code is a programming error).
4. Token counts are formatted like JS `String(n)` (`sf.FormatNumber`).

## Composition

The row is a preset child (`compaction` group of every shipped preset) and needs a `compaction`
backend (`@deepseek-ai/dsh-compaction-basic`), which is not ported yet. It is therefore not linked
into `apps/cli/plugins.go` and stays unlinked until `compaction-basic` is ported; link both in the
same change.
