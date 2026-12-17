import { describe, expect, it } from 'vitest'
import {
  addResource,
  editResource,
  findResource,
  joinDocs,
  listResources,
  removeResource,
  replaceResourceText,
  resourceText,
  splitDocs,
} from './source.ts'

const SRC = `# 应用 DSL
apiVersion: paas.example.com/v1
kind: Application
metadata:
  name: crm
  title: 客户关系管理
spec:
  timezone: Asia/Shanghai
---
apiVersion: paas.example.com/v1
kind: Object
metadata:
  name: customer   # 客户
  id: obj_1
  title: 客户
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 名称}
---
apiVersion: paas.example.com/v1
kind: View
metadata:
  name: customer_list
  title: 客户列表
spec:
  object: customer
  type: table
`

describe('splitDocs / joinDocs（多文档 YAML 按 --- 分段，原文往返不变）', () => {
  it('拼接后与原文完全一致', () => {
    const parts = splitDocs(SRC)
    expect(parts).toHaveLength(3)
    expect(joinDocs(parts)).toBe(SRC)
    expect(parts[1]?.startsWith('---\n')).toBe(true)
  })

  it('开头的 --- 与文档结束标记 ...', () => {
    const src = '---\nkind: A\n...\n---\nkind: B\n'
    const parts = splitDocs(src)
    expect(joinDocs(parts)).toBe(src)
    expect(listResources(src).map((r) => r.kind)).toEqual(['A', 'B'])
  })

  it('块标量中缩进的 --- 不分段', () => {
    const src = 'kind: Script\nspec:\n  source: |\n    ---\n    x\n'
    expect(splitDocs(src)).toHaveLength(1)
  })

  it('空文本没有资源', () => {
    expect(listResources('')).toEqual([])
    expect(listResources('# 只有注释\n')).toEqual([])
  })
})

describe('listResources', () => {
  it('列出 kind、name、id 与解析后的值', () => {
    const rs = listResources(SRC)
    expect(rs.map((r) => [r.index, r.kind, r.name, r.id])).toEqual([
      [0, 'Application', 'crm', undefined],
      [1, 'Object', 'customer', 'obj_1'],
      [2, 'View', 'customer_list', undefined],
    ])
    expect(rs[1]?.value).toMatchObject({ spec: { titleField: 'name' } })
    expect(rs[1]?.startLine).toBe(10)
  })

  it('语法错误的文档带 errors，不影响其他文档', () => {
    const rs = listResources('kind: A\nmetadata: {name: a\n---\nkind: B\nmetadata: {name: b}\n')
    expect(rs[0]?.errors.length).toBeGreaterThan(0)
    expect(rs[1]).toMatchObject({ kind: 'B', name: 'b', errors: [] })
  })

  it('findResource 按 kind + name 查找', () => {
    expect(findResource(SRC, 'Object', 'customer')?.index).toBe(1)
    expect(findResource(SRC, 'Object', 'nope')).toBeUndefined()
  })
})

describe('editResource（只重写被修改的文档，保留注释与键顺序）', () => {
  it('修改一个文档，其他文档原文不变', () => {
    const out = editResource(SRC, 1, (doc) => {
      doc.setIn(['metadata', 'title'], '客户档案')
    })
    const before = splitDocs(SRC)
    const after = splitDocs(out)
    expect(after[0]).toBe(before[0])
    expect(after[2]).toBe(before[2])
    expect(after[1]).toContain('# 客户')
    expect(after[1]).toContain('title: 客户档案')
    expect(after[1]?.startsWith('---\n')).toBe(true)
    // 键顺序不变：metadata 仍在 spec 之前，name 在 id 之前
    const t = after[1] ?? ''
    expect(t.indexOf('name: customer')).toBeLessThan(t.indexOf('id: obj_1'))
    expect(t.indexOf('metadata:')).toBeLessThan(t.indexOf('spec:'))
    // 流式映射保持紧凑写法
    expect(t).toContain('name: {type: string, title: 名称}')
  })

  it('长 CEL 表达式不折行', () => {
    const long = `self.a > 0 && ${'self.b > 1 && '.repeat(20)}true`
    const out = editResource(SRC, 1, (doc) => {
      doc.setIn(['spec', 'note'], long)
    })
    expect(out).toContain(long)
  })

  it('没有实际修改时原文不变（不因重新序列化产生格式差异）', () => {
    const src = 'kind:   A   # x\nmetadata: { name: a }\n'
    expect(editResource(src, 0, (d) => d.deleteIn(['nope']))).toBe(src)
  })

  it('不存在的序号原样返回', () => {
    expect(editResource(SRC, 9, () => {})).toBe(SRC)
  })
})

describe('增删资源与单个资源的 YAML 文本', () => {
  it('addResource 追加到末尾', () => {
    const out = addResource(SRC, {
      apiVersion: 'paas.example.com/v1',
      kind: 'Form',
      metadata: { name: 'f', title: 'F' },
      spec: { object: 'customer', uischema: { type: 'VerticalLayout', elements: [] } },
    })
    const rs = listResources(out)
    expect(rs).toHaveLength(4)
    expect(rs[3]).toMatchObject({ kind: 'Form', name: 'f' })
    expect(out.startsWith(SRC)).toBe(true)
  })

  it('addResource 到空文本不加分隔符', () => {
    const out = addResource('', { kind: 'A', metadata: { name: 'a' } })
    expect(out.startsWith('---')).toBe(false)
    expect(listResources(out)[0]?.name).toBe('a')
  })

  it('removeResource 删除文档，其余原文不变', () => {
    const out = removeResource(SRC, 1)
    expect(listResources(out).map((r) => r.kind)).toEqual(['Application', 'View'])
    expect(out).toContain('# 应用 DSL')
  })

  it('removeResource 删除第一个文档时下一个文档成为开头', () => {
    const out = removeResource(SRC, 0)
    expect(listResources(out).map((r) => r.kind)).toEqual(['Object', 'View'])
  })

  it('resourceText 不含分隔符；replaceResourceText 写回', () => {
    const t = resourceText(SRC, 2)
    expect(t.startsWith('apiVersion')).toBe(true)
    const out = replaceResourceText(SRC, 2, t.replace('table', 'kanban'))
    expect(listResources(out)[2]?.value).toMatchObject({ spec: { type: 'kanban' } })
    expect(splitDocs(out)[1]).toBe(splitDocs(SRC)[1])
  })
})
