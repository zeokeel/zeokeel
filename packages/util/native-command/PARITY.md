status: done

# PARITY — packages/util/native-command

DSH: `packages/util/native-command` (`@deepseek-ai/dsh-native-command` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (doc only; Go exports directly) |
| `src/runner.ts` | `runner.go`, `runner_unix.go`, `runner_windows.go` |
| `src/host-environment.ts` | `host_environment.go`, `host_environment_{unix,windows,other}.go` (`os.release()`) |
| `src/path-opener.ts` | `path_opener.go` |
| `src/file-applications.ts` | `file_applications.go` |
| `src/file-applications-linux.ts` | `file_applications_linux_desktop.go` |
| `src/file-applications-windows.ts` | `file_applications_windows_shell.go` |
| `src/desktop-entry.ts` | `desktop_entry.go` |
| `src/types.ts` | `types.go` |
| `tests/native-command.spec.ts` | `runner_test.go` (POSIX `sh` instead of `node -e`) |
| `tests/host-environment.spec.ts` | `host_environment_test.go` |
| `tests/path-opener.spec.ts` | `path_opener_test.go` (+ Node-generated `testdata/explorer-targets.json`) |
| `tests/file-applications.spec.ts` | `file_applications_test.go` |
| `tests/file-applications-linux.spec.ts` | `file_applications_linux_desktop_test.go` |
| `tests/file-applications-linux-native.spec.ts` | `file_applications_linux_native_test.go` (real GIO; handler is a shell script) |
| `tests/file-applications-windows.spec.ts` | — not ported (needs a Windows host to compile a C# handler and write HKCU associations) |

The `-linux`/`-windows` sources are renamed because Go would treat a `_linux.go`/`_windows.go`
suffix as a build constraint, while DSH runs those adapters wherever the *injected* platform says
(WSL, tests). The JXA and C# adapter sources are embedded verbatim.

## API

`RunNativeCommand`, `NativeCommandRunner`, `NativeCommandResult`, `Window` (`WindowHidden|Visible`),
`CommandError` (+ `ErrorCode(err)`), `IsWsl`, `HostEnvironmentFacts`, `CurrentPlatform`,
`Platform{Darwin,Win32,Linux}`, `CanOpenNativePath`, `NativeFileManagerOf` (DSH `nativeFileManager`),
`NativeFileManager` (`FileManagerFinder|Explorer|Directory`, `""` = null), `RevealNativePath`,
`OpenNativePath`, `OpenNativeAssociatedPath`, `OpenNativeTextFile`, `PathOpenerInternals`,
`PathOpenerRunner`, `NativeFileApplications`, `OpenNativeFileApplication`,
`NativeFileApplication`, `ParseNativeFileApplications`, `DesktopEntryFields`,
`DesktopDataDirectories`, `DesktopApplicationIcon`, `DesktopIcon`.

## Deviations

1. **AbortSignal → `context.Context`**, passed first: `(ctx, command, args, window)` and
   `(ctx, path, internals)`. Aborts reject with `context.Cause(ctx)` (DSH: the abort reason).
2. **Runner errors** are `*CommandError{Message, Code, Signal, Stdout, Stderr, Cause}` with Node's
   messages and codes: exit status (int), `ENOENT`/`EACCES`/`ENOTDIR` (`spawn <cmd> ENOENT`),
   `ABORT_ERR` (`The operation was aborted`), `ERR_CHILD_PROCESS_STDIO_MAXBUFFER` (Node's 1 MiB
   default `maxBuffer` is enforced), nil + `Signal` when killed by a signal. Abort sends SIGTERM
   (Node's `killSignal`); Go additionally stops waiting for inherited pipes 2 s after termination
   (`WaitDelay`) so a grandchild holding stdout cannot pin the call — Node would wait for `close`.
   Windows `hidden` = `HideWindow` + `CREATE_NO_WINDOW` (libuv `windowsHide`).
3. **Injected facts use zero values as "omitted"**: empty `Platform`/`OSRelease` mean the current
   host, a nil `Env` map means the process environment (an empty non-nil map is an explicit `{}`),
   a nil `Run` means `RunNativeCommand`. DSH could distinguish an explicit `osRelease: ''`.
   Environment reads keep JS semantics (`??` = presence, `||`/`Boolean` = non-empty).
4. **Explorer targets**: Node's `pathToFileURL(p, {windows: true})` is reimplemented
   (`windowsFileURL`): `win32.resolve` normalization for drive paths (with the host-separator
   trailing-slash quirk, so `C:\` → `file:///C://` on POSIX hosts as in DSH's test), UNC / `\\?\` /
   `\\?\UNC\` / `\\.\` handling, lowercase host, WHATWG dot-segment resolution, and the escape set
   Node emits; non-ASCII is left literal (DSH decodes those escapes back). Verified against a Node
   24 corpus. Not reproduced: punycode for non-ASCII UNC hosts, and resolution of *relative*
   paths against the process cwd (relative inputs are normalized as if rooted; callers pass
   absolute paths).
5. `path.extname` / `path.dirname` are ported literally (host separator rules) instead of
   `filepath.Ext`/`filepath.Dir`, which differ for dotfiles and doubled separators.
6. `nativeFileManager` is `NativeFileManagerOf` (the type already takes the name). Optional
   results (`icon`, `bundle`, `version`, file manager) use `*string` / `""` for `null`.
7. `compareVersions` mirrors `Number(segment) || 0` for decimal, `0x/0o/0b`, `Infinity`, and
   blank segments.
8. Not a plugin: no registry row.
