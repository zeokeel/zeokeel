status: done

# PARITY — packages/experimental/cua-macos

DSH: `packages/experimental/cua-macos` (`@deepseek-ai/dsh-cua-macos` 0.2.3-alpha.3), host half.
Loader row `@deepseek-ai/dsh-cua-macos` → `Plugin{}`, which injects `computerUse`, `tools`,
`systemPrompt`, `subprocess` and `agents`. The provider is named `cua-macos`, registers the
computer-use provider `dsh-cua` and reports the macOS startup capabilities. The `cua-bundle` patch
enables the row only on darwin.

Every host spec is ported. The shared `@deepseek-ai/dsh-cua` pipeline cases of
`provider-lifecycle.spec.ts` run through this provider against a fake helper channel that speaks
the real wire protocol, with the real attachment store, user questions, agents, agent loop and (for
PTC) the real Node PTC runtime. What remains is listed under "B 类" below: it needs a Mac with the
signed helper, or runs the Python publisher of the Swift helper.

## File mapping

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`Name`, `Inject`, `Capabilities`, `Plugin`; seams `hostArchitecture`, `prepareNative`, `createChannel`), `package.go` |
| `src/config.ts` | `config.go` (`Config`, `ConfigSchema`, `ParseConfig`, `SourceSigning`) |
| `src/ax-limits.ts` | `config.go` (`AxTraversalMaxElements`, `AxTraversalMaxDepth`) |
| `src/native-build.ts` | `native.go` (`NativeHostArchitecture`, `NativeExecutablePath`, `BuildNativeExecutable`, `PrepareNativeExecutable`, `IsSourcePackage`, `MissingHelperError`, `ReceiptError`) |
| `src/shared-native.ts` | `shared_native.go` (`RuntimeDirectory`, `NewSharedNativeChannel`, `SharedNativeChannel`) |
| `src/permission-guide.ts` | `permission_guide.go` |
| `src/recent-activity.ts` | `recent_activity.go` (`WatchWindowActivity`) |
| `src/guidance.ts` | `guidance.go` (`PlatformGuidance`, `Guidance`, `GUIDANCE`, `PROGRAM_GUIDANCE`) |
| `native/generate_protocol.ts` (`renderNativeProtocol`) | `protocol_generation_test.go` (`renderNativeProtocol`; the generated `native/protocol.schema.json` and `NativeProtocol.generated.swift` are golden files in `testdata/`) |
| `process.platform`/`arch`, `userInfo().uid`, `fs.access(X_OK)` | `native.go` (`HostPlatform`, `HostArchitecture`), `stat_unix.go` / `stat_windows.go` |

## DSH spec → Go test

