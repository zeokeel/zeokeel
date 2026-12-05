// Records DSH's observable sandbox behaviour for
// packages/sandbox/sandbox-local (dsh_golden_test.go).
//
// Runs only the PUBLISHED DSH v0.2.3-alpha.3 npm libs under
// frontend/node_modules/@deepseek-ai/ (dsh-sandbox-local, cordis, and the
// prebuilt `landlock-run` launcher of node-addon-system-linux-x64); nothing
// from the DSH source checkout is executed.
//
// Usage (from the repo root, Linux with bwrap + Landlock):
//   LC_ALL=C LANG=C LANGUAGE= node tools/dshgolden/sandbox-local.mjs
//
// Writes packages/sandbox/sandbox-local/testdata/dsh-golden.json:
//   launcher: the launcher CLI matrix (argv → status/stdout/stderr)
//   rungs.<bwrap|landlock>: per scenario the confine() facts (argv with
//     placeholders) and the real run's status/stdout/stderr/world effects.
// Paths are written as placeholders ({ws}, {out}, {extra}, {launcher},
// {tag}) so the Go test can replay the same matrix in its own temp dirs.

import { spawnSync } from 'node:child_process'
import { existsSync, mkdirSync, mkdtempSync, readlinkSync, realpathSync, rmSync, writeFileSync } from 'node:fs'
import { homedir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const modules = join(root, 'frontend/node_modules/@deepseek-ai')
const load = (pkg, entry = 'lib/index.js') => import(pathToFileURL(join(modules, pkg, entry)).href)

const { Context } = await load('cordis')
const { LocalSandboxProvider } = await load('dsh-sandbox-local')
const { launcherPath } = await load('node-addon-system', 'lib/index.js')
const launcher = launcherPath()

const out = { version: '0.2.3-alpha.3', launcher: [], rungs: {} }

// --- launcher CLI matrix
const launcherCases = [
  ['--probe'],
  ['--probe', 'x'],
  [],
  ['--bogus'],
  ['--ro'],
  ['--rw'],
  ['--ro', '/'],
  ['--ro', '/', '--'],
  ['--ro', '/nonexistent-dsh-golden', '--', 'true'],
  ['--ro', '/', '--', '/nonexistent-dsh-golden-cmd'],
  ['--ro', '/', '--', 'nonexistent-dsh-golden-cmd'],
  ['--ro', '/', '--rw', '/dev/null', '--', 'sh', '-c', 'echo out; echo err >&2; exit 7'],
  ['--ro', '/', '--rw', '/dev/null', '--', 'sh', '-c', 'echo hi > /dev/null && echo devnull-ok'],
  ['--ro', '/', '--', 'sh', '-c', 'exit 125'],
  ['--', 'true'],
]
for (const args of launcherCases) {
  const r = spawnSync(launcher, args, { encoding: 'utf8', timeout: 10_000 })
  out.launcher.push({ args, status: r.status, stdout: r.stdout, stderr: r.stderr })
}

// --- provider scenarios
const scenarios = [
  { name: 'ro-write-denied', mode: 'read-only', command: 'echo hi > {ws}/denied.txt', check: '{ws}/denied.txt' },
  { name: 'ro-read-ok', mode: 'read-only', command: 'ls / > /dev/null && cat /etc/passwd > /dev/null && echo dev-ok' },
  { name: 'ro-devshm-denied', mode: 'read-only', command: 'echo hi > /dev/shm/dsh-golden-{tag}', check: '/dev/shm/dsh-golden-{tag}' },
  { name: 'ro-tmp-denied', mode: 'read-only', command: 'echo hi > /tmp/dsh-golden-ro-{tag}', check: '/tmp/dsh-golden-ro-{tag}' },
  { name: 'ww-write-inside', mode: 'workspace-write', command: 'printf ok > {ws}/allowed.txt && cat {ws}/allowed.txt', check: '{ws}/allowed.txt' },
  { name: 'ww-mkdir-rm-inside', mode: 'workspace-write', command: 'mkdir {ws}/d && touch {ws}/d/f && rm -r {ws}/d && echo cleaned' },
  { name: 'ww-write-outside', mode: 'workspace-write', command: 'echo hi > {out}/denied.txt', check: '{out}/denied.txt' },
  { name: 'ww-extra-allowed', mode: 'workspace-write', extra: true, command: 'printf allowed > {extra}/allowed.txt', check: '{extra}/allowed.txt' },
  { name: 'ro-extra-denied', mode: 'read-only', extra: true, command: 'printf denied > {extra}/read-only.txt', check: '{extra}/read-only.txt' },
  { name: 'ww-tmp', mode: 'workspace-write', command: 'printf tmp-ok > /tmp/dsh-golden-{tag} && cat /tmp/dsh-golden-{tag}', check: '/tmp/dsh-golden-{tag}' },
  { name: 'exit-code', mode: 'read-only', command: 'echo out; echo err >&2; exit 7' },
  { name: 'env-passthrough', mode: 'read-only', command: 'printf %s "$DSH_GOLDEN_MARK:$GOLDEN_SECRET_TOKEN"', env: { DSH_GOLDEN_MARK: 'mark', GOLDEN_SECRET_TOKEN: 'tok' } },
  { name: 'net-namespace', mode: 'read-only', command: 'readlink /proc/self/ns/net', compare: 'net' },
  { name: 'pid-namespace', mode: 'read-only', command: 'readlink /proc/self/ns/pid', compare: 'pid' },
  { name: 'missing-command', mode: 'read-only', argv: ['nonexistent-dsh-golden-cmd'] },
]

const base = mkdtempSync(join(homedir(), 'dsh-golden-'))
let counter = 0
try {
  for (const rung of ['bwrap', 'landlock']) {
    const ctx = new Context()
    await ctx.plugin(LocalSandboxProvider, {})
    const sandbox = ctx.sandbox
    if (rung === 'landlock') sandbox.internals = { probeBwrap: () => false }
    const results = []
    for (const s of scenarios) {
      const dir = join(base, `${rung}-${counter++}`)
      mkdirSync(dir)
      const ws = realpathSync(mkdtempSync(join(dir, 'ws-')))
      const outside = realpathSync(mkdtempSync(join(dir, 'out-')))
      const extra = realpathSync(mkdtempSync(join(dir, 'extra-')))
      const tag = `${process.pid}-${counter}`
      const fill = text => text.replaceAll('{ws}', ws).replaceAll('{out}', outside).replaceAll('{extra}', extra).replaceAll('{tag}', tag)
      const unfill = text => text.replaceAll(launcher, '{launcher}').replaceAll(ws, '{ws}').replaceAll(outside, '{out}').replaceAll(extra, '{extra}').replaceAll(tag, '{tag}')
      const policy = { mode: s.mode, workspaceRoot: ws, ...s.extra ? { additionalWritableRoots: [extra] } : {} }
      const argv = s.argv ?? ['bash', '-c', fill(s.command)]
      const confined = await sandbox.confine(argv, policy)
      const r = spawnSync(confined.argv[0], confined.argv.slice(1), { encoding: 'utf8', timeout: 30_000, env: { ...process.env, ...s.env } })
      const entry = {
        name: s.name,
        argv: confined.argv.map(unfill),
        enforcement: confined.enforcement,
        denialSignatures: confined.denialSignatures,
        runnerFailureRules: confined.runnerFailureRules,
        status: r.status,
        signal: r.signal,
        stdout: unfill(r.stdout),
        stderr: unfill(r.stderr),
      }
      if (s.check) entry.exists = existsSync(fill(s.check))
      if (s.compare) entry.sameAsHost = r.stdout.trim() === readlinkSync(`/proc/self/ns/${s.compare}`)
      if (s.check?.startsWith('/tmp/') || s.check?.startsWith('/dev/shm/')) rmSync(fill(s.check), { force: true })
      results.push(entry)
    }
    out.rungs[rung] = results
    await ctx.fiber.dispose()
  }
} finally {
  rmSync(base, { recursive: true, force: true })
}

const target = join(root, 'packages/sandbox/sandbox-local/testdata/dsh-golden.json')
mkdirSync(dirname(target), { recursive: true })
writeFileSync(target, `${JSON.stringify(out, null, 2)}\n`)
console.log(`wrote ${target}`)
