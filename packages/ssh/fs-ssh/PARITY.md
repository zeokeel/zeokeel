status: done

# PARITY — packages/ssh/fs-ssh

DSH: `packages/ssh/fs-ssh` (`@deepseek-ai/dsh-fs-ssh` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-fs-ssh` (`Plugin`, name `SshFileSystem`, inject `ssh`, `sandboxPolicy`), provides
`ctx.fs` (`dshfs.Key`). Not in any bundled profile (deployments add it next to `@deepseek-ai/dsh-ssh`).

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go` |
| `src/index.ts` | `index.go` |
| `ssh/src/schemas.ts` (`infoSchema`, `pathInfoSchema`, `entriesSchema`, `writeResultSchema`, `writeBytesResultSchema`, `editResultSchema`, `deleteResultSchema`, `moveResultSchema`, `textStreamIdSchema`; deferred here by the ssh port) | `schemas.go` |
| `tests/provider.spec.ts` | `provider_test.go` (all cases) |

Real-helper coverage (remote resolve/write/read/stat/contains and a read-only denial through the Go
helper and TLS-PSK streams) lives in `packages/ssh/subprocess-ssh/helper_e2e_test.go`, which mounts
this plugin. README/locale files are documentation only.

## Deviations

1. `Connection` / `PolicySource` interfaces are the Go seam for DSH's test doubles of the `ssh` and
   `sandboxPolicy` services; `Plugin.Activate` adapts the real `*ssh.SshConnection` and
   `*sandboxpolicy.SandboxPolicyService` (`resolve()` = `Resolve(SandboxPolicyRequest{})`).
2. `fileUrl` uses a POSIX-only `pathToFileURL` (the SSH client is always POSIX), rather than the
   host-flavoured `fslocal.PathToFileURL`.
3. Optional request fields (`cwd`, `expected`) are omitted instead of sent as `undefined` — the same
   JSON on the wire. `PatchText` with nil hunks sends `[]`.
4. `StreamText` returns `iter.Seq2`; an early `break`, a failed pull or a cancelled caller sends
   `fs.streamClose` (without the caller's signal, errors ignored), as the DSH generator's `finally`.
