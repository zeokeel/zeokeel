status: done

# PARITY — packages/fs/fs-sandbox

DSH: `packages/fs/fs-sandbox` (`@deepseek-ai/dsh-fs-sandbox` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-fs-sandbox` → `Plugin` (name `SandboxedFileSystem`, inject `sandboxPolicy`, Config = fs-local's
`cwd`/`diffBasisMaxBytes`). Provides `dshfs.Key` with `*SandboxedFileSystem`, which embeds
`*fslocal.LocalFileSystem` and overrides `SandboxMode`, `WriteText`, `WriteBytes`, `EditText`, `PatchText`,
`DeleteFile`, `MoveFile`.

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go` |
| `src/index.ts` | `index.go` |
| `src/containment.ts` | `containment.go` (`IsPathUnder`, `DefaultCaseSensitive`) |
| `tests/{fs-sandbox,containment}.spec.ts` | `fs_sandbox_test.go` |

Not ported: `locale/*`, README.

## Deviations

1. `sandboxPolicy` is the real `sandboxpolicy.Key` (`*SandboxPolicyService`): the default mode is
   `DefaultMode`, an unstamped mutation resolves `Resolve(SandboxPolicyRequest{})`.
2. **Tests** mount the real sandbox-policy; the session-grant case (`registerWritableRoot`,
   `setSandboxMode`) is `TestSessionGrantsApplyUntilPluginUnloads`. Fixtures live under the package
   directory (outside temp grants).
3. Identity comparison uses `os.SameFile` (DSH: `dev`/`ino` of `stat(…, {bigint})`).
