status: done

# PARITY — packages/sandbox/sandbox-local

DSH: `packages/sandbox/sandbox-local` (`@deepseek-ai/dsh-sandbox-local` v0.2.3-alpha.3) plus the
`landlock-run` launcher of `native/system/packages/entry` (`@deepseek-ai/node-addon-system`).
Loader row: profile `bundle/base` id `sandbox` → registry name `@deepseek-ai/dsh-sandbox-local`
(plugin `LocalSandboxProvider`, provides `ctx.sandbox`). Blank-imported in `apps/cli/plugins.go`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `package.go`, `index.go` |
| `src/profiles.ts` | `profiles.go` |
| `native/system/packages/entry/src/index.ts` (launcherPath, grantArgs, probe) | `landlock_run.go` |
| `native/system/packages/entry/src/main.c` (the C launcher) | `landlock_main.go`, `landlock_run_linux.go`, `landlock_run_other.go`, `strerror.go`, `hidden.go` |
| `tests/local.spec.ts` | `local_test.go`, `main_test.go` |
| `tests/bwrap.e2e.ts`, `tests/landlock.e2e.ts`, `tests/extra-roots.ts` | `e2e_linux_test.go` (real runs); shared helpers + `extra-roots.ts` in `e2e_unix_test.go` |
| — (Go-only golden) | `dsh_golden_linux_test.go`, `testdata/dsh-golden.json`, `tools/dshgolden/sandbox-local.mjs` |
| `tests/acl-grants.spec.ts` | — not ported (Windows ACL mocks; see 7) |
| `tests/seatbelt.e2e.ts` | `e2e_darwin_test.go` `TestSeatbeltE2E` (all 8 cases; real `sandbox-exec`; runs on the manual `macos-parity` workflow) |
| `tests/packed-*.ts` | — not applicable (npm packaging) |

## Hidden subcommands (reserved argv[1])

The C launcher and the Windows ACL runner are not separate binaries. The ZeoKeel executable runs
them when `argv[1]` is a reserved name; `apps/cli/main.go` `Run` calls `sandboxlocal.HiddenCommand`
first:

- `__dsh-landlock-run [--ro P]... [--rw P]... -- argv...` / `--probe` — `LandlockRunMain`, a
  byte-for-byte port of `main.c`: same grammar, `landlock-run: ` diagnostics, exit 125 on launcher
  failure, Landlock ABI probing, `PR_SET_NO_NEW_PRIVS`, `landlock_restrict_self` on a locked OS
  thread, then `execve` with musl `execvp` PATH semantics (the domain survives exec).
- `__dsh-windows-acl-run ...` — `sandboxwindowsacl.RunnerMain` (exit 127, `windows-acl-run: `).

`LauncherPath()` is therefore `[os.Executable(), "__dsh-landlock-run"]` and
`Internals.LandlockLauncher` is a `[]string` prefix (DSH: one path string). The Windows runner
invocation is `[exe, "__dsh-windows-acl-run"]` instead of `node runner.js`; DSH's
`windowsAclRunnerEntry` / tsx-loader tests do not apply.

## Golden check against DSH

`tools/dshgolden/sandbox-local.mjs` runs the **published** npm libs (cordis, dsh-sandbox-local, and
the prebuilt static `landlock-run` of node-addon-system-linux-x64) and records:
the launcher CLI matrix (15 argv cases → exact status/stdout/stderr) and 15 scenarios × {bwrap,
landlock} rungs (confine() argv, enforcement, denial signatures, runner rules, real run status,
stdout/stderr, file effects, net/pid namespace vs host). `dsh_golden_linux_test.go` replays it
against the Go launcher and provider; all match. Namespace inode values are compared only as
"same as host".

Observed DSH behaviour the port keeps: the sandbox layer does **not** deny network (same net
namespace as the host) and does **not** scrub env (`DSH_*`, `*TOKEN` pass through); bwrap gets a
private PID namespace and ephemeral `/tmp`, Landlock neither.

## Escape / privilege battery (`escape_linux_test.go`, real bwrap + Landlock)

The "sandbox first priority" boundary suite. Every case asserts the deny side of a real host
effect (and, where the kernel speaks it, the advertised denial dialect); every rung in `rungs` is
skipped only when the host cannot run it.

