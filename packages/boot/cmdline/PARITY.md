status: done

# PARITY — packages/boot/cmdline

DSH: `packages/boot/cmdline` (`@deepseek-ai/dsh-cmdline` v0.2.3-alpha.3). Library package: no
Loader row. Services: `cmdlineArgs` (`CmdlineArgsKey`, `*CmdlineArgs`), `appExit` (`AppExitKey`,
`AppExit`), `appReady` (`AppReadyKey`, `AppReady`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`ProvideCmdline`, `ExitOnStdinEnd`, `ParseCmdline`, `Internals`/`SetInternals`) |
| `tests/cmdline.spec.ts` | `cmdline_test.go` (parse outcomes, fail-loud cases, snapshot, every `exitOnStdinEnd` case except the PassThrough buffering one) |

## Deviations

1. **No commander.** `ParseCmdline(ctx, program)` takes a `Program` (`Name`, `HasAction`,
   `Parse(args, stdout, stderr)`). A program reports help, version and rejections — including an
   action's own `program.error()` — as `*CommanderError{Code: "commander.…", ExitCode}` after
   writing the text; `ParseCmdline` then requests `appExit(ExitCode)`. Any other error is returned
   (DSH rethrows). The cases that exercise commander itself or a Node Loader tree with `!!js`
   expressions (`ctx.demoStartup.port ?? 3080`) are not ported here.
2. **Snapshot.** `CmdlineArgs.Get()` returns a copy (DSH returns one frozen array).
3. **Stdin.** `Streams.Stdin` (`AppStdin`: `ReadableEnded`, `OnceEnd`) has no default: Go cannot
   observe EOF without reading stdin, which this package must not do. A stdio app's launcher sets
   it with `SetInternals`; without it `ExitOnStdinEnd` fails. The already-ended case runs its
   handler on a goroutine (DSH `queueMicrotask`).
