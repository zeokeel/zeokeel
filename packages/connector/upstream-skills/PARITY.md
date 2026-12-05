status: done

# PARITY — packages/connector/upstream-skills

DSH: `packages/connector/upstream-skills` (`@deepseek-ai/dsh-upstream-skills` v0.2.3-alpha.3). Loader row
(base bundle, id `upstream-skills`) → `Plugin{}` (inject `skills`; Config `{skillsUrls: HTTPS prefixes,
min 1, default ['https://codeload.github.com'], skillsTimeoutMs: natural 1..MAX_TIMER_DELAY_MS = 120000}`),
service `upstreamSkills` (`Key`, `*UpstreamSkills`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`UpstreamSkills.Register`, `UpstreamSkillsHandle`, provider) |
| `src/archive.ts` | `archive.go` (`ReadArchive`, `DigestFiles`, `WriteFiles`, `ArchiveURL`, `FetchArchive`, `DownloadSkillSet`) |
| `src/types.ts` | `types.go` |
| `tests/harness.ts` | `harness_test.go` |
| `tests/archive.spec.ts` | `archive_test.go` (every case) |
| `tests/service.spec.ts` | `service_test.go` (Config, configured dir, entry validation, download/list, failover, digest refusal, shared wait + abort, duplicate + withdrawal, profile pins) |

## Deviations

1. Tar reading uses Go `archive/tar` + `compress/gzip` instead of node-tar; type names in messages
   are node-tar's (`SymbolicLink`, `Link`, ...). PAX/GNU long-name headers are consumed by the Go
   reader and never appear as entries.
2. `Register(ctx, registration)` takes the calling plugin's context (DSH: caller-bound `this.ctx`)
   and returns `(*UpstreamSkillsHandle, error)`; `Install(signal)` takes a `context.Context` and
   returns the signal's cause on abort.
3. Warnings are logged as `logger.Warn(message, {error})`.
4. Not ported from the spec: the fs-mock cases (rename races, undeletable pins, `readdir` call
   counting) that depend on vitest module mocking.
