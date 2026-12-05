status: done

# PARITY — packages/fs/fs-local

DSH: `packages/fs/fs-local` (`@deepseek-ai/dsh-fs-local` v0.2.3-alpha.3). Loader row
`@deepseek-ai/dsh-fs-local` → `Plugin{}` (Cordis name `LocalFileSystem`), provides `ctx.fs`
(`fs.Key`, value `*LocalFileSystem`). Config `{ cwd: string = process cwd, diffBasisMaxBytes:
number = 10 MiB }`, validated as DSH (positive safe integer ≤ 536870888, same message).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`LocalFileSystem`, `NewLocalFileSystem`, `Config`/`ConfigSchema`, `Plugin`), `package.go` |
| `src/fsio.ts` | `fsio.go` (`ResolveLocalTarget`, `LocalDisplayPath`, `ExpandHomePrefix`, `Probe`/`ProbeNoFollow`, `ListDirectory`, `ReadWholeText`, `StreamWholeText`, `ReadWholeBytes`, `ReadByteWindow`, `WriteFileAtomic`, `RemoveFile`, `ReadForEdit`, `ReadTextForDiff`, `ApplyLiteralEdit`, line-ending helpers, `FsIoInternals`) |
| `src/win32.ts` | `win32_windows.go` (`ReadFileDaclWin32`, `CopyFileDaclWin32`, `ReplaceFileWin32` via advapi32/kernel32); stubs in `stat_unix.go` |
| — | `stat.go`, `stat_{unix,linux,darwin,windows}.go` (Node BigIntStats fields, `realpath.native`, errno names, non-recursive unlink), `url.go` (`pathToFileURL`) |
| `tests/*.spec.ts` | `fs_local_test.go` |

The version token is DSH's `dev:ino:size:mtimeNs:ctimeNs`: Linux/macOS from `stat(2)` (macOS `dev`
widened from `int32` like libuv), Windows from the handle (volume serial, file index,
LastWriteTime, ChangeTime). Target keys are realpaths (`EvalSymlinks` on POSIX, which resolves `..`
physically like libc `realpath`; `GetFinalPathNameByHandleW` on Windows). Display paths keep Node's
un-normalized spelling when a `..` segment is present (Node `dirname`/`basename` are reimplemented,
since `filepath.Dir` would clean them). Text decoding is a fatal UTF-8 TextDecoder (leading BOM
consumed, invalid sequences/surrogates rejected), streamed in 64 KiB chunks across rune boundaries.

## Deviations

1. **Watching.** chokidar is replaced by `internal/fswatch` (snapshot diffing; inotify wake-ups on
   Linux, 100 ms polling elsewhere and while a root is missing). The watch arguments are DSH's
   (`depth: 0`, the parent-dir filter for files, `ignoreInitial`); readiness is the initial scan, so
   `Watch` returns synchronously after it.
2. `AbortSignal` → `context.Context`. Go reads cannot be interrupted mid-syscall; cancellation is
   checked between chunks/steps (same `FS_ABORTED` codes and messages). An aborted `Watch` returns
   `context.Cause(ctx)` (DSH: `signal.reason`).
3. `StreamText` returns its iterator immediately and fails lazily on iteration, like DSH's async
   generator (nothing is opened before the first pull).
4. Host error messages embedded in FS_IO_ERROR texts are Go's (`open /x: …`) rather than Node's
   (`ENOENT: no such file or directory, open '/x'`); codes and our own message texts are verbatim.
   Windows Win32 errors are classified with libuv's errno names (`ERROR_ACCESS_DENIED` → `EPERM`).
5. `listDir` sorts with `golang.org/x/text/collate` root collation (`localeCompare`).
6. On Windows `dev` is the 32-bit volume serial (libuv's newer `GetFileInformationByName` path may
   report the 64-bit one); the token is opaque and only compared within this process.
7. A symlink loop is ELOOP after Go's 255-link limit (libc: 40).
8. Test hooks are `FsIoInternals` funcs returning `error` (DSH: possibly-async callbacks).

## Not ported (not host behavior / not expressible in Go)

- `tests/win32.spec.ts` (koffi FFI mocks) — **covered elsewhere**: the Windows publication branches
  (DACL copy/replace, staging rename, unlink) run through the `FsIoInternals` overrides in
  `fs_local_test.go` on every OS (`TestWriteFileAtomic*`, `TestReadWholeBytes*`); the spec only
  substitutes the native module with koffi doubles, which Go does not need.
- Spec cases that need Node stream/`readFile` mocks (mid-read `AbortError` injection, shrinking/
  growing descriptor races via a mocked `FileHandle`) — **not expressible in Go**: they replace
  Node's `FileHandle`/stream objects to fail a read from the inside or to change the file between
  descriptor operations. Go reads a real `*os.File`; `read(2)` cannot be interrupted and there is no
  descriptor object to substitute, so cancellation is only observed between chunks (deviation 2) and
  a descriptor race cannot be staged deterministically. No Go test can reproduce those
  interleavings; the reachable cancelled/short-read paths are covered by the `FsIoInternals` cases.
