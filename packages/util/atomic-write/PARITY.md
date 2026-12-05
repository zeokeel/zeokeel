status: done

# PARITY — packages/util/atomic-write

DSH: `packages/util/atomic-write` (`@deepseek-ai/dsh-atomic-write` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (+ `errno.go`, `errno_unix.go`, `errno_windows.go`: Node error codes and `process.kill(pid, 0)`) |
| `tests/atomic-write.spec.ts` | `index_test.go` (every case; vi.mock → package seams) |

## On-disk protocol (identical to DSH — the two can write the same files)

- Temp sibling: `<file>.<randomBytes(6) hex>.tmp`, `O_CREAT|O_EXCL|O_WRONLY|O_TRUNC` with the caller's
  mode, then `rename` over the target; on failure the temp is removed. Parents: `mkdir -p` with
  `dirMode` (default 0o777). **No fsync** of file or directory — DSH explicitly leaves durability out
  of scope (`TODO(settings-atomic-durability)`), so neither do we.
- Windows rename retries EACCES/EBUSY/EPERM: 20 ms doubling to 200 ms, 8 retries.
- Lock: `<file>.lock` created exclusively (0o600) with `<pid>\n`; contention = EEXIST, or EPERM when
  `lstat` proves the lock exists; one unconfirmed EPERM retried on Windows. Backoff 20 → 200 ms,
  default wait 2 s, then `FileLockError` (`FILE_LOCK_TIMEOUT`, message
  `atomic-write: timed out waiting for the writer lock at <lockPath>`).
- Takeover: record must match `^\d+\n$`, PID in 1..2^31-1 and not our own, probe = ESRCH; claim file
  `<lock>.takeover-<sha256(record) hex[:16]>` (0o600, `<pid>\n`), re-read + re-probe under the claim.

## Deviations

1. `signal` → `context.Context` (first parameter); cancellation returns `context.Cause(ctx)`.
2. `waitMs` → `FileLockOptions.Wait *time.Duration` (nil = default; zero is meaningful); `WaitFor(d)`.
3. `content` is `[]byte`; `DirMode` zero means "omitted".
4. `WithFileLock` is generic (`func() (T, error)`); a lock-release failure replaces the result, as
   DSH's `finally` does.
5. Windows error codes follow libuv's `uv_translate_sys_error` (ERROR_ACCESS_DENIED → EPERM,
   SHARING/LOCK_VIOLATION → EBUSY, FILE/ALREADY_EXISTS → EEXIST); the PID probe mirrors `uv_kill(pid, 0)`.
6. "Really exited" spec spawns `true` instead of `node -e ''`.
