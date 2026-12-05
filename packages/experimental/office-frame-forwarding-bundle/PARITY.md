status: done

# PARITY — packages/experimental/office-frame-forwarding-bundle

DSH: `packages/experimental/office-frame-forwarding-bundle` (`@deepseek-ai/dsh-office-frame-forwarding-bundle`
v0.2.3-alpha.3). One of DSH's OPTIONAL_BUNDLES: shipped, switched off by default, listed under the plugin
manager's More list with the Experimental badge and as Desktop-only (`packages/util/official-bundles`
already carries these lists). Its patch and display metadata are embedded from the published package by
`tools/dshfrontend` (`frontend/dist/bundles/@deepseek-ai/dsh-office-frame-forwarding-bundle`), so enabling
it in the plugin manager composes its two rows; both rows now resolve to Go Loader entries.

| DSH file | Go file |
| --- | --- |
| `cordis.patch.yml` | `rows.go` (`Rows`: `frame-forwarding` → `@deepseek-ai/dsh-frame-forwarding`, `office-preview` → `@deepseek-ai/dsh-client-ui-office-frame-forwarding`, no config) |
| `package.json` | `package.go` (`PackageName`; the bundle registers no Loader row, as in DSH) |
| `src/index.ts` | — (`export {}`) |
| `tests/composition.spec.ts` | `rows_test.go` `TestInsertsFrameForwardingAsTheSharedConsumerRowWithoutAConfigThenTheOfficePreview` (pinned to the published patch) and `composition_test.go` (mounts both rows through the Loader registry in patch order and checks that they work) |
| `tests/metadata.spec.ts` | `rows_test.go` `TestPresentsThePreinstalledDesktopExperimentWithItsDocumentArtwork` (the snapshot's eight locale titles/descriptions, the 36×36 SVG icon, `icon` and `dsh.bundle.patch` in the manifest) |

## Deviations

- DSH's composition spec parses the patch with `loadOverlayPatches`; the Go rows are data checked against
  the published YAML (the convention of `packages/bundle/*/rows.go`), and the profile composer in
  `packages/boot/app-boot` reads the embedded YAML at runtime, so the composed rows are identical.
- The metadata spec is a Vitest snapshot; Go pins the same values explicitly. The files themselves are
  served from the published package, not from Go.
- The published-package tests skip when `frontend/node_modules` is absent (as `packages/bundle/base`).

## 按产品决定不做（C 类）

- None in this package. Rendering depends on Desktop shared textures, which ZeoKeel's Wails shell does not
  provide (see `packages/experimental/frame-forwarding/PARITY.md`); DSH marks the bundle Desktop-only for
  the same reason, so in ZeoKeel enabling it mounts both rows and the Office preview reports native
  rendering unavailable.
