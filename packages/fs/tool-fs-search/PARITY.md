status: done

# PARITY — packages/fs/tool-fs-search

DSH: `packages/fs/tool-fs-search` (`@deepseek-ai/dsh-tool-fs-search` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-tool-fs-search` → `&Plugin{}` (name `tool-fs-search`, inject `tools`,
`systemPrompt`, `subprocess`, `workingDirectory`; `spillStore` optional via `cordis.Get`). Registers
`glob` and `grep` with guidance sections `TOOL_GLOB` / `TOOL_GREP` and two `tools/post-execute`
spill listeners. No Remote methods.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go`, `package.go` |
| `src/search-core.ts` | `search_core.go` |
| `src/glob.ts` | `glob.go` |
| `src/grep.ts` | `grep.go` |
| `src/presentation.ts` | `presentation.go` |
| `src/direct-call.ts` | `direct_call.go` |
| `src/ripgrep.d.ts` | — (type declaration only) |
| `tests/tools.spec.ts`, `tests/rg-path.spec.ts` | `tools_test.go`, `harness_test.go` |
| `tests/presentation.spec.ts`, `tests/presentation-retention.spec.ts` | `presentation_test.go` |
| `tests/integration.spec.ts`, `tests/load-path.spec.ts` | `integration_test.go` |
| `tests/glob-native.perf.ts` | not ported (benchmark only) |

## Deviations

1. **ripgrep location** is `packages/util/ripgrep`'s rule: a `-rg` sidecar beside the executable,
   else `rg` on `PATH` (DSH: the packaged `@vscode/ripgrep`). With neither, each call fails
   `SEARCH_FAILED` ("could not start its search command"), as DSH's rg-path spec requires.
   Integration tests run only with a real `rg`; otherwise `TestMain` puts a placeholder `rg` on PATH
   so the fake-subprocess suite can still check argv exactly, and the integration cases skip.
   Verified locally against ripgrep 14.1.1 (all integration cases pass).
2. `RunRipgrep` takes the subprocess runtime and working-directory service explicitly instead of
   `ctx`. The unexported `activate` takes the working directory as an interface, so the tests use
   DSH's `provideWorkingDirectoryFixture` semantics (header cwd, else process cwd, no validation).
   `TestLoadPathBootsOverRealServices` mounts the real Loader row over the real
   working-directory and local subprocess services.
3. A panicking spawn is recovered and treated like a synchronous launch failure.
4. `searchMetaMaxBytes` measures the payload as `JSON.stringify` would: no HTML escaping, and
   U+2028/U+2029 counted as raw characters rather than Go's ` ` escapes. `detachText` becomes `strings.Clone`
   (Go substrings also pin the whole stdout).
5. The cap fields are `float64` and are checked as positive integers, as DSH does.
6. In the parent-token test, a captured token from a real execution stands in for DSH's `Symbol('run_code')`, because
   the name `run_code` is reserved in the Go tools service.

## Review (2026-12-03)

Every source file was compared with its DSH counterpart and every spec case has a Go test:
`tools.spec.ts` → `tools_test.go` (argv, exit classification, spill, sampling, formatting,
presentation, guidance), `rg-path.spec.ts` → `TestResolutionFailureIsAPerCallSearchFailed` plus
`TestMain`'s placeholder `rg`, `presentation.spec.ts` → `presentation_test.go`,
`presentation-retention.spec.ts` → `TestGlobSearchMetaDropsTheStdoutStringBehindItsPaths`,
`integration.spec.ts` → `integration_test.go` (real subprocess + real ripgrep 14.1.1 on this
machine; skipped when `rg` is not a real ripgrep, HANDOFF §7 D23), `load-path.spec.ts` →
`TestLoadPathBootsOverRealServices`. `glob-native.perf.ts` is a benchmark and is not ported.

No behavioural difference was found: the `rg --files` / `rg --json` argv vectors (including the
pair of negated VCS globs and the `--` guard), `--json` record parsing (the non-UTF-8 `bytes`
placeholder and CRLF stripping), exit-1-is-an-empty-search, stderr classification
(`SEARCH_INVALID_PATTERN` vs `SEARCH_FAILED`), the raw-output overflow texts, cross-directory
sampling, the serialized-meta byte cap, and every truncation footer match DSH.
