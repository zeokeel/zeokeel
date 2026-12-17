import { describe, expect, it } from 'vitest'
import { objectSnippets } from './snippets.ts'

const src = `apiVersion: zeokeel.io/v1
kind: Object
metadata: { name: customer, id: obj_1, title: 客户 }
spec:
  schema:
    type: object
    properties:
      name: { type: string, title: 名称 }
      owner_deal: { type: string, x-zeokeel-ref: { object: deal } }
      total: { type: number, x-zeokeel-rollup: { relation: deals } }
---
apiVersion: zeokeel.io/v1
kind: Role
metadata: { name: sales }
`

describe('objectSnippets（分步构建 "常用对象" 片段，来自模板）', () => {
  it('只取对象；去掉稳定 ID 与依赖其他对象的字段（关联、汇总）；按名称去重并排除已有对象', () => {
    const s = objectSnippets([src, src], [])
    expect(s).toHaveLength(1)
    expect(s[0]?.name).toBe('customer')
    expect(s[0]?.title).toBe('客户')
    const v = s[0]?.value as {
      metadata: Record<string, unknown>
      spec: { schema: { properties: Record<string, unknown> } }
    }
    expect(v.metadata.id).toBeUndefined()
    expect(Object.keys(v.spec.schema.properties)).toEqual(['name'])
    expect(objectSnippets([src], ['customer'])).toEqual([])
  })
})
