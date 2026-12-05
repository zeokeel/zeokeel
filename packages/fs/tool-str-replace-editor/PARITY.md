status: done

# PARITY — packages/fs/tool-str-replace-editor

DSH: `packages/fs/tool-str-replace-editor` (`@deepseek-ai/dsh-tool-str-replace-editor` v0.2.3-alpha.3).
Loader row `@deepseek-ai/dsh-tool-str-replace-editor` → `&Plugin{}` (name `tool-str-replace-editor`,
inject `tools`, `fs`; `sandboxPolicy` read with `cordis.Get` when `fs.SandboxMode() != ""`). Registers
the `str_replace_editor` tool. No Remote methods.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go`, `package.go` |
| `tests/tools.spec.ts` | `tools_test.go` (all cases) |

## Deviations

1. `new_str` is an `optionalString` (absent / null / string), since a Go `*string` cannot tell an
   omitted `new_str` apart from an explicit `null` (`str_replace` rejects null but treats an omitted one as `''`).
2. `fs/write-intent` is dispatched with the `createIfAbsent` default directly through
   `ctx.WaterfallAsync` (the `fs.WriteIntent` helper's default is nil). The tool execution is the
   actor of every `fs/*` intent and `fs/observed` emission, as in DSH.
3. Directory listing order compares UTF-16 code units (JS `<`); lengths for clipping are UTF-16
   code units (`string.length`).
4. `path.isAbsolute` uses `filepath.IsAbs`, plus a leading `/` or `\` on Windows (Node win32 rule).
5. Tests override `stat`/`listDir`/`writeText`/`sandboxMode` through a wrapping test `FileSystem`
   (DSH reassigns methods on `ctx.fs`).

## Review (2026-12-03)

`src/index.ts` was compared line by line with `index.go`, and all 16 `tools.spec.ts` cases have a
Go test of the same name: registration/config, create/view/str_replace/insert output, the
absence→create recovery, literal replacement text, depth-two listing with clipping (UTF-16
boundaries, lone surrogates), empty-line/range/end-insert canonical behaviour, `old_str`-only
replacement failures and relative-path refusal, invalid command/argument refusals, the
read-before-edit policy delegation, the session sandbox policy stamping, tab preservation, the
missing `sandboxPolicy` startup error, `FS_ALREADY_EXISTS` after the absence check, backend write
failure mapping, and invalid config. No behavioural difference was found.