| Test | Covers |
| --- | --- |
| `TestEscapeWritePointsCreateNothing` | creating files outside every grant (`/etc`, `/usr/local/bin`, `/root`, `/var/spool/cron`, `/sys/kernel`, `/proc/sys/kernel`, `$HOME`), both modes, both rungs: nothing materializes |
| `TestEscapeMutatingAnOutsideFile` | overwrite / append / truncate / remove / rename of an outside file, and `mv` into the workspace (the copy is a read; the outside rename must fail) |
| `TestEscapeSymlinks` | directory/file links, link to `/`, dangling links, relative chains, deep links, `..` traversal built by the confined command; unlinking a link inside the workspace stays allowed |
| `TestEscapeSymlinkedWorkspaceRoot` | the root is canonicalized at `Confine` time: the wrap never carries the symlink spelling, the write lands in the physical root, and the tree beside it stays closed |
| `TestEscapeMountPoints` | tmpfs over `/etc` (namespace-local or refused — host file byte-identical), bind mount of the forbidden tree over a workspace directory, `/proc/{1,self}/root` magic links, block-device write-opens |
| `TestEscapeHardLinkAliasing` | linking an outside inode into the workspace (the alias would launder later writes); outside inode must not appear under the grant |
| `TestEscapeNoAmbientDescriptorLeak` | the wrap spawns with stdio only: no descriptor 3..9 is inherited; a deliberately injected descriptor keeps its rights (documented seam obligation) |
| `TestEscapeDescriptorReopenByPath` | `/proc/self/fd/N` re-open of an outside descriptor: Landlock denies the path spelling; bwrap follows the already-open file (rung difference) |
| `TestEscapeEnvironmentAndPath` | env is not scrubbed (DSH parity pinned), and `PATH` injection, `BASH_ENV`, and an inherited `TMPDIR` cannot buy a write outside the grants |
| `TestEscapeNestedSandbox`, `TestNestedBwrapStaysConfinedByItsOwnProfile` | nested launcher with `--ro / --rw /`, nested bwrap under each rung, bwrap-in-bwrap: nesting only narrows; `NoNewPrivs: 1` inside |
| `TestSandboxProcDevAndNetworkViews` | bwrap: private PID namespace + fresh procfs (`/proc/1` is not host init) + ephemeral `/dev`; Landlock: host namespaces; **network is not isolated on either rung by design** (asserted: no `--unshare-net`, same netns) |
| `TestSandboxDenyRulePrecedence` | read-only grants nothing at all (extra roots included) and never reaches the wrap; duplicate/nested roots collapse to one grant; `/dev/null` stays the one writable sink |
| `TestSandboxEscapeErrorCodesAndTexts` | `SANDBOX_INVALID_ROOT` + DSH text for a missing / regular-file / relative extra root; a grant root deleted between confine and spawn fails closed as a **runner failure** (Landlock: exit 125 + `landlock-run: cannot open rule path: …`), never as a denial and never unconfined |
| `TestLandlockMetadataWritesOutsideVocabulary` | the documented, DSH-shared gap: Landlock has no metadata access right (≤ ABI 6), so a **root** child can `chmod`/`chown`/`utimes` outside the grants while the content write stays denied |

Two limits are **pinned, not fixed**, because DSH ships the identical launcher and the divergence
would break 1:1 (D1). They matter only when the harness itself runs as root, which is why CI runs
the permission cases as a non-root user:

1. **Landlock metadata effects.** Landlock's ruleset vocabulary has no `chmod`/`chown`/`utimes`
   (and no `mount`) right, so as root a confined child can change metadata outside the granted
   roots (`TestLandlockMetadataWritesOutsideVocabulary`). Bytes never move; bwrap refuses the same
   operations (EROFS). Mitigation is operational: do not run ZeoKeel as root, and prefer the bwrap
   rung where it is usable (the Linux chain already does).
2. **Descriptor rights travel with the descriptor.** An fd opened O_RDWR by the parent and passed
   through the spawn seam stays writable under both rungs (`/proc/self/fd/N` re-open additionally
   works on bwrap). The seam never passes one — `TestEscapeNoAmbientDescriptorLeak` pins that.

Dialect gap (also DSH-shared, pinned by `TestEscapeHardLinkAliasing`): a cross-grant hard link is
refused with the kernel's `Invalid cross-device link` (EXDEV) on **both** rungs, which is not in
`denialSignatures` (`read-only file system` / `permission denied`). A consumer classifying denials
by signature sees this one as a generic command failure — same in DSH, so it stays.

## Deviations

1. Hidden subcommands replace the shipped launcher / node runner (above).
2. `strerror` text: musl's table (the DSH binary is static musl) for the errnos the launcher can
   report, Go's text capitalised otherwise.
3. Errors are returned, not thrown; spawn facts come from Go errors (see the sandbox seam).
4. `probeTimeoutMs` kill uses SIGTERM (Windows: Kill) with a 1 s `WaitDelay`.
5. Volatile config hot-update without remount is a Loader limitation (not used by this package's
   non-volatile config).
6. Off Linux, the Landlock rung fails closed (`landlock_run_other.go`); Seatbelt and Windows ACL
   paths are `GOOS=darwin|windows go vet` / `go test -c` clean but not run here.
7. `acl-grants.spec.ts` (grant reuse, SID/temp-capability lifecycle, cleanup aggregation under
   mocked `dsh-sandbox-windows-acl`) is not ported; the off-Windows preparation failure
   (`SANDBOX_INVALID_TEMP_ROOT`) and the runner's exit-127 usage path are.
