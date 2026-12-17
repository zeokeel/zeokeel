import { readdirSync, readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { generateAll, KINDS, schemasDir } from '../scripts/lib.ts'

describe('由 dsl/schemas 生成 TypeScript 类型（第 12.2 节 schema-types）', () => {
  it('覆盖全部 kind（与 dsl/schemas 一致，含 Inbound、PublicForm、PrintTemplate）', () => {
    const fromSchemas = readdirSync(schemasDir)
      .filter((f) => f.endsWith('.schema.json'))
      .map(
        (f) =>
          (JSON.parse(readFileSync(`${schemasDir}/${f}`, 'utf8')) as { properties: { kind: { const: string } } })
            .properties.kind.const,
      )
    expect([...KINDS].sort()).toEqual(fromSchemas.sort())
    expect(KINDS).toContain('PrintTemplate')
  })

  it('每个 kind 生成 <Kind>Resource 根类型', async () => {
    const out = await generateAll(schemasDir)
    for (const kind of KINDS) {
      const src = out.get(`${kind.toLowerCase()}.ts`)
      expect(src, kind).toBeDefined()
      expect(src).toContain(`export interface ${kind}Resource`)
    }
  })

  it('已提交的生成文件与 dsl/schemas 一致（schema 变更后需运行 pnpm generate）', async () => {
    const out = await generateAll(schemasDir)
    for (const [file, src] of out) {
      const committed = readFileSync(new URL(`./generated/${file}`, import.meta.url), 'utf8')
      expect(committed, file).toBe(src)
    }
  })
})
