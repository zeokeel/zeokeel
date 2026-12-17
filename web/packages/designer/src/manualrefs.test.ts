// biome-ignore-all lint/suspicious/noTemplateCurlyInString: Open Workflow 运行时表达式 ${ … }
import { describe, expect, it } from 'vitest'
import { findManualRefs } from './references.ts'
import { resourceText } from './source.ts'

const SRC = `apiVersion: paas.example.com/v1
kind: Application
metadata: {name: crm, title: CRM}
spec: {}
---
apiVersion: paas.example.com/v1
kind: Role
metadata: {name: sales, title: 销售}
spec:
  permissions:
    - objects: ['*']
      actions: [read]
      rows:
        - {scope: field, field: amount}
        - {filter: "self.amount < 10 && self.name != 'amount'"}
      when: "self.other > 0"
    - {objects: [deal], actions: [read], rows: [{filter: "self.amount < 1"}]}
---
apiVersion: paas.example.com/v1
kind: Workflow
metadata: {name: wf, title: 流程}
spec:
  do:
    - a:
        set: {x: '\${ input.record.amount * 2 }', y: '\${ input.record.amounts }', z: 'amount 文本'}
`

describe('findManualRefs（改名后需要手动确认的位置）', () => {
  const refs = findManualRefs(SRC, 'amount')

  it('"*" 权限条目中的 rows.field 与 CEL；流程中 ${…} 表达式里的同名标识符', () => {
    expect(refs.map((r) => [r.resource, r.path])).toEqual([
      ['Role/sales', '/spec/permissions/0/rows/0/field'],
      ['Role/sales', '/spec/permissions/0/rows/1/filter'],
      ['Workflow/wf', '/spec/do/0/a/set/x'],
    ])
    expect(refs[1]?.snippet).toBe("self.amount < 10 && self.name != 'amount'")
  })

  it('行号对应该资源 YAML 视图中的行', () => {
    for (const r of refs) {
      const line = resourceText(SRC, r.index).split('\n')[r.line - 1] ?? ''
      expect(line, r.path).toContain(r.snippet.slice(0, 10))
    }
  })
})
