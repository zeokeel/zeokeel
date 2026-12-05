status: done

Ported from DSH packages/skill/skill-filesystem (src/index.ts → index.go +
watch.go; tests/skill-filesystem.spec.ts and skill-filesystem-watcher.spec.ts →
skill_filesystem_test.go, the behavioural cases; the watcher spec's chokidar
mock/race cases are covered by the real-watcher tests and -race). Locale
files are README translations only (not ported).

Loader row `@deepseek-ai/dsh-skill-filesystem` (plugin `skill-filesystem`,
inject `skills`). Ranks, roots, warnings and frontmatter rules are verbatim.

## 偏差
- chokidar → internal/fswatch (depth 1, followSymlinks, usePolling, interval,
  awaitWriteFinish stability). chokidar `atomic: true` (unlink+add folding) is
  not reproduced; the extra events only cause an extra invalidation.
- Node `watchFile` for a missing root's ancestor → a stat-poll goroutine at
  `watchPollIntervalMs` comparing exists/mode/size/mtime.
- Promise concurrency → goroutines; DSH's `opening` promise is a per-root
  mutex; the queued-microtask invalidation coalescing is an atomic flag plus a
  goroutine. `Dispose()` blocks until watchers and scheduled tasks settle.
- `fs/observed` actor: DSH reads `actor.name`; Go reads the `MutationActor`
  interface (`ToolName() string`) — the tool-execution actor must implement it.
- YAML via yaml.v3 (`yaml` package in DSH): non-string mapping keys are
  stringified; parse errors render as `YAMLParseError: <yaml.v3 message>`.
- Native (trusted-host / no `ctx.fs`) reads decode invalid UTF-8 to U+FFFD
  like Node's `readFile(..., 'utf8')`; Node error texts are Go's
  (`Error: <os error>`).
- `bundledSkillDir` presence is `*string`; env `DSH_BUNDLED_SKILL_DIR` kept
  (only the home root is rebranded per PORTING.md).
