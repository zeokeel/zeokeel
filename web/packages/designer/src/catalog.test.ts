import { describe, expect, it } from 'vitest'
import {
  apiVersionOf,
  catalog,
  createResource,
  DESIGNABLE_KINDS,
  renameResource,
  resourceOptions,
  setMetadata,
} from './catalog.ts'
import { editResource, listResources } from './source.ts'

const SRC = `apiVersion: corp.example.org/v1
kind: Application
metadata: {name: crm, title: CRM}
spec: {timezone: Asia/Shanghai}
---
apiVersion: corp.example.org/v1
kind: Object
metadata: {name: customer, title: 客户}
spec:
  titleField: name
  schema: {properties: {name: {type: string, title: 名称}}}
---
apiVersion: corp.example.org/v1
kind: Workflow
metadata: {name: on_new, title: 新建}
spec:
  document: {dsl: '1.1.0', namespace: crm, name: on-new, version: '1.0.0'}
  do: []
`

describe('资源目录', () => {
  it('catalog 按 kind 分组（设计器支持的 kind 在前），保持文档中的顺序', () => {
    const c = catalog(listResources(SRC))
    expect(c.map((g) => [g.kind, g.items.map((i) => i.name)])).toEqual([
      ['Object', ['customer']],
      ['Workflow', ['on_new']],
      ['Application', ['crm']],
    ])
    expect(DESIGNABLE_KINDS).toEqual(['Object', 'Workflow', 'Approval', 'Form', 'View', 'Navigation'])
  })

  it('apiVersionOf 取已有资源的 apiVersion（部署的 API 组名，第 5.2.4 节）；没有资源时用默认值', () => {
    expect(apiVersionOf(listResources(SRC))).toBe('corp.example.org/v1')
    expect(apiVersionOf([])).toBe('paas.example.com/v1')
  })

  it('createResource 按 kind 生成新资源并追加到源文本', () => {
    const { text, name } = createResource(SRC, 'Object', { name: 'contract', title: '合同' })
    expect(name).toBe('contract')
    const r = listResources(text).at(-1)
    expect(r).toMatchObject({ kind: 'Object', name: 'contract' })
    expect(((r?.value ?? {}) as { apiVersion?: string }).apiVersion).toBe('corp.example.org/v1')
    const wf = createResource(text, 'Workflow', { name: 'daily', title: '每日' })
    expect(listResources(wf.text).at(-1)?.value).toMatchObject({
      spec: { document: { namespace: 'crm', name: 'daily' } },
    })
    expect(() => createResource(SRC, 'Object', { name: 'customer', title: 'x' })).toThrow()
    expect(() => createResource(SRC, 'Object', { name: 'approval', title: 'x' })).toThrow()
    const f = createResource(SRC, 'Form', { name: 'customer_form', title: '表单', object: 'customer' })
    expect(listResources(f.text).at(-1)?.value).toMatchObject({ spec: { object: 'customer' } })
  })

  it('renameResource 改 metadata.name（稳定 ID 不变）；Workflow 同步 document.name', () => {
    const out = editResource(SRC, 2, (d) => renameResource(d, 'on_created'))
    expect(listResources(out)[2]?.value).toMatchObject({
      metadata: { name: 'on_created' },
      spec: { document: { name: 'on-created' } },
    })
  })

  it('setMetadata 修改 title、description；空值删除', () => {
    const out = editResource(SRC, 1, (d) => {
      setMetadata(d, 'title', '客户档案')
      setMetadata(d, 'description', '说明')
    })
    expect(listResources(out)[1]?.value).toMatchObject({ metadata: { title: '客户档案', description: '说明' } })
    const out2 = editResource(out, 1, (d) => setMetadata(d, 'description', ''))
    expect(out2).not.toContain('description')
  })
})

describe('resourceOptions（选择框按显示名列出资源）', () => {
  it('取 metadata.title，没有时用程序名', () => {
    const rs = listResources(
      `${SRC}---\napiVersion: corp.example.org/v1\nkind: Object\nmetadata: {name: asset_assignment}\nspec: {}\n`,
    )
    expect(resourceOptions(rs, 'Object')).toEqual([
      { value: 'customer', label: '客户' },
      { value: 'asset_assignment', label: 'asset_assignment' },
    ])
  })
})
