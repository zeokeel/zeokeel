status: done

# PARITY — packages/document/office-kit

DSH: `packages/document/office-kit` (`@deepseek-ai/dsh-office-kit` v0.2.3-alpha.3).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`OfficeKit` service, `Config`/`ConfigSchema`, Kit seam, Remote methods, `Plugin`) |
| `src/queue.ts` | `queue.go` (`ConversionQueue`) |
| `src/outputs.ts` | `outputs.go` (`OutputStore`) |
| `src/output.ts` | `output.go`, `output_unix.go`, `output_windows.go` |
| `src/poppler.ts` | `poppler.go` (`LocatePoppler`, `RenderPdf`) |
| `src/locate.ts` | `locate.go` |
| `src/errors.ts`, `src/identity.ts`, `src/types.ts` | `errors.go`, `identity.go`, `types.go` |
| `tests/queue.spec.ts` | `queue_test.go` (selected cases) |
| `tests/outputs.spec.ts`, `tests/output.spec.ts` | `outputs_test.go` (selected cases) |
| `tests/provider.spec.ts`, `tests/operations.spec.ts`, `tests/poppler.spec.ts` | `provider_test.go` (selected cases; `fakes_test.go` scripts Kit and Poppler) |
| `@deepseek-ai/libreoffice-kit` (deployment binding, not in this package) | `kitcli.go`, `kitcli_unix.go`, `kitcli_windows.go` — the `Kit` seam over the deployment's published Kit CLI (`dsoffice capabilities\|render\|convert\|recalculate`), `ZEOKEEL_OFFICE_KIT` discovery, `KitConversionError` |
| — (Go-only) | `kitcli_test.go` (scripted `dsoffice`: protocol, categories, timeout, cancellation, oversized results, log-once), `kitcli_real_test.go` (real published CLI and engine; skipped when absent) |
| `tests/remote.spec.ts` | `remote_test.go` (+ Go-only e2e over the real Gateway) |
| `tests/kit-lookup.spec.ts`, `tests/engine-*.spec.ts` | `locate_test.go` |
| `tests/anchors.spec.ts` | `TestResolvesEnginePackagesIndependentlyPerKitAnchor` (two installations under one root, stable across calls) |
| `tests/poppler-real.spec.ts` | `poppler_real_test.go` (real `pdftoppm`/`pdfinfo` through `packages/subprocess/subprocess-local`: page sizes and rotation from `pdfinfo`, a forged `Pages:` title, an unopenable file; skipped when Poppler is absent, fails under `ZEOKEEL_REQUIRE_INTEROP`) |
| `tests/editor.spec.ts` | `editor_test.go` (discovery reuse, unavailable-once logging and other failures propagating, disposal, lazy open with provider settings + caller overrides + anchored resolver, missing Kit, cancellation/disposal) |
| `tests/default-outputs.ts` | `TestLeavesAnExpiredLeftoverInTheDefaultOutputDirectoryUntouched` (the fixture's intent: the default `office-kit/outputs` leftover survives) |

Not ported: `tests/operation-limits`-style capacity cases inside `outputs.spec.ts`/`provider.spec.ts`
that need the engine to hit a limit (see 未移植); locales/READMEs.

Loader row `@deepseek-ai/dsh-office-kit` → `&Plugin{}` (no inject; optional `subprocess`,
`workspaceFiles`, `fs`), service `officeKit` (`Key`, `*OfficeKit`). Remote methods
`officeKit/render` (`workspaceFileScope` lookup → wire `workspaceFileScopeId`, `path`, `priority`;
cancellation) and `officeKit/generation` (cancellation).

Go API for the Kit seam: `KitLookup`, `Kit`/`Converter`, `Plugin.Kit` (nil = the Loader row's
`LoadKitCLIFromEnvironment`), and the deployment transport `KitCLI` / `ParseKitCLI` /
`KitCLIEnvironment` (`ZEOKEEL_OFFICE_KIT`) / `KitConversionError`. `NewOfficeKit(ctx, config, nil)`
keeps the absent-Kit default, so an embedder chooses the transport explicitly.

## LibreOffice Kit: deployment-form binding (2026-12-03)

**The success path requires Kit by construction.** Every LibreOffice operation in DSH
(`Convert`, `ConvertTo`, `Recalculate`, LibreOffice `RenderImages`, `OpenDocument`, `officeKit/render`)
runs through `loadKit()` → `createConverter()`/`openDocument()`; DSH has no second Office path. Kit is
the npm package `@deepseek-ai/libreoffice-kit` (Node ≥22.19) driving a prebuilt LibreOffice engine
through koffi FFI plus a private UNO loader. A Go Host cannot load JS, koffi, or that loader.

**Decision: no `soffice --headless` adapter.** DSH forbids it in so many words
(`tool-document`'s `officeFailure`: “do not substitute system soffice, npx, or another converter.”),
and the `soffice` CLI cannot reproduce the Kit contract: `missingFonts` from OOXML font-table
inspection, `renderImages` per page/sheet/A1-range with `maxPages`/`maxPixels`/`maxDimension`
enforcement plus its manifest, `pageCount` from the written PDF's page tree, `recalculate` semantics,
`maxImageResolution`, and the `ConversionError` code set. Such an adapter would emit successful
results with different bytes and weaker limits — worse than an honest `unavailable`.

**Implemented: the deployment's own Tree, through its published CLI.** `kitcli.go` is a `Kit` over
`@deepseek-ai/libreoffice-kit`'s documented command surface (`bin: dsoffice` → `lib/cli.js`):

| Kit binding (DSH, in-process) | CLI command (this port) | Result read |
| --- | --- | --- |
| `discoverRuntime()` | `capabilities --json` | `runtime` member of the capabilities JSON |
| `createConverter()` | none (the CLI resolves its engine per call) | — |
| `converter.render({inputPath, outputPath})` | `convert --input … --output …pdf` | `missingFonts`, `pageCount` |
| `converter.convert({…, sheet})` | `convert --input … --output … [--sheet …]` | `missingFonts`, `pageCount?` |
| `converter.recalculate(…)` | `recalculate --input … --output …` | `missingFonts` |
| `converter.renderImages({…})` | `render --input … --output-dir … [--pages\|--sheet/--range\|--dpi\|--max-pages/--max-pixels/--max-dimension]` | `images[]` (`path`/`index`/`byteLength`/`width`/`height`/`page`/`sheet`/`range`), `pageCount`, `dpi`, `missingFonts` |

`ConverterOptions` crosses as the CLI's own `--timeout-ms`/`--max-*-bytes`/`--font-directory`/
`--font-fallbacks` flags, so the Kit enforces the same limits it enforces in DSH. The one JSON result
line on stdout and the `{"code","error"}` line (exit 1) on stderr are the Kit's own, so the *results and
messages are the deployment Kit's*, and the published `ConversionError` categories cross as themselves
(`KitConversionError.ErrorCode`) into the provider's existing classification. Everything above the
transport — admission queue, cache identity, source-version checks, output reading and byte limits,
image byte accounting, `document-render/failed` reasons — is the Go port and unchanged.

Selection is the deployment knob `ZEOKEEL_OFFICE_KIT` (the Go binary has no install tree for
`import.meta.resolve`): a `dsoffice` on PATH, a Kit entry script (run with `node` from PATH, as PTC
does), or a Kit package/install directory (resolved to `node_modules/.bin/dsoffice`, `dsoffice`, or
`lib/cli.js`). **Unset or empty means this deployment provides no Kit**, and the package is then
byte-for-byte the DSH deployment without Kit: every LibreOffice operation fails `unavailable` with DSH's
message (`LibreOffice Kit is not installed. This deployment does not provide LibreOffice Kit; install or
enable it as this deployment requires, then retry.`), logged once per distinct failure;
`DiscoverRuntime` returns nil; `renderImages` falls through to Poppler for PDF exactly as DSH does.
A knob naming something that is not there is the unloadable-Kit failure (`LibreOffice Kit could not be
loaded. …`). `kitcli_test.go` fixes both absence paths and the whole protocol; `kitcli_real_test.go`
runs the real published CLI and engine (discovery, a real PDF, a real PNG, a real `invalid-document`).

**The engine's capacity categories are covered against the real engine.** The capacity/concurrency
cases in `outputs.spec.ts`/`provider.spec.ts` need the engine to hit its own limits; `kitcli_real_test.go`
now drives the published Kit CLI against the actual engine for exactly those:

- `TestRealKitCLIEnforcesTheEngineLimits` — the engine's own intake refusal (`maxInputBytes` one byte
  under the package → `input-too-large`), its written-PDF budget (`maxOutputBytes: 128` →
  `output-too-large`) and its deadline (`timeoutMs: 1` → `timeout`); each case also asserts the failed
  operation left no output file behind.
- `TestRealKitCLIReportsMissingFonts` — a run declaring an absent typeface reports it by name
  (`missingFonts == ["Zeokeel Missing Font QX"]`) from the Kit's own OOXML font-table inspection.
- `TestRealKitCLIConvertsConcurrently` — `maxConcurrentConversions: 2` with two different documents:
  independent children, two complete and distinct PDFs.

Everything above the engine — admission, the conversion queue and its concurrency/queue/cache limits,
output reading and byte limits, image byte accounting, `document-render/failed` reasons — is the Go
port and is covered with a scripted Kit (`queue_test.go`, `provider_test.go`, `outputs_test.go`).

**The interactive editor (DSH `OpenDocument`) is out of scope by product decision (D4).** DSH's only
caller of `officeKit.openDocument` is `@deepseek-ai/dsh-client-ui-office-frame-forwarding` — the native
frame-forwarding Office preview, which this port lists as `skip` (HANDOFF §7 D4) together with
`@deepseek-ai/dsh-frame-forwarding` and `@deepseek-ai/dsh-office-frame-forwarding-bundle`. Two facts
close it independently: the published Kit CLI accepts exactly `capabilities|render|convert|recalculate`,
so a deployment-form Kit has no editor entry, and no in-scope consumer asks for one. `KitCLI.OpenDocument`
therefore reports DSH's own editor-not-installed wording (`unavailable`), and `OfficeKit.OpenDocument`
keeps the whole provider path (option merge over the provider's settings, engine anchoring, cancellation,
disposal) so an in-process Kit binding only has to supply the entry.

## Deviations

1. Signals are `context.Context`; methods return `(value, error)`. Kit errors are classified through
   `ErrorCode()` (DSH `.code`); DSH's `TypeError`/`RangeError` → `*InvalidRequestError`.
2. `ctx.workspaceFiles` / `ctx.fs` are consumer seams (`WorkspaceFiles` interface;
   `workspacefiles.FileSystem`, an alias of dsh-fs `FileSystem`) under the DSH service names;
   `officeKit/render` reports `unavailable` while either service is absent.
3. `locate.go` resolves engine packages by walking `node_modules` upward from the Kit entry (Node's
   `createRequire` lookup paths) over a path anchor instead of Node's resolver over a URL; ASAR →
   `.asar.unpacked` mapping kept.
4. `fontDirectories` / `fontFallbacks` use `.Extra("default", nil)` (DSH `extra('default',
   undefined)`); the schema JSON shows `"default": null` where DSH omits the key.
5. The `outputDirectory` default (`dshHomePath('office-kit','outputs')`) is evaluated at package
   init, like DSH's module-load evaluation; a spec cannot redirect it, so the default-outputs guard
   asserts the fixture's intent over a stand-in directory.
6. Session disposal releases outputs through `session.OnDisposed` (`packages/core/session`).
7. Map/key order: `OfficeOperation` JSON (cache identity) uses Go struct field order, not DSH's
   spread order — identity only, never written to disk or wire.
8. `openDocument` takes one Kit module: DSH loads `@deepseek-ai/libreoffice-kit/editor` separately and
   reports a missing *editor* entry as `unavailable`; the Go seam folds the editor's `openDocument`
   into `Kit`. The CLI transport has no editor entry at all, so `KitCLI.OpenDocument` always reports
   `unavailable` (DSH's editor-not-installed wording).
9. Per-document `OpenDocument` options merge over the provider's options with zero values / nil slices
   meaning “absent”, the nearest Go form of DSH's `{ ...this.options, ...request.options }` (the
   JavaScript spread distinguishes present-but-zero, which a Go struct cannot). Fixed in this wave:
   the caller's override used to **replace** the provider's font and archive settings.

10. **CLI transport (Go-only, deployment form).** One child process runs each operation, so a
    `Converter` is a protocol handle rather than a warm engine: engine start-up is paid per
    conversion, and `Dispose` releases nothing. The Kit's own limits still apply per call (they cross
    as its flags), so results, limits, and failures are the Kit's.
11. **The child is bounded by the Kit's `timeoutMs` plus a grace period (10 s).** DSH awaits the
    in-process Kit's own deadline; a CLI child that wedges after its deadline (a stuck Node process)
    would hang the Host, so the transport stops it and reports the `timeout` category. The Kit's
    `--timeout-ms` remains the semantic deadline.
12. **A Kit argument rejection that the in-process Kit would classify `invalid-request` (a thrown
    `TypeError`) arrives as `failed`.** The CLI's own `failureCode` maps anything that is not a
    `ConversionError` to `failed`, so it loses that distinction before this port sees it; the message
    is still the Kit's. `pages: []` (a zero-image selection DSH accepts) cannot be expressed by
    `--pages`, and is refused as `invalid-request` instead of rendering nothing.
13. **Discovery is a deployment knob, not resolution.** `ZEOKEEL_OFFICE_KIT` replaces
    `import.meta.resolve('@deepseek-ai/libreoffice-kit')`; `locate.go` and `RuntimeInfo` output stay as
    DSH's, but engine packages are resolved by the CLI itself (`ResolveEnginePackage` is metadata only).
