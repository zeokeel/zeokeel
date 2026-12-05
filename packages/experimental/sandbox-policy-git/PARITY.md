status: done

# PARITY — packages/experimental/sandbox-policy-git

DSH: `packages/experimental/sandbox-policy-git` (`@deepseek-ai/dsh-sandbox-policy-git`). Loader
row → `&Plugin{}` (name `sandbox-policy-git`, inject `fs`, `sandboxPolicy`, `workingDirectory`).
It grants each Session that works in a linked Git worktree write access to the Git directory the
worktree shares with its repository, through `sandboxPolicy.RegisterWritableRoot`; the grant
follows the Session's directory (`agent/created`, the `working-directory/access` waterfall, the
prepended `workspace-root/change` Session event, `agent/disposed`) and is never stored. Windows
registers nothing. Log texts (`sandbox-policy-git: could not read the Git layout of …`,
`sandbox-policy-git: could not register …`) are verbatim, including `JSON.stringify` quoting and
`String(error)` rendering.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `package.go` (`PackageName`, registry row), `index.go` (`Plugin`, grant bookkeeping) |
| `src/linked-worktree.ts` | `linked_worktree.go` (`FindLinkedWorktree`, `DirectoryAt`, `Within`, `LinkedWorktree`, `PointerBytes`) |
| `tests/harness.ts` | `harness_test.go` |
| `tests/linked-worktree.spec.ts` | `linked_worktree_test.go` (every case, plus a Go-only grammar test of the `gitdir:` line) |
| `tests/grants.spec.ts` | `grants_test.go` (every case) |
| `tests/sandbox.spec.ts` | `sandbox_test.go` (every case; skipped where the local sandbox is unavailable, as DSH `skipIf`) |

## Deviations

1. Test seams: `registerWritableRoot` (a package variable holding the method value) and
   `beforeCommit` (a hook between a settled read and its commit) replace DSH's
   `vi.spyOn(ctx.sandboxPolicy, 'registerWritableRoot')` and the promise-ordering the DSH cases
   use to interleave an unload; production values are the real method and nil.
2. DSH's `WeakMap<Session>`/`WeakSet<Agent>` are maps keyed by `weak.Pointer`, pruned when an
   Agent is disposed, so a disposed Session or Agent is not kept alive — same observable effect.
3. `AbortSignal.any([lifetime, caller])` is a context derived from the caller with the plugin
   lifetime joined through `context.AfterFunc` (checked synchronously as well), so a cancellation
   from either side is visible at once, as in DSH.
4. The unload waits for in-flight reads with a counter and `sync.Cond` instead of awaiting the
   set of pending promises; reads already settled still commit nothing after the unload began.
5. `sandbox_test.go` writes files with a `sh -c 'printf …'` one-liner where DSH ran a Node
   one-liner; the confinement under test is the same.
6. `linked_worktree.go` reproduces the DSH regular expression `/^gitdir:[ \t]*(.+?)[ \t\r]*$/m`
   and JavaScript line terminators and whitespace by hand, and decodes the pointer files with
   WHATWG lossy UTF-8 (BOM dropped), so the pointer grammar matches DSH byte for byte.

## Not ported

无。
