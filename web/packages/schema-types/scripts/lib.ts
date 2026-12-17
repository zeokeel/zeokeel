// 由 dsl/schemas/*.schema.json 生成 TypeScript 类型（规格第 12.2 节 packages/schema-types）。
import { readdirSync, readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { compile, type JSONSchema } from 'json-schema-to-typescript'

export const schemasDir = fileURLToPath(new URL('../../../../dsl/schemas/', import.meta.url))

export const KINDS = [
  'Action',
  'Application',
  'Approval',
  'Connector',
  'Conversion',
  'Form',
  'Inbound',
  'Navigation',
  'Object',
  'Posting',
  'PrintTemplate',
  'Prompt',
  'PublicForm',
  'Role',
  'Script',
  'View',
  'Workflow',
] as const

const BANNER = '/* 本文件由 scripts/generate.ts 从 dsl/schemas 生成，请勿手工修改；schema 变更后运行 pnpm generate。 */'

/** generateAll 为每个 kind 生成一个模块，返回 文件名 → 源码。 */
export async function generateAll(dir: string): Promise<Map<string, string>> {
  const files = new Set(readdirSync(dir))
  const out = new Map<string, string>()
  for (const kind of KINDS) {
    const file = `${kind.toLowerCase()}.schema.json`
    if (!files.has(file)) throw new Error(`缺少 ${file}`)
    const schema = JSON.parse(readFileSync(`${dir}/${file}`, 'utf8')) as JSONSchema
    // 根类型名固定为 <Kind>Resource（schema 的 title 含中文说明，不适合作为类型名）
    const root: JSONSchema = { ...schema, title: `${kind}Resource` }
    const src = await compile(root, `${kind}Resource`, {
      bannerComment: BANNER,
      additionalProperties: false,
      unknownAny: true,
      strictIndexSignatures: true,
      format: false,
      declareExternallyReferenced: true,
    })
    out.set(`${kind.toLowerCase()}.ts`, src)
  }
  return out
}
