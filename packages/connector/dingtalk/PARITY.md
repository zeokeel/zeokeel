status: done

# PARITY — packages/connector/dingtalk

DSH: `packages/connector/dingtalk` (`@deepseek-ai/dsh-dingtalk` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-dingtalk` → `Plugin` (inject `cliAccounts`, `skills`; Config `binDir`, `skillsDir`,
`releaseUrls`, `releaseTimeoutMs` with DSH's schema). `Apply(ctx, Config, *DwsReleaseManifest)` returns
`(*DwsRelease, *CliAccountHandle, error)`.

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go` |
| `src/types.ts` | `types.go` |
| `src/account.ts` | `account.go` (`CreatePerform`, profile selector `corp:user`) |
| `src/release.ts` | `release.go` (`DWS_RELEASE`, `NewDwsRelease`, Installed/Install/Prune), `link_{unix,windows}.go` |
| `src/presentation.ts` | `presentation.go` |
| `src/locales.ts` | `locales.go` (generated verbatim) |
| `src/index.ts` | `index.go` (loads `skill-filesystem` with `bundledSkillDir` = release skill root) |
| `skills/dingtalk/SKILL.md` | `skills/` (embedded) |
| `tests/*.spec.ts` | `dingtalk_test.go` (httptest release server; no vendor network) |

Not ported: `cordis.patch.yml`, `docs/*`, `icon.svg`, `locale/*` and README (front-end/npm build metadata), `tsconfig.json`. `src/locales.ts` is generated verbatim into `locales.go` (`textKeys`, `dictionaries`).

## Deviations

1. Release download uses `net/http` with per-source timeout failover, `Accept-Encoding: identity`,
   Content-Length and sha256 checks; tar.gz extraction keeps regular files and directories only.
2. The `current` link is a symlink on POSIX and a directory junction on Windows (DSH:
   `fs.symlink(..., 'junction')`). Windows creates it the way libuv's `fs__create_junction` does —
   `CreateFile` + `DeviceIoControl(FSCTL_SET_REPARSE_POINT)` with an
   `IO_REPARSE_TAG_MOUNT_POINT` buffer, `\??\` substitute name, collapsed separators — so no shell
   and no symlink privilege are involved; a relative target is refused as libuv refuses it. Failures
   are reported with Node's `fs` text, `<code>: <description>, symlink '<target>' -> '<link>'`
   (e.g. `EPERM: operation not permitted, …`), which is what DSH's warning shows, plus
   `ErrorCode()` for the Node `error.code`. `link_windows_test.go` (Windows only; this host cannot
   run it) pins the junction, the refusal, and the naming.
3. `releaseUrls` additionally rejects an empty hostname (Go URL parsing accepts `http:///x`).
4. Go idioms: errors, `context.Context` signals; `Prune` runs on a goroutine after the first refresh.
