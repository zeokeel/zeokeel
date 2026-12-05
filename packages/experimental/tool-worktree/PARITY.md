status: done

# PARITY — packages/experimental/tool-worktree

DSH: `packages/experimental/tool-worktree` (`@deepseek-ai/dsh-experimental-tool-worktree`), an
optional bundle whose `cordis.patch.yml` inserts the rows `worktree`
(`@deepseek-ai/dsh-experimental-worktree`) and `tool-worktree`. Loader row → `&Plugin{}` (name
`tool-worktree`, inject `tools`, `worktrees`): registers `enter_worktree` and `exit_worktree`.
Tool names, descriptions, parameter schemas, output schemas (`ENTERED_SCHEMA`/`EXITED_SCHEMA`),
the `JSON.stringify(value)` text rendering, the `{ card: 'generic', title, rawInput }` call
presentation and the `ToolContextUnavailableError` texts are verbatim.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `package.go` (`PackageName`, registry row), `index.go` (`Plugin`, `Apply`, `Runtime`, `EnterArgs`, `ExitArgs`, `EnteredValue`) |
| `tests/loader-composition.spec.ts` | `loader_composition_test.go` (`TestWorktreeToolThroughRealLoaderComposition`) |
| `cordis.patch.yml` | embedded verbatim as `bundlePatch` in the composition test; the published file ships with the frontend bundle |
| `docs`, `icon.svg`, `locale`, `README*` | — (frontend/package metadata, no host behavior) |

## Deviations

1. `Apply(ctx, Runtime)` takes the narrow `Runtime` interface (`Create`/`Enter`/`Exit` of
   `*worktree.WorktreeService`) instead of reading `ctx.worktrees` inside each call; the plugin
   passes the injected service, so behavior is the same. It is the Go seam for DSH's
   `vi.spyOn(ctx.worktrees, …)`.
2. `EnterArgs`/`ExitArgs` keep the raw argument object so `presentCall` shows the arguments as
   given (`rawInput: args`), undeclared keys included, while only `name`/`from` reach the
   runtime and nothing is ever fetched — same as DSH's open parameter object.
3. The result value of `enter_worktree` is one struct `{path, branch?, baseCommit?, repositoryRoot,
   created}`; field order matches DSH's spread order for both the entered (`branch` absent on a
   detached HEAD) and the created shape, so the rendered JSON text is identical.
4. Composition test: rows are mounted with `third_party/loader` (`Start` + `Mount`) instead of a
   `cordis:include` of a written `cordis.yml`; the base rows are the DSH module list and the last
   rows are parsed from the verbatim bundle patch. Git runs for real in a temporary repository.
   The two `vi.spyOn` assertions (a non-`WORKTREE_NOT_FOUND` lookup failure is reported and does
   not create; a call without name creates once) run after the row's disposal check, against the
   tools mounted again over a recording wrapper of the same service — the DSH order checks
   disposal last; the assertions themselves are unchanged.

## Not ported

无。宿主侧唯一的 spec（`tests/loader-composition.spec.ts`）全部断言已移植；其余文件是前端/包元数据。
