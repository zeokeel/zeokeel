// Regenerates catalog.generated.json from an installed @earendil-works/pi-ai
// (the Go port's counterpart of DSH scripts/gen-provider-data.ts: the catalog
// pi-ai ships as data, read by catalog.go through go:embed).
//
// Usage: node scripts/gen-catalog.mjs <pi-ai package dir> > catalog.generated.json
import { readFileSync, readdirSync } from 'node:fs'
import { join } from 'node:path'
import { pathToFileURL } from 'node:url'

const base = process.argv[2]
const version = JSON.parse(readFileSync(join(base, 'package.json'), 'utf8')).version
const all = await import(pathToFileURL(join(base, 'dist/providers/all.js')).href)

// envApiKeyAuth(name, [env...]) closures are opaque at runtime; read them from source.
const apiKeyEnv = {}
const dir = join(base, 'dist/providers')
for (const file of readdirSync(dir)) {
  if (!file.endsWith('.js') || file.includes('.models.')) continue
  const source = readFileSync(join(dir, file), 'utf8')
  const id = /id:\s*"([^"]+)"/.exec(source)?.[1]
  const auth = /envApiKeyAuth\(\s*"[^"]+",\s*\[([^\]]*)\]/.exec(source)
  if (id !== undefined && auth !== null) apiKeyEnv[id] = [...auth[1].matchAll(/"([^"]+)"/g)].map(m => m[1])
}

const providers = []
for (const p of all.builtinProviders()) {
  providers.push({
    id: p.id,
    name: p.name,
    ...(p.baseUrl === undefined ? {} : { baseUrl: p.baseUrl }),
    auth: {
      ...(p.auth.apiKey ? { apiKey: { name: p.auth.apiKey.name, login: !!p.auth.apiKey.login, ...(apiKeyEnv[p.id] ? { env: apiKeyEnv[p.id] } : {}) } } : {}),
      ...(p.auth.oauth ? { oauth: { name: p.auth.oauth.name, ...(p.auth.oauth.loginLabel ? { loginLabel: p.auth.oauth.loginLabel } : {}) } } : {}),
    },
    allModels: all.getAllBuiltinModels(p.id).length,
    models: all.getBuiltinModels(p.id),
  })
}
process.stdout.write(JSON.stringify({ piAiVersion: version, providers }) + '\n')
