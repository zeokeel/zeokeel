#!/usr/bin/env node
/**
 * Golden for the `zeokeel` launcher's argv surface: a transcription of DSH
 * `apps/cli/src/args.ts` onto the published `commander` package, run over a
 * fixed corpus so the Go port (`apps/cli/args.go`) can be checked byte for
 * byte on help text, resolution, and exit codes.
 *
 *   node tools/dshgolden/cli-args.mjs > apps/cli/testdata/cli-args.json
 */
import { createRequire } from 'node:module'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

// Only the PUBLISHED commander package from frontend/node_modules is loaded;
// nothing from the DSH source checkout runs.
const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const require = createRequire(join(root, 'frontend/node_modules/'))
const { Command, CommanderError, InvalidArgumentError } = require('commander')

const NAME = 'zeokeel'
const VERSION = '1.2.3'

const HELP_EXAMPLES = `
Examples:
  zeokeel web                               boot the web profile (same as: zeokeel --profile web)
  zeokeel rescue --from-default-profile web
                                            recreate rescue from the shipped web template, then boot it
  zeokeel headless "run the tests"          answer one task, print the result, and exit
  zeokeel tui --patch ./extra.yml           boot a custom profile with one extra overlay
  zeokeel tui --resume <session>            arguments after the launcher flags reach the app
  zeokeel web --help                        the web app's own flags and help
  zeokeel plugin --profile web list         list, enable, disable, or configure a profile's rows
`

const collect = (value, previous = []) => [...previous, value]

function selectProfile(value, previous) {
  if (previous !== undefined) throw new InvalidArgumentError('select a profile only once')
  return value
}

function rejectElectronProfile(program, profile) {
  if (profile.toLowerCase() === 'desktop') {
    program.error('error: profile "desktop" is managed exclusively by the ZeoKeel desktop application')
  }
}

function resolveBoot(program, profile, options, args) {
  const patches = options.patch ?? []
  if (patches.includes('')) program.error('error: --patch needs a path')
  if (options.fromDefaultProfile === '') program.error('error: --from-default-profile needs a name')
  const dumps = [options.dumpConfig, options.dumpDefaultConfig, options.dumpConfigSchema].filter(Boolean)
  if (dumps.length === 0) {
    return { mode: 'profile', profile, fromDefaultProfile: options.fromDefaultProfile, patches, args }
  }
  if (dumps.length > 1) {
    program.error('error: --dump-config, --dump-default-config, and --dump-config-schema are mutually exclusive')
  }
  if (args.length > 0) {
    program.error(`error: config dumps take no app arguments, got ${args.map(argument => JSON.stringify(argument)).join(' ')}`)
  }
  if (options.dumpConfigSchema === true) {
    return { mode: 'dump-config-schema', profile, fromDefaultProfile: options.fromDefaultProfile, patches }
  }
  const defaultOnly = options.dumpDefaultConfig === true
  if (defaultOnly && patches.length > 0) {
    program.error('error: --dump-default-config prints the bundle layers and takes no --patch')
  }
  return { mode: 'dump-config', profile, fromDefaultProfile: options.fromDefaultProfile, defaultOnly, patches }
}

