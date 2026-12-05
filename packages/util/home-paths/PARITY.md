status: done

# PARITY — packages/util/home-paths

DSH: `packages/util/home-paths` (`@deepseek-ai/dsh-home-paths` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `tests/home-paths.spec.ts` | `index_test.go` |

## Deviations

1. **Home root (product deviation).** The harness home is `$ZEOKEEL_HOME`, falling back to
   `~/.zeokeel` (DSH: `$DSH_HOME` → `~/.dsh`). The display labels follow: `~/.zeokeel` and
   `$ZEOKEEL_HOME`. Go identifiers keep the DSH names (`DshHomeDirName`, `DshHomeEnv`,
   `ResolveDshHome`, `DshPath`, …) so the two trees stay greppable side by side. Everything under
   the root — `config|data|state|cache|backup/<pkg>/`, `sessions/`, `storages/`, `profiles/`,
   `.credentials.yaml` — keeps DSH's layout exactly.
2. The shared agent root is unchanged: `$DSH_AGENTS_HOME` → `~/.agents` (it is shared with other
   agent tools, not product-branded).
3. **No `undefined`.** `ResolveDshHome(configured, env)` / `ResolveAgentsHome` treat an empty
   `configured` as "not configured"; DSH would resolve an explicit `''` to the working directory.
   A nil `Env` reads the process environment (`process.env`); `MapEnv` adapts a map.
4. **Overloads split.** `dshCachePath({ dshHome }, …)` → `DshCachePathIn(home, …)`;
   `dshPath({ category, dshHome }, …)` → `DshPathIn(DshPathLocation{…}, …)`;
   `dshHomePath(…)` under an already resolved home → `DshHomePathIn(home, …)` (used by app-boot's
   `dshHomePath`/`dshPath` services, which close over the home the boot resolved).
5. `canonicalizeWatchPath` is synchronous (`CanonicalizeWatchPath`) and uses
   `filepath.EvalSymlinks`; a file used as a parent surfaces `ENOTDIR` as in DSH's test.
6. Not a plugin: DSH exports no Cordis plugin from this package, so no registry row is registered.