| DSH spec (`tests/`) | Go test |
| --- | --- |
| `guidance.spec.ts` (all 25) | `guidance_test.go`, one `Test…` per `it` with the same title (plus Go-only `TestSelectsActivityGuidanceForTheConfiguredLookback`) |
| `permission-guide.spec.ts` (3; the `it.each` over 8 languages is one loop) | `config_test.go`: `TestKeepsTheGuideIntervalInMacOSConfiguration…`, `TestPreparesBothPermissionsInEveryLanguage…`, `TestMatchesLanguageVariantsAndFallsBack…` |
| `native-build.spec.ts` (all) | `native_build_test.go` (plus Go-only `TestRejectsAReceiptWithUnknownMembers`) |
| `shared-native.spec.ts` (all but the non-Error rejection, see 不可表达) | `shared_native_test.go` (plus Go-only `TestUsesTheFixedPerUserRuntimeDirectory`) |
| `provider-channel.spec.ts` | `provider_test.go`: `TestForwardsTheActivitySettingToEachChannelAndItsGuidance` (1001 / off) |
| `protocol-generation.spec.ts` (all 7) | `protocol_generation_test.go`: `TestKeepsNativeJSONSchemaAndSwiftAdmissionTablesCurrent`, `TestUsesTheRequestingConnectionForHeldInputQueriesAndCleanup`, `TestResolvesRecursiveJSONArgumentsInTheCompleteNativeRequestSchema`, `TestAdmitsStringsAndNullAsNativeApplicationQueries`, `TestAdmitsSharedPointerModifierNamesForNativeInputValidation`, `TestAdmitsAnActionSchemaRequestWithOnlyAnActionName`, `TestEnforcesMacOSTreeBudgetsAtNativeAdmission`; the key-array case is split into `TestRejectsAKeyArrayAtNativePressKeyAdmission` (native half) and `provider_test.go` `TestRejectsHostOnlyRequestDataAtModelAdmission` (model half, with the 13 host-only rows) |
| `provider-lifecycle.spec.ts`: config cases (activity lookback, ad-hoc signing, projection, click hold) | `config_test.go`, same titles |
| `provider-lifecycle.spec.ts`: window activity, directional input, relative helper path, launchApp without selection, correlation, declared methods, missing field, unknown key, malformed/unowned, resource bounds, handle before consent, configured grants, permission routing, preparation (4 cases), unsupported native host | `provider_test.go`, same titles |
| `provider-lifecycle.spec.ts`: stopped-app launch consent (Allow/Deny), changed launch handle, native cancellation classification (2), ended Agent (2) | `provider_access_test.go`, same titles |
| `provider-lifecycle.spec.ts`: `holds a key across $mode programs in the same turn` (per-call, scoped REPL), `adds an installation-owned bridge URL when persistent PTC is available` | `provider_ptc_test.go`: `TestHoldsAKeyAcrossProgramsInTheSameTurn`, `TestAddsAnInstallationOwnedBridgeURLWhenPersistentPTCIsAvailable` (real Node PTC runtime) |
| `provider-lifecycle.spec.ts`: helper replacement and disposal races (`rejects helper acquisition when Agent disposal begins during replacement cleanup`, `aborts pending replacement…`, `replaces a failed helper…`, `keeps Agent disposal pending…`, `retains the computer-use registration…`, `joins helper cleanup…`, `reports failed cleanup…`, `retires failed cleanup…`), `keeps native element diagnostics out of model-visible state…`, `rejects a helper observation for the wrong target…` (2), `validates the configured screenshot target…`, `keeps complete system moves available outside a turn…` | `provider_disposal_test.go`, same titles |
| `provider-lifecycle.spec.ts`: system-input approval (`requires an explicit system-pointer request…`, `shares the system input decision…` (2), `asks before a system drag…` (2), `keeps refusals and grants separate…`, `rechecks the selection after a pending approval…`, `revalidates window coordinates…`, `drops dismissal…`, `allows only the explicitly requested physical move…`, `rejects a delegated pointer move…` (2), `uses the declared systemInput capability…` (2), `shares approval between system clicks and keyboard chords` (2)) | `provider_system_input_test.go`, same titles |
| `provider-lifecycle.spec.ts`: screenshot and image admission (`preserves screenshot attachments…`, `maps final request-image pixels…` (2), `rejects a screenshot from another window…`, `rejects native screenshot dimensions…` (2), `refuses screenshot capture when no attachment store…`, `captures screenshots through a configured target…`, `refuses screenshot capture and storage for a … model route` (4), `reports an unclassified model image preparation failure` (Error row), `returns an image-admission failure…`, `waits for screenshot $stage and cancels its result during $owner disposal` (6), `sends native diagnostics to the Host logger…`) | `provider_images_test.go`, same titles |
| `provider-lifecycle.spec.ts`: `stores revocation without entering the HMR configuration queue`, `stores persistable application consent separately from configuration` (2) | `provider_profile_test.go`, same titles (profile, storage, storage-json, storage-domain, timer, HMR) |
| `large-image-ptc.spec.ts` | `large_image_ptc_test.go`: `TestDeliversAValidPNGLargerThan4MiBThroughDiskStorageAndNodePTCIntoTheNextModelImageRequest` |
| `loader-composition.spec.ts` | `loader_composition_test.go`: `TestSharesOneApplicationBetweenRetainedAgentObjectsWhileIsolatingNativeHandlesAndReleasingEachConnection` (real Loader rows, real socket in `/tmp/dsh-cua-<uid>`; model turn with screenshot, direct screenshot, two activations, retained-object reads, peer sharing and release) |

## 偏差

1. **Installation root**: DSH resolves the package with `import.meta.url`. Go has no package
   directory at runtime, so `PackageRoot()` uses `ZEOKEEL_CUA_MACOS_ROOT` when it is set, and the
   executable's directory otherwise. It still recognizes a source checkout. *Consequence*: an
   installation keeps the helper under `<root>/native/bin/darwin-<arch>/current.json`. Without it,
   activation fails with DSH's text "Computer use helper application is missing from …".
2. **NativeError text**: the shared Go `NativeError` renders as `CODE: message`, while DSH keeps the
   message plain and puts the code in a property. The code value is unchanged. *Consequence*:
   warnings and tool text begin with the code.