function parseDshArgs(argv, version, manageDesktopProfile = false) {
  const first = argv[0]
  let resolved
  const program = new Command()
  program
    .name(NAME)
    .version(version, '-V, --version', 'output the version number')
    .usage('[--profile] <name> [options] [app-args...]\n       zeokeel plugin --profile <name> <plugin-args...>')
    .description('zeokeel: boot a DeepSeek Harness profile — an ordered stack of plugin-bundle patch layers under your own overrides.')
    .addHelpText('after', HELP_EXAMPLES)
    .exitOverride()
    .helpOption(false)
    .helpCommand(false)
    .allowUnknownOption()
    .passThroughOptions()
    .enablePositionalOptions()
    .argument('[args...]', 'arguments for the booted profile\'s app (see: zeokeel --profile <name> --help)')
    .option('--profile <name>', 'the profile under $ZEOKEEL_HOME/profiles to boot', selectProfile)
    .option('--from-default-profile <name>', 'replace a custom profile with a fresh copy of a shipped profile template')
    .option('--patch <path>', 'extra patch-list overlay applied after the profile layer (repeatable)', collect)
    .option('--dump-config', 'print the composed profile tree and exit')
    .option('--dump-config-schema', 'print JSON Schema for profile entries and patches without mounting')
    .option('--dump-default-config', 'print the profile tree without its user layer or --patch overlays and exit')
    .action((args, options) => {
      if (options.profile === undefined) {
        if (args.some(argument => argument === '-h' || argument === '--help')) program.help()
        program.error('error: --profile <name> is required')
      }
      const profile = options.profile
      if (profile === '') program.error('error: --profile needs a name')
      rejectElectronProfile(program, profile)
      resolved = resolveBoot(program, profile, options, args)
    })

  if (first === 'plugin') {
    const plugin = program.command('plugin').description('manage a profile\'s plugins: compiled-in rows can be listed, enabled, disabled, and configured from the command line')
    plugin
      .helpOption('-h, --help', 'show this help')
      .passThroughOptions()
      .requiredOption('--profile <name>', 'the profile whose plugins to manage (initialized on first use)', selectProfile)
      .allowUnknownOption()
      .argument('[args...]', 'plugin command and its arguments (list, enable <entry-id>, disable <entry-id>, config <entry-id> [json])')
      .action((args, options) => {
        if (options.profile === '') program.error('error: --profile needs a name')
        if (!manageDesktopProfile) rejectElectronProfile(plugin, options.profile)
        if (args.length === 0) program.error('error: plugin needs a command (list, enable <entry-id>, disable <entry-id>, config <entry-id> [json])')
        resolved = { mode: 'plugin', profile: options.profile.toLowerCase() === 'desktop' ? 'desktop' : options.profile, args }
      })
  }

  try {
    const expanded = first !== undefined && !first.startsWith('-') && first !== 'plugin'
      ? ['--profile', ...argv]
      : argv
    program.parse(expanded, { from: 'user' })
  } catch (error) {
    if (!(error instanceof CommanderError)) throw error
    return { mode: 'exit', exitCode: error.exitCode }
  }
  if (resolved === undefined) throw new Error('zeokeel: no invocation resolved')
  return resolved
}

