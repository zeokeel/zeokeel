status: done

# PARITY — packages/util/ripgrep

DSH: `packages/util/ripgrep` (`@deepseek-ai/dsh-util-ripgrep` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `tests/path.spec.ts`, `tests/stream.spec.ts` | `index_test.go` (every case except the dependency-binary rows, see below) |

## Deviations

1. **rg location.** DSH resolves, once per process: the single-file runtime's sidecar
   (`<execPath>-rg`, Windows `<name>-rg.exe`) → the `@vscode/ripgrep` binary from
   `node_modules` (`.asar.unpacked` under Electron); it never uses a system rg. Go keeps the
   sidecar rule (beside `os.Executable()`) and, having no `node_modules`, falls back to `rg` on
   `PATH`; with neither, `ErrRipgrepNotFound`. Release packaging can restore DSH's "packaged rg
   only" behavior by shipping a `zeokeel-rg` sidecar; that is an M6 packaging item (it needs a
   vendored binary, which this repository does not carry), not host behaviour.
2. `SpawnRipgrep(runtime Spawner, spec subprocess.SpawnSpec)` takes DSH's `Pick<SubprocessRuntime,
   'spawn'>` as the one-method `Spawner` interface; `ReadRipgrepLines` takes a `subprocess.Handle`.
   `RipgrepArgv(args)` additionally exposes the `[rg, --no-config, ...args]` rule directly.
3. `onLine` returns `(keep bool, err error)` (DSH: return false / throw). Separator is a byte (`'\n'`
   or `0`). Invalid UTF-8 runs become one U+FFFD each (`strings.ToValidUTF8`); Node's decoder emits
   one per maximal subpart.
4. Resolution is cached once per process including a failure (DSH's cached promise), so a test that
   needs a different executable must reset the seam (`rgPathOnce`/`rgPath` are package variables).

## 未移植（非宿主行为）

- `tests/path.spec.ts` "uses the dependency binary in an ordinary Node process", "…when a packaged
  runtime has no sidecar" and "uses the unpacked executable path for an Electron ASAR dependency":
  they assert `@vscode/ripgrep`/ASAR resolution, which only exist in a Node/Electron packaging of
  the harness. The Go build has no `node_modules`; deviation 1 names the shipping-side replacement.
- The `'pkg' in process` guard around the sidecar: Go has no `pkg` single-executable marker, so the
  sidecar check is unconditional (a missing sidecar falls through to `PATH`).

## 测试

`go test -tags purego -count=1 -p 1 ./packages/util/ripgrep/` → ok（14 个用例）；`-race`（CGO_ENABLED=1）→ ok。
