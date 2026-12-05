// Records the Typert wire contract every published DSH package ships, for
// packages/typert/loader's artifact test (typert_artifacts_test.go).
//
// For each `@deepseek-ai/dsh-*` package in frontend/node_modules that exports
// `./typert`, imports the PUBLISHED host-face artifact
// (lib/typert.host.js), reads its `TYPERT` manifest and projects exactly the
// facts that cross the wire contract: the package identity, the reflection
// model names, and every invocation descriptor field (id/service/namespace/
// method/implementation/mode/receiver/scope/parameters/cancellation/uplink/
// result/sourceLocation). Functions (schema factories, `input`/`invoke`
// selectors) become their presence flags; nothing from the DSH source checkout
// is executed and no network request leaves the process.
//
// Usage (from the repo root): node tools/dshgolden/typert-artifacts.mjs
//
// Writes testdata/dsh/typert-artifacts.json (compact: it is machine-read).
// The `./remote` (lib/typert.remote-client.js) face of every package is
// compared field for field with its host face here, so a drift between the two
// generated faces cannot reach the golden unnoticed.

import { readdirSync, readFileSync, mkdirSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const modules = join(root, 'frontend/node_modules/@deepseek-ai')

const dshVersion = JSON.parse(readFileSync(join(modules, 'dsh/package.json'), 'utf8')).version

/** Project one codec spec without calling its factory or projection getters. */
function codec(spec) {
  if (spec === undefined) return undefined
  const fields = Object.getOwnPropertyDescriptors(spec)
  return {
    mode: spec.mode,
    ...(spec.typeSymbol === undefined ? {} : { typeSymbol: spec.typeSymbol }),
    create: typeof spec.create === 'function',
    ...(spec.decode === undefined ? {} : { decode: typeof spec.decode }),
    ...(spec.encode === undefined ? {} : { encode: typeof spec.encode }),
    // The projection bodies are payload, not descriptor fields: record their
    // presence and top-level shape only, so the golden stays a contract record.
    ...(fields.description?.value === undefined ? {} : { description: true }),
    ...(fields.jsonSchemaError?.value === undefined ? {} : { jsonSchemaError: true }),
    ...(fields.jsonSchema?.value === undefined ? {} : { jsonSchemaKeys: Object.keys(fields.jsonSchema.value).sort() }),
  }
}

/** Project one parameter descriptor. */
function parameter(spec) {
  return {
    name: spec.name,
    ...(spec.description === undefined ? {} : { description: true }),
    ...(spec.wire === undefined ? {} : { wire: spec.wire }),
    source: spec.source,
    ...(spec.lookup === undefined ? {} : { lookup: spec.lookup }),
    codec: codec(spec.codec),
    ...(spec.strictCodec === undefined ? {} : { strictCodec: codec(spec.strictCodec) }),
    ...(spec.acceptsUndefined === undefined ? {} : { acceptsUndefined: spec.acceptsUndefined }),
  }
}

/** Project one invocation descriptor. */
function invocation(descriptor) {
  const receiver = descriptor.invocation
  return {
    id: descriptor.id,
    service: descriptor.service,
    namespace: descriptor.namespace,
    method: descriptor.method,
    ...(descriptor.implementation === undefined ? {} : { implementation: descriptor.implementation }),
    ...(descriptor.mode === undefined ? {} : { mode: descriptor.mode }),
    invocation: {
      kind: receiver.kind,
      ...(receiver.kind === 'context'
        ? { context: receiver.context, wire: receiver.wire, codec: codec(receiver.codec) }
        : {}),
    },
    ...(descriptor.scope === undefined ? {} : { scope: { context: descriptor.scope.context, wire: descriptor.scope.wire } }),
    parameters: descriptor.parameters.map(parameter),
    ...(descriptor.uplink === undefined ? {} : { uplink: { codec: codec(descriptor.uplink.codec) } }),
    ...(descriptor.cancellation === undefined ? {} : { cancellation: { parameter: descriptor.cancellation.parameter } }),
    result: codec(descriptor.result),
    ...(descriptor.description === undefined ? {} : { description: true }),
    ...(descriptor.sourceLocation === undefined
      ? {}
      : { sourceLocation: { file: descriptor.sourceLocation.file, line: descriptor.sourceLocation.line, column: descriptor.sourceLocation.column } }),
    input: typeof descriptor.input === 'function',
    invoke: typeof descriptor.invoke === 'function',
  }
}

/** Project the reflection model names and member shapes. */
function model(source) {
  const members = (list) => (list ?? []).map((member) => ({ kind: member.kind, name: member.name, signature: member.signature.length > 0 }))
  const types = (list) => (list ?? []).map((type) => ({ name: type.name, declaration: type.declaration.length > 0 }))
  // Documentation prose (description/summary/jsDoc/tags/declarations) is not a
  // wire field: record that the entry carries it, not its text.
  const documentation = (entry) => ({ documented: entry.tags.length > 0 || entry.description !== undefined || entry.jsDoc !== undefined })
  return {
    services: (source.services ?? []).map((service) => ({
      ...documentation(service),
      key: service.key,
      exportName: service.exportName,
      members: members(service.members),
      types: types(service.types),
    })),
    events: (source.events ?? []).map((event) => ({
      ...documentation(event),
      name: event.name,
      ...(event.mode === undefined ? {} : { mode: event.mode }),
      signature: event.signature.length > 0,
    })),
    objects: (source.objects ?? []).map((object) => ({
      ...documentation(object),
      name: object.name,
      exportName: object.exportName,
      members: members(object.members),
      types: types(object.types),
    })),
  }
}

const packages = []
let remoteClientMatches = 0
for (const directory of readdirSync(modules).sort()) {
  const pkgPath = join(modules, directory, 'package.json')
  let pkg
  try {
    pkg = JSON.parse(readFileSync(pkgPath, 'utf8'))
  } catch {
    continue
  }
  if (pkg.exports?.['./typert'] === undefined) continue
  const artifactOf = (spec) => (typeof spec === 'string' ? spec : spec.default)
  const manifest = (await import(pathToFileURL(join(modules, directory, artifactOf(pkg.exports['./typert']))).href)).TYPERT
  // The client face is generated from the same FaceModel: its descriptors must
  // equal the host face field for field, which is what the Go port's descriptor
  // vocabulary and registry validation are checked against.
  if (pkg.exports['./remote'] !== undefined) {
    const remote = (await import(pathToFileURL(join(modules, directory, artifactOf(pkg.exports['./remote']))).href)).TYPERT_REMOTE
    const projected = remote.descriptors.map(invocation)
    const host = (manifest.invocations ?? []).map(invocation)
    if (JSON.stringify(projected) !== JSON.stringify(host)) {
      throw new Error(`${pkg.name}: host and remote-client descriptors differ`)
    }
    remoteClientMatches += 1
  }
  packages.push({
    package: manifest.package,
    face: manifest.face,
    schemas: (manifest.schemas ?? []).map((schema) => ({ name: schema.name, create: typeof schema.create })),
    model: model(manifest.model),
    invocations: (manifest.invocations ?? []).map(invocation),
  })
}

const target = join(root, 'testdata/dsh/typert-artifacts.json')
mkdirSync(dirname(target), { recursive: true })
writeFileSync(target, `${JSON.stringify({ dshVersion, remoteClientMatches, packages })}\n`)
console.log(`typert-artifacts: ${String(packages.length)} packages, ${String(packages.reduce((count, pkg) => count + pkg.invocations.length, 0))} invocations, ${String(remoteClientMatches)} host/remote-client pairs identical -> ${target}`)