const cases = [
  ['--profile', 'tui'],
  ['--profile', 'tui', '--patch', 'a.yml', '--patch', 'b.yml'],
  ['--profile', 'rescue', '--from-default-profile', 'web'],
  ['web'],
  ['web', '--patch', 'web.yml'],
  ['--profile', 'tui', '--resume', 'abc'],
  ['--profile', 'web', '-h'],
  ['web', '--host', '127.0.0.1', '--port', '8080', '--no-open', '--future-web-flag'],
  ['--profile', 'headless', 'run', 'the', 'tests'],
  ['--profile', 'tui', '--patch', 'a.yml', '--resume', 'b', '--patch', 'late.yml'],
  ['--profile', 'rescue', '--resume', 'abc', '--from-default-profile', 'web'],
  ['web', '--from-default-profile', 'web'],
  ['web', '--help'],
  ['--profile', 'plugin'],
  ['--profile', 'x', 'plugin', 'add', 'y'],
  ['headless', 'web'],
  ['--patch', 'a.yml', 'tui'],
  ['--', 'tui'],
  [''],
  ['desktop'],
  ['Desktop'],
  ['DESKTOP'],
  ['custom', '--patch='],
  ['custom', '--from-default-profile='],
  ['custom', '--dump-config', '--dump-default-config'],
  ['custom', '--dump-default-config', '--patch', 'a.yml'],
  ['custom', '--dump-config', 'task'],
  ['-V'],
  ['--version'],
  ['custom', '-V'],
  ['--profile', 'sdk', '--dump-default-config', '-V'],
  ['custom', 'task', '-V'],
  ['web', '--profile', 'tui'],
  ['--profile', 'web', '--profile', 'tui'],
  ['--profile=web', '--profile=web'],
  ['plugin', '--profile', 'web', '--profile', 'tui', 'add', 'x'],
  ['web', 'task', '--profile', 'tui'],
  ['plugin', '--profile', 'tui', 'add', 'turtle-ui'],
  ['plugin', '--profile', 'tui', 'remove', 'turtle-ui'],
  ['plugin', '--profile', 'tui', 'why', '@deepseek-ai/cordis'],
  ['plugin', '--profile', 'tui', 'add', '--save-dev', 'x'],
  ['plugin', '--profile', 'tui', 'add', '--help'],
  ['plugin', '--profile', 'tui', 'add', '-h', '--profile', 'x'],
  ['plugin', '--profile', 'tui', '--filter', 'x', '--profile', 'y', 'add', 'z'],
  ['plugin', 'add', 'x', '--profile', 'tui'],
  ['plugin', '--filter', 'x', 'add', '--profile', 'tui'],
  ['plugin', '--help'],
  ['plugin', '-h'],
  ['plugin', '--profile', 'tui', '--help'],
  ['plugin', '--profile', 'tui', '--filter', 'x', 'add', '--help'],
  ['plugin', '--profile', 'tui', 'list'],
  ['plugin', '--profile', 'tui', 'enable', 'agent-loop'],
  ['plugin', '--profile', 'tui', 'disable', 'agent-loop'],
  ['plugin', '--profile', 'tui', 'config', 'agent-loop'],
  ['plugin', '--profile', 'tui', 'config', 'agent-loop', '{"mode":"strict"}'],
  ['plugin', '--profile', 'tui', 'install', 'x'],
  ['plugin', '--profile', 'tui', 'uninstall', 'x'],
  ['--profile', 'web', '--dump-config'],
  ['--profile', 'web', '--dump-default-config'],
  ['--profile', 'rescue', '--from-default-profile', 'web', '--dump-config'],
  ['--profile', 'tui', '--dump-config', '--patch', 'x.yml'],
  ['web', '--dump-config'],
  ['web', '--dump-default-config'],
  ['--profile', 'web', '--dump-config-schema'],
  ['rescue', '--from-default-profile', 'web', '--patch', 'first.yml', '--dump-config-schema', '--patch', 'second.json'],
  ['web', '--port', '8080', '--dump-config-schema'],
  ['web', '--dump-config', '--dump-default-config'],
  ['--profile', 'web', '--dump-default-config', '--dump-config'],
  ['--dump-config-schema'],
  ['desktop', '--dump-config-schema'],
  ['web', '--dump-config-schema', 'task'],
  ['web', '--dump-config-schema', '--port', '8080'],
  ['web', '--dump-config-schema', '--help'],
  ['web', '--dump-config-schema', '--', '--patch', 'late.yml'],
  ['web', '--dump-config-schema', '--patch='],
  ['rescue', '--dump-config-schema', '--from-default-profile='],
  [],
  ['--config', 'c.yml'],
  ['-p', 'task'],
  ['--profile', ''],
  ['--profile', 'x', '--from-default-profile='],
  ['--profile', 'x', '--from-default-profile'],
  ['--profile', 'x', '--patch='],
  ['--dump-config'],
  ['--profile', 'x', '--dump-config', '--dump-default-config'],
  ['--profile', 'x', '--dump-default-config', '--patch', 'p.yml'],
  ['--profile', 'x', '--dump-config', 'task'],
  ['--bogus'],
  ['web', '--dump-config', '--dump-default-config'],
  ['web', '--dump-default-config', '--patch', 'w.yml'],
  ['web', '--patch='],
  ['web', '--dump-config', '--port', '8080'],
  ['--profile', 'web', '--dump-config', '-h'],
  ['plugin', 'add', 'x'],
  ['plugin', '--profile', 'tui'],
  ['plugin', '--profile', ''],
  ['--profile', 'desktop'],
  ['--profile', 'Desktop'],
  ['--profile', 'DESKTOP'],
  ['--profile', 'desktop', '--dump-config'],
  ['plugin', '--profile', 'desktop', 'add', 'x'],
  ['plugin', '--profile', 'Desktop', 'add', 'x'],
  ['--from-default-profile', 'web', 'plugin', '--profile', 'x', 'add', 'y'],
  ['--help'],
  ['-h'],
  ['plugin'],
  ['plugin', '-V'],
  ['plugin', '--profile', 'web', '--', 'list'],
  ['plugin', '--', '--help'],
  ['plugin', '--profile', 'web', '--help', 'add'],
  ['--profile', 'web', '--', '--patch', 'late.yml'],
  ['--profile', 'x', '--patch'],
  ['web', '--profile'],
  ['--profile=sdk', 'task'],
  ['plugin', '--profile', 'sdk', 'config', 'agent-loop', 'a b'],
]

function capture(argv) {
  const stdout = []
  const stderr = []
  const write = process.stdout.write
  const writeErr = process.stderr.write
  process.stdout.write = chunk => { stdout.push(String(chunk)); return true }
  process.stderr.write = chunk => { stderr.push(String(chunk)); return true }
  let result
  try {
    result = parseDshArgs(argv, VERSION)
  } finally {
    process.stdout.write = write
    process.stderr.write = writeErr
  }
  const record = { argv, mode: result.mode }
  for (const key of ['profile', 'fromDefaultProfile', 'patches', 'defaultOnly', 'args', 'exitCode']) {
    if (result[key] !== undefined) record[key] = result[key]
  }
  record.stdout = stdout.join('')
  record.stderr = stderr.join('')
  return record
}

const records = cases.map(capture)
process.stdout.write(`${JSON.stringify({ version: VERSION, cases: records }, null, 2)}\n`)