3. **Test seams instead of module mocks**: DSH mocks `node:fs/promises`, `node:path`,
   `./shared-native.ts` and `native.request`. Go uses package variables (`hostArchitecture`,
   `prepareNative`, `createChannel`), unexported `channelOptions` (spawn, directory, uid, dial) and a
   fake channel that answers the wire protocol behind the real `cua.NativeClient`. *Consequence*:
   none, because production paths use the defaults. Test-only details that follow from this:
   - the fake channel skips `{type:"cancel"}` frames and answers `releaseHeldInputs` /
     `clearWindowActivity` itself (DSH's mocked `request` never sees either);
   - a helper failure is observed by the client on its own goroutine, so the fixture's `fail()`
     waits 50 ms before the next operation;
   - the real client joins concurrent `dispose` callers on one transport close, so the disposal
     cases count one `WaitForClose` per connection where DSH counts each `dispose()` call.
4. **Timers and cancellation**: `AbortSignal` and `setTimeout` become `context` plus
   `time.AfterFunc`, with the same deadlines, codes and messages (`NATIVE_CONNECT_TIMEOUT`,
   `NATIVE_CLEANUP`, `NATIVE_CLOSED`). *Consequence*: none.
5. **Loader composition helper**: DSH starts `native-helper.mjs`, which daemonizes. On Linux,
   Go's `subprocess-local` tracks the launcher's process range (a cgroup scope), so a detached
   daemon would keep the range occupied. The test therefore mounts a fixture `subprocess` row
   whose `--ensure-shared` launcher starts the same deterministic shared helper in process, on the
   real per-user socket. DSH drives `createCuaApi` from `@deepseek-ai/dsh-cua/api` in the test
   process; Go issues the same `cua` tool calls that object API makes (the facade itself runs in
   PTC in `packages/experimental/cua` `run_code_composition_test.go`). *Consequence*: test-only.
   Production launches the signed helper through `subprocess`.
6. **Activity watches**: DSH keys a `WeakMap` by Session. Go uses a mutex-guarded map with the same
   delete-on-`turn/end` lifecycle, and keeps applications and windows in first-observation order
   (the DSH `Map` order). *Consequence*: none.
7. **Request-image hard limit**: DSH's `maps final request-image pixels … under a 300-byte hard
   limit` relies on sharp's JPEG output, whose optimised Huffman tables let a 1x1 image fit 300
   bytes. Go's `attachment-local` encodes with `image/jpeg`, which always writes the standard tables
   (about 600 bytes before pixel data), so the Go row uses a 700-byte limit; it still forces the
   request image below the 20-pixel target and checks the same coordinate mapping. *Consequence*:
   a route with a request-image limit below roughly 650 bytes gets `IMAGE_REQUEST_TOO_LARGE` in Go
   where DSH could still send a tiny image. No shipped route has such a limit.
8. **Host logger spy**: DSH spies on `ctx.logger.debug` and calls the helper's `reportDiagnostic`
   directly. Go cannot reach that callback from outside `cua`, so the test raises the Host logger
   to debug, captures records with an exporter and drives a real screenshot, whose
   `host.dispatch` diagnostic must reach the logger and not the tool result. *Consequence*: none.
9. **User-question spies**: DSH spies on `userQuestions.ask` to prove a delegated caller is never
   asked. Go answers through the real `user-questions` service; the delegated case selects the
   application through a configured grant and asserts that no question reached the listener.
   *Consequence*: none.
10. **Permission profile**: DSH loads the provider from a bundle patch through the profile Loader
    with config-editor and settings, and asserts that `settings.describe()` has no `cua` row. Go
    mounts the provider row directly on a context with the profile, the production storage rows,
    timer and HMR; the profile patch file is the artifact both cases keep unchanged. The Go `cua`
    package registers no settings form at all. *Consequence*: none.
11. **Large-image request serialization**: DSH calls `prepareImages`, `inlineImages` and
    `serialize` from `@deepseek-ai/dsh-llm-deepseek/src`. Go's `prepareImages`/`inlineImages` are
    unexported, so the test reads each image with `ReadImageRequest` at
    `llmdeepseek.ResolveRequestImageTarget` (what `prepareImages` does) and serializes with the
    exported `llmdeepseek.Serialize`; only the base64 budget check of `inlineImages` is skipped,
    which a single image never reaches. *Consequence*: none.

## B 类（真机 / 外部发布物，非宿主行为）

- `held-inputs.desktop.e2e.ts` (4 stop modes) and `persistent-bridge.built.e2e.ts`: these need
  macOS, the signed `DSH Computer Use.app` and a built bridge. *Reason*: no Mac or signed helper in
  the Go test environment. *Consequence*: real AX, input and held-input release are verified only
  on a Mac; the host side of the same flows is covered by `provider_ptc_test.go`,
  `provider_disposal_test.go` and `loader_composition_test.go`.
- `native-publication.spec.ts` (2): runs `native/tests/*.py`, the publisher of the Swift helper.
  *Reason*: it tests the Python release tooling, not the host. Go consumes the published payload.
  *Consequence*: none for the Go host.

## 不可表达

- `shared-native.spec.ts` `reports non-Error provider failures through the Error stream…` and the
  `'opaque failure'` row of `provider-lifecycle.spec.ts` `reports an unclassified model image
  preparation failure`: a Go failure is always an `error`, so a non-Error rejection cannot occur.
  *Consequence*: none.
- `native/**` (Swift sources, `build_app.py`, icons), `locale/**`, `icon.svg`: the native helper
  and frontend assets, not host behaviour.

## Tests

`go test -tags purego ./packages/experimental/cua-macos/` (the unix-socket and loader-composition
files are `//go:build unix`; the PTC and large-image cases skip without Node). Also
`GOOS=darwin` / `GOOS=windows go vet -tags purego`.
