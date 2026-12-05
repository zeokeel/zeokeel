status: done

# PARITY — packages/fs/fs

DSH: `packages/fs/fs` (`@deepseek-ai/dsh-fs` v0.2.3-alpha.3). Seam only — no Loader row.
Service key: `fs.Key` (`ctx.fs`, interface `FileSystem`); event names `fs/write-intent`,
`fs/edit-intent`, `fs/delete-intent`, `fs/observed`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `package.go`, `index.go` |
| `src/types.ts` | `types.go` |
| `src/errno.ts` | `errno.go` |
| `tests/errno.spec.ts`, `tests/service.spec.ts` | `fs_test.go` |

## Deviations

1. The abstract class becomes the `FileSystem` interface plus an embeddable `BaseFileSystem`
   carrying DSH's default method bodies (Watch rejects `FS_IO_ERROR`, no sandbox mode, no host
   mapping, `WriteBytes` rejects with "This filesystem provider cannot write bytes.").
2. Methods take `context.Context` first (replaces `AbortSignal`); optional arguments are pointers
   (nil = omitted). Async iterables become `iter.Seq2[string, error]` (`TextStream`).
3. `FsErrorFromErrno` accepts Go errors: `syscall.Errno` (via `errors.As`) and an `ErrnoCoder`
   interface for Node-style string codes.
