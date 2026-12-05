#!/usr/bin/env node
/**
 * Golden for the config-schema projector: project each published plugin's
 * native `Config` graph with the PUBLISHED `@deepseek-ai/dsh-app-boot`
 * projector and record the result, so the Go port
 * (`packages/boot/app-boot/configschema_projector.go`) can be checked field by
 * field, independent of profile composition and definition numbering.
 *
 *   node tools/dshgolden/config-schema-projector.mjs
 *
 * Writes `apps/cli/testdata/config-schema-projector.json`:
 *   { "<row name>": { schema, definitions, acceptsMissing, limitations }, ... }
 *
 * Every row name comes from the shipped `web` profile template's composition,
 * so the list covers the whole product surface. Each projection uses the
 * prefix `config`; the document renames it, the projector does not.
 */
import { readFileSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { pathToFileURL } from 'node:url'
import { fileURLToPath } from 'node:url'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const workspace = join(root, 'frontend/node_modules/')
const testdata = join(root, 'apps/cli/testdata')

const { createConfigProjector, isNativeConfigSchema } = await import(
  join(workspace, '@deepseek-ai/dsh-app-boot/lib/index.js'))

/** Row names of the shipped web composition, in first-seen order. */
const rowNames = []
for (const line of readFileSync(join(testdata, 'config-schema-rows.txt'), 'utf8').split('\n')) {
  const name = line.trim()
  if (name !== '' && !rowNames.includes(name)) rowNames.push(name)
}

// A row name is a package name, optionally with a subpath (`/tools`).
async function loadPlugin(name) {
  const [packageName, ...rest] = name.split('/').reduce((parts, part) => {
    if (part.startsWith('@')) return [...parts, part]
    return parts.length === 0 ? [part] : [parts[0] + '/' + part]
  }, [])
  void rest
  const separator = name.startsWith('@') ? name.indexOf('/', name.indexOf('/') + 1) : name.indexOf('/')
  const packagePart = separator === -1 ? name : name.slice(0, separator)
  const subpath = separator === -1 ? undefined : name.slice(separator + 1)
  const modulePath = join(workspace, packagePart, 'lib', subpath === undefined ? 'index.js' : `${subpath}.js`)
  const module = await import(pathToFileURL(modulePath).href)
  const plugin = module.default ?? module
  return plugin
}

const project = await createConfigProjector()
const output = {}
const skipped = []
for (const name of rowNames) {
  let plugin
  try {
    plugin = await loadPlugin(name)
  } catch (error) {
    skipped.push([name, String(error).slice(0, 120)])
    continue
  }
  const config = plugin !== null && (typeof plugin === 'object' || typeof plugin === 'function')
    ? plugin.Config
    : undefined
  if (!isNativeConfigSchema(config)) {
    skipped.push([name, 'no native Config export'])
    continue
  }
  const result = project(config, 'config')
  output[name] = {
    schema: result.schema,
    definitions: result.definitions,
    acceptsMissing: result.acceptsMissing,
    limitations: result.limitations,
  }
}
const dshHome = process.env.DSH_HOME ?? join(homedir(), '.dsh')
const document = `${JSON.stringify(output, null, 2)}\n`
  .split(dshHome).join('{{HOME}}')
  .split(process.cwd()).join('{{CWD}}')
writeFileSync(join(testdata, 'config-schema-projector.json'), document)
for (const [name, reason] of skipped) process.stderr.write(`skipped ${name}: ${reason}\n`)
process.stderr.write(`${Object.keys(output).length} projected, ${skipped.length} skipped\n`)