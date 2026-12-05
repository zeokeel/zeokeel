status: done

# PARITY — packages/experimental/terminal-bundle

DSH: `packages/experimental/terminal-bundle` (`@deepseek-ai/dsh-experimental-terminal-bundle`
v0.2.3-alpha.3), one of the optional bundles (`OPTIONAL_BUNDLES`, off by default). Its
substance is `cordis.patch.yml`: it inserts the Host group `optional-persistent-terminals`
(`cordis:group`, isolating `terminals`) with the rows

- `optional-terminal-registry` → `@deepseek-ai/dsh-terminal` (`packages/terminal/terminal`)
- `optional-terminal-panel` → `@deepseek-ai/dsh-terminal-panel` (`preferredShells` from a
  `!!js` platform expression)
- `optional-tool-terminal` → `@deepseek-ai/dsh-tool-terminal`

`src/index.ts` is `export {}`: no Loader row and no Remote surface.

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go` (`PackageName`) |
| `cordis.patch.yml` | `patch.go` (`Patch`, byte-identical; `Group`, `IsolatedServices`, `Rows`) |
| `src/index.ts` | nothing to port |
| `locale/*`, `docs/*`, `README*`, `icon.svg` | not ported (the host reads the published package) |
| — | `patch_test.go` (Go-only: `Patch` equals the published npm patch when installed; the row table matches the patch) |
| — | `composition_unix_test.go` (Go-only acceptance: the published patch applied to a root `cordis.yml` through `appboot.LoadOverlayPatches` + `MountRootInclude` and the real Loader; every entry activates; `terminal_open`/`send`/`read`/`list`, `user_terminal_list` and `terminal_close` drive a real `/bin/sh` sidebar terminal) |

DSH ships no spec for this package.

## Deviations

1. The host serves the published YAML (the `!!js` expression must reach the Loader
   unchanged); `Patch` is kept as data only so the composition can be tested and a missing row
   implementation is visible. The two are pinned equal by `TestPatchIsThePublishedPatch`.
