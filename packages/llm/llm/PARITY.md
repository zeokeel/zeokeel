status: done

# PARITY — packages/llm/llm

DSH: `packages/llm/llm` (`@deepseek-ai/dsh-llm` v0.2.3-alpha.3). Loader row `llm` → `@deepseek-ai/dsh-llm`
(`package.go`, `Plugin{}`); service `llm` (`Key`, `*LlmRuntime`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` (LlmRuntime, LlmAdapter, LlmError, PreparedLlmCall, registration handles) | `index.go`; `plugin.go` (Plugin glue + `@Remote` methods) |
| `src/types.ts` | `types.go` |
| `src/brand.ts` | `brand.go` |
| `src/message.ts` | `message.go` |
| `src/error.ts` | `error.go` |
| `src/adapter-failure.ts` | `adapter_failure.go` |
| `src/assembler.ts` | `assembler.go` |
| `src/assistant-stream.ts` | `assistant_stream.go` |
| `src/attribution.ts` | `attribution.go` |
| `src/call-config.ts` | `call_config.go` |
| `src/content.ts` | `content.go` |
| `src/request-images.ts` | `request_images.go` |
| `src/retry-policy.ts` | `retry_policy.go` |
| (dsh-attachment type imports) | `attachment.go` (aliases of `packages/attachment/attachment`) |
| ordered JSON helpers | `json.go` |
| `tests/service.spec.ts`, `tests/topology.spec.ts` (every case; see below) | `service_test.go` |
| `tests/properties.spec.ts`, `assembler.spec.ts`, `assistant-stream.spec.ts`, `content.spec.ts`, `retry-policy.spec.ts`, `message.spec.ts`, `call-config.spec.ts`, `attribution.spec.ts`, `adapter-failure.spec.ts` (every case; see below) | `stream_test.go` (+ `FuzzBlockAssemblerInvariants`) |
| Remote methods through the real gateway | `e2e_test.go` (Go-only) |

## Remote methods (wire per `lib/typert.remote-client.js`)

`llm/listProviders`, `llm/listConfigurableProviders`, `llm/discoverModels(settingsNs, request)` — service
`llm`, discoverModels with cancellation; rejection is RemoteError `llm/model-discovery-rejected`
details `{settingsNs, baseURL?}`.

## Deviations

- Abstract `LlmAdapter` class → `LlmAdapter` interface (`Stream`) plus optional interfaces
  (`ProviderInfoAdapter`, `RetryPolicyAdapter`, `ImagePricingAdapter`, `ImageTargetAdapter`,
  `ModelCatalogAdapter`, `ModelResolverAdapter`, `CallPreparerAdapter`). Provider packages
  (llm-pi-ai, llm-openai, …) implement the subset they override and call
  `runtime.RegisterAdapter(ctx, providers, adapter)` / `RegisterConfigurableProviders` /
  `RegisterModelDiscovery` exactly where DSH does.
- `AsyncIterable<StreamChunk>` → `ChunkStream = iter.Seq2[StreamChunk, error]`; `AbortSignal` →
  `context.Context`. Service methods take the caller's context explicitly where DSH relies on the
  service proxy's `this.ctx`.
- Unions (`ContentBlock`, `StreamChunk`, `MessageSource`, `FinishReason`, `AssistantStreamRecord`)
  are tagged structs with DSH-ordered JSON. Unknown variants round-trip losslessly via `Raw`;
  unknown extra fields on known variants are dropped.
- No deep-freeze: values crossing the service boundary are detached copies.
- `ErrorChain`: a cause whose text already ends the wrapper message (Go `%w`) is not repeated;
  `Unwrap() []error` members are bracketed like DSH AggregateError.
- `llm/stream` waterfall listener panics follow kernel containment.
- `ImageAttachmentRef`, `FileAttachmentRef`, `RequestImageAttachment`, `ImageRequestTarget`,
  `ImageMediaType` are aliases of `packages/attachment/attachment` (ref JSON order is the object DSH's
  store builds: `attachmentId, mediaType, width, height, bytes`; a re-encoded ref is canonicalized to
  it). The `attachments` / `fs` services are still consumed through the structural
  `AttachmentHostPaths` / `ProcessPathMapper` interfaces looked up by name.
- `MarkAgentLoopRequest` WeakSet → weak pointers keyed on `*GenerateOptions`.
- `content.go`'s `quoted` is `JSON.stringify`: a non-HTML-escaping encoder with the
  U+2028/U+2029 escapes turned back into literal characters, so model-visible handle text
  (file/image names) matches DSH byte for byte. Wire objects built by `json.go`'s
  `objectWriter` still let `encoding/json` escape those characters; final Remote bytes are the
  gateway's marshaling, which is outside this package.

## Not ported

None. Every host-behaviour case of the DSH spec files has a Go counterpart; the property-test
invariants (`tests/properties.spec.ts`) are rewritten as a seeded deterministic run plus
`FuzzBlockAssemblerInvariants`, and the remaining `service.spec.ts` / `topology.spec.ts` cases are
ported into `service_test.go`.

## Not ported (not host behavior / not expressible in Go)

- `tests/properties.spec.ts` — the fast-check generator/shrinker itself. Go has no equivalent worth
  porting; `TestBlockAssemblerProperties` asserts the same four invariants over a fixed seed and
  `FuzzBlockAssemblerInvariants` explores the same space driven by `go test -fuzz`.
- `tests/assistant-stream.spec.ts` — `stops reading fragments at the first qualifying member` and
  `stops at the first qualifying record` observe early exit through a Proxy that counts index reads
  and a record whose every property read throws. A Go slice has no per-read hook, so the observable
  answers (the first qualifying member's time / the qualifying prefix's answer) are asserted with
  later members present that a last-match scan would have answered differently.
- `tests/service.spec.ts` — `awaits adapter cleanup on downstream close and leaves cleanup failure
  thrown` (**cleanup-failure half only**) — **not expressible in Go**: `ChunkStream` is an
  `iter.Seq2`, so breaking out of the consumer loop has no `return()` through which a cleanup
  rejection could be raised. The awaited-cleanup half is asserted (`TestLeavesConsumerFailuresRaised
  AndClosesTheAdapter` counts two cleanups). The sibling case `allows downstream close when an
  adapter iterator has no return method` is the same shape.
- `tests/service.spec.ts` — `normalizes a throwing IteratorResult.done/value getter` — **not
  expressible in Go**: the JS iterator protocol's `IteratorResult` accessors do not exist; the Go
  stream yields `(chunk, error)` pairs.
- `tests/service.spec.ts` — `errorChain survives non-Error values, hostile coercion, and circular
  causes` (the **hostile coercion** assertions: a `toString` that throws, a throwing `message`
  accessor) — **not expressible in Go**: Go values have no coercion hooks or accessors. The rest of
  that case (plain string, structured map, circular cause, diamond-shared cause) is asserted in
  `TestErrorChainRendersNonErrorsAndSharedCauses`; a recovered hostile panic produces
  `<unrenderable value>` in `ErrorChain` itself.
- `tests/topology.spec.ts` — `contains an ASYNC listener rejection instead of leaving it unhandled`
  — **not expressible in Go**: Go emit listeners are synchronous; a panic is contained by the kernel
  (asserted in `TestAdaptersUpdatedFiresAtCommitPointsWithTheRegistryReadable`) and there is no
  unhandled-rejection surface.
- `tests/retry-policy.spec.ts` — `publishes the retry choices through the serialized schema`'s
  *restore* step (`new Schema(JSON.parse(JSON.stringify(RetryPolicySchema.toJSON())))`) — the Go
  schemastery port has no schema-from-JSON constructor. The behaviour it checks (the serialized
  choices are exactly `RETRY_CODE_CHOICES`, and codes outside the choices are still admitted) is
  asserted on the built schema in `TestRetryPolicySchemaPublishesTheRetryChoices` /
  `TestRetryPolicySchemaAcceptsTheSmallestValuesAndDefaultsTheCodes`.
- All the `Object.freeze` / `Object.isFrozen` / `structuredClone`-detachment assertions listed
  below remain JS-object-model only; the observable Go behaviours (detached snapshots, copied
  modality/badge/context slices, rebuild-on-mismatch, suffix-only folding) are asserted directly.

## Not ported (not host behavior — JS object model and TypeScript-only assertions)

- `tests/service.spec.ts` — `preserves immutability while stripping replay state from frozen
  requests` — **not expressible in Go**: `Object.freeze` has no Go counterpart; the Go side copies
  values across the service boundary (see the deviations).
- `tests/content.spec.ts` — `scans frozen blocks and observes later mutations in file-free content`
  — **not expressible in Go**: it freezes message content and then mutates the backing objects to
  prove the scanner reads frozen input live. Go values are not deep-frozen and there is no
  later-mutation window to observe; `ContentHasFile` is asserted over empty, text-only, and
  file-bearing content.
- `tests/call-config.spec.ts` — `freezes nested structure in place and returns the same reference`,
  `never freezes an AbortSignal: the live cancellation channel keeps working`, `passes primitives
  through and terminates on cycles`, `freezes nesting deeper than the JavaScript call stack` —
  **not expressible in Go**: all four are about `deepFreeze`'s behaviour on JS object graphs.
- `tests/message.spec.ts` — `detaches and freezes developer tool names without copying their
  definitions`, `assigns identity immediately and returns a detached deep-frozen message`, `freezes
  an existing identity without minting a replacement` — **not expressible in Go**: the assertions
  are about `deepFreeze` returning frozen structures; Go's constructors copy and there is nothing
  to freeze. Their detach/identity assertions are covered by `TestMessageConstructionAndJSON`.
- `tests/attribution.spec.ts` — `sources the version from the package manifest, never a hand-copied
  constant` — **not expressible as written**: the assertion reads `package.json`. A Go package has
  no per-package manifest; the version lives in `attribution.go`'s `PackageVersion` constant.
- `tests/adapter-failure.spec.ts` — `contains hostile non-Error coercion`, `normalizes empty
  primitive throws and data descriptors without values`, `contains hostile Error property
  reflection`, `rejects malformed or accessor-backed failure snapshots`, `falls back when an Error
  message accessor throws` — **not expressible in Go**: they throw Proxies, `Symbol.toPrimitive`
  traps, throwing property accessors and data descriptors. The Go-shaped half is covered by
  `TestNormalizeLlmFailure`.
- Typert decorators/codegen (replaced by `gateway.Register` in `plugin.go`) — **not host behavior**:
  code generation for the TypeScript client types.
