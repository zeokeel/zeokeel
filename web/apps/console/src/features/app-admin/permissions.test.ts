import { listResources } from '@zeokeel/designer'
import { describe, expect, it } from 'vitest'
import { addRole, permissionMatrix, setPermission, setScope } from './permissions.ts'

const APP = `apiVersion: paas.example.com/v1
kind: Application
metadata:
  name: crm
  title: 客户管理
`
const OBJ = (name: string, title: string) => `apiVersion: paas.example.com/v1
kind: Object
metadata:
  name: ${name}
  title: ${title}
spec:
  schema:
    type: object
    properties:
      name: {type: string}
`
const ROLE = `apiVersion: paas.example.com/v1
kind: Role
metadata:
  name: sales
  title: 销售
spec:
  # 销售的权限
  permissions:
    - objects: [customer, contract]
      actions: [read, create, update]
      rows:
        - scope: owner
    - objects: [customer]
      actions: [read, assign]
      rows:
        - filter: "!has(self.owner_id)"
`
const SRC = [APP, OBJ('customer', '客户'), OBJ('contract', '合同'), OBJ('ticket', '工单'), ROLE].join('---\n')

const permsOf = (src: string, role = 'sales') =>
  (listResources(src).find((r) => r.kind === 'Role' && r.name === role)?.value.spec as { permissions?: unknown[] })
    ?.permissions

describe('permissionMatrix', () => {
  it('列出角色与对象（显示名），按条目合并动作与数据范围', () => {
    const m = permissionMatrix(SRC)
    expect(m.roles.map((r) => [r.name, r.title])).toEqual([['sales', '销售']])
    expect(m.objects.map((o) => [o.name, o.title])).toEqual([
      ['customer', '客户'],
      ['contract', '合同'],
      ['ticket', '工单'],
    ])
    const contract = m.cell('sales', 'contract')
    expect(contract.actions).toEqual({ read: true, create: true, update: true, delete: false })
    expect(contract.scope).toBe('owner')
    expect(contract.locked).toBe(false)
    // 客户另有公海条目（filter）：数据范围为自定义
    expect(m.cell('sales', 'customer').scope).toBe('custom')
    const ticket = m.cell('sales', 'ticket')
    expect(ticket.actions).toEqual({ read: false, create: false, update: false, delete: false })
    expect(ticket.scope).toBe('all')
  })

  it('objects 或 actions 为 "*" 的条目使单元格锁定（只能在高级中编辑）', () => {
    const src = SRC.replace('- objects: [customer, contract]', '- objects: "*"')
    const m = permissionMatrix(src)
    expect(m.cell('sales', 'ticket').locked).toBe(true)
    expect(m.cell('sales', 'ticket').actions.read).toBe(true)
  })

  it('字段限制与动作条件标记为 extra', () => {
    const src = SRC.replace('      rows:\n        - scope: owner\n', '      fields:\n        deny: [name]\n')
    expect(permissionMatrix(src).cell('sales', 'contract').extra).toBe(true)
    expect(permissionMatrix(SRC).cell('sales', 'contract').extra).toBe(false)
  })
})

describe('setPermission', () => {
  it('授予：已有只含该对象的条目时追加动作，保留注释', () => {
    const src = SRC.replace(
      '- objects: [customer]\n      actions: [read, assign]',
      '- objects: [ticket]\n      actions: [read]',
    )
    const next = setPermission(src, 'sales', 'ticket', 'delete', true)
    expect(next).toContain('# 销售的权限')
    expect(permissionMatrix(next).cell('sales', 'ticket').actions.delete).toBe(true)
    expect(permsOf(next)).toHaveLength(2)
  })

  it('授予：没有合适条目时新增条目（数据范围沿用当前范围）', () => {
    const next = setPermission(SRC, 'sales', 'ticket', 'read', true)
    expect(permsOf(next)?.at(-1)).toEqual({ objects: ['ticket'], actions: ['read'] })
    const m = permissionMatrix(next)
    expect(m.cell('sales', 'ticket').actions.read).toBe(true)
    expect(m.cell('sales', 'ticket').scope).toBe('all')
  })

  it('撤销：多对象条目先拆分，其他对象不受影响', () => {
    const next = setPermission(SRC, 'sales', 'contract', 'update', false)
    const m = permissionMatrix(next)
    expect(m.cell('sales', 'contract').actions).toEqual({ read: true, create: true, update: false, delete: false })
    expect(m.cell('sales', 'contract').scope).toBe('owner')
    expect(m.cell('sales', 'customer').actions.update).toBe(true)
    expect(next).toContain('# 销售的权限')
  })

  it('撤销：条目的动作被清空时删除该条目', () => {
    let next = SRC
    for (const a of ['read', 'create', 'update'] as const) next = setPermission(next, 'sales', 'contract', a, false)
    const m = permissionMatrix(next)
    expect(m.cell('sales', 'contract').actions).toEqual({ read: false, create: false, update: false, delete: false })
    // 剩下：客户的原条目（已拆分）与公海条目
    expect(permsOf(next)).toHaveLength(2)
  })

  it('无变化时原文不变；锁定的单元格抛错', () => {
    expect(setPermission(SRC, 'sales', 'contract', 'read', true)).toBe(SRC)
    const locked = SRC.replace('- objects: [customer, contract]', '- objects: "*"')
    expect(() => setPermission(locked, 'sales', 'ticket', 'read', false)).toThrow()
  })

  it('角色没有 permissions 时创建', () => {
    const src = `${SRC}---\napiVersion: paas.example.com/v1\nkind: Role\nmetadata:\n  name: viewer\n  title: 只读\n`
    const next = setPermission(src, 'viewer', 'ticket', 'read', true)
    expect(permissionMatrix(next).cell('viewer', 'ticket').actions.read).toBe(true)
  })
})

describe('setScope', () => {
  it('改为本部门：拆分后写 rows；改为全部：删除 rows', () => {
    let next = setScope(SRC, 'sales', 'contract', 'department')
    let m = permissionMatrix(next)
    expect(m.cell('sales', 'contract').scope).toBe('department')
    expect(m.cell('sales', 'customer').scope).toBe('custom')
    next = setScope(next, 'sales', 'contract', 'all')
    m = permissionMatrix(next)
    expect(m.cell('sales', 'contract').scope).toBe('all')
    expect(m.cell('sales', 'contract').actions.read).toBe(true)
  })

  it('自定义范围不可在矩阵中修改', () => {
    expect(() => setScope(SRC, 'sales', 'customer', 'all')).toThrow()
  })
})

describe('addRole', () => {
  it('追加 Role 资源；名称校验与重名', () => {
    const next = addRole(SRC, 'viewer', '只读')
    const r = listResources(next).find((x) => x.kind === 'Role' && x.name === 'viewer')
    expect(r?.value.metadata).toEqual({ name: 'viewer', title: '只读' })
    expect(r?.value.apiVersion).toBe('paas.example.com/v1')
    expect(() => addRole(next, 'viewer', '重复')).toThrow()
    expect(() => addRole(SRC, 'admin', '管理员')).toThrow()
    expect(() => addRole(SRC, 'Bad-Name', 'x')).toThrow()
  })
})
