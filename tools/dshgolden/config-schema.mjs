#!/usr/bin/env node
/**
 * Golden for `--dump-config-schema`: run the PUBLISHED `dsh` CLI against a
 * throwaway Harness home and record its stdout, stderr, and exit code, so the
 * Go port (`packages/boot/app-boot/config_schema*.go`, `apps/cli`) can be
 * checked byte for byte.
 *
 *   node tools/dshgolden/config-schema.mjs
 *
 * Writes, per case:
 *   apps/cli/testdata/config-schema-<case>.json       exact stdout bytes
 *   apps/cli/testdata/config-schema-<case>.meta.json  { exit, stderr }
 *
 * Two cases:
 *   web        the shipped `web` profile template (both bundles, no user
 *              layer) — the whole product composition, 221 rows.
 *   synthetic  a hand-written profile that exercises what the shipped profile
 *              does not reach: `cordis:group` and `cordis:include` carriers
 *              with children, an include file's own patch list, patch targets
 *              from the profile layer, disabled rows, a malformed row, and an
 *              unresolvable package.
 *
 * Home and working-directory paths appear inside the document (two config
 * defaults are derived from them), so the recorded output replaces them with
 * `{{HOME}}` and `{{CWD}}`; the Go test substitutes its own.
 *
 * Home directories must sit inside `frontend/` so Node resolves the profile's
 * packages from `frontend/node_modules` — no network and no install step.
 */
import { spawnSync } from 'node:child_process'
import { cpSync, mkdirSync, rmSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const workspace = join(root, 'frontend/node_modules/')
const dshBin = join(workspace, '@deepseek-ai/dsh/lib/bin.js')
const scratch = join(root, 'frontend/.dshgolden')
const testdata = join(root, 'apps/cli/testdata')

const { initProfile } = await import(join(workspace, '@deepseek-ai/dsh-app-boot/lib/index.js'))
const { PROFILE_TEMPLATES } = await import(join(workspace, '@deepseek-ai/dsh-official-bundles/lib/index.js'))

const cases = [
  {
    name: 'web',
    profile: 'web',
    prepare: (dir) => initProfile(dir, PROFILE_TEMPLATES.web.bundles),
  },
  {
    // The fixture profile is the same directory the Go test copies, so both
    // sides run over identical files.
    name: 'synthetic',
    profile: 'golden',
    prepare: (dir) => {
      cpSync(join(testdata, 'config-schema-profile'), dir, { recursive: true })
    },
  },
]

rmSync(scratch, { recursive: true, force: true })
mkdirSync(join(scratch, 'cwd'), { recursive: true })
mkdirSync(testdata, { recursive: true })

for (const testCase of cases) {
  const home = join(scratch, testCase.name)
  const profileDir = join(home, 'profiles', testCase.profile)
  mkdirSync(profileDir, { recursive: true })
  testCase.prepare(profileDir)
  const run = spawnSync(process.execPath, [dshBin, '--profile', testCase.profile, '--dump-config-schema'], {
    cwd: join(scratch, 'cwd'),
    env: { ...process.env, DSH_HOME: home },
    encoding: 'utf8',
    maxBuffer: 256 * 1024 * 1024,
  })
  if (run.error !== undefined) throw run.error
  const normalize = (text) => text.split(home).join('{{HOME}}').split(join(scratch, 'cwd')).join('{{CWD}}')
  const stdout = normalize(run.stdout)
  const stderr = normalize(run.stderr)
  writeFileSync(join(testdata, `config-schema-${testCase.name}.json`), stdout)
  writeFileSync(join(testdata, `config-schema-${testCase.name}.meta.json`),
    `${JSON.stringify({ exit: run.status, stderr }, null, 2)}\n`)
  process.stderr.write(`${testCase.name}: exit ${String(run.status)}, ${String(stdout.length)} stdout bytes, ` +
    `${String(stderr.split('\n').length - 1)} stderr lines\n`)
}

rmSync(scratch, { recursive: true, force: true })