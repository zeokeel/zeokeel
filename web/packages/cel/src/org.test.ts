import { describe, expect, it } from 'vitest'
import { createCel, createStaticOrg } from './index.ts'

// 组织关系：a1 ← a2 ← a3，a4 无上级；d1 ⊃ d2 ⊃ d3，d4 独立
const org = createStaticOrg({
  managers: { a2: 'a1', a3: 'a2' },
  departments: { d1: '', d2: 'd1', d3: 'd2', d4: '' },
  members: { a1: ['d1'], a2: ['d2'], a3: ['d3'], a4: ['d4'] },
})

describe('createStaticOrg（第 5.15.2 节 isSubordinateOf / inDepartment）', () => {
  it('isSubordinateOf：直接与间接下属；自己不是自己的下属；反向为 false', () => {
    expect(org.isSubordinateOf('a2', 'a1')).toBe(true)
    expect(org.isSubordinateOf('a3', 'a1')).toBe(true)
    expect(org.isSubordinateOf('a1', 'a1')).toBe(false)
    expect(org.isSubordinateOf('a1', 'a2')).toBe(false)
    expect(org.isSubordinateOf('a4', 'a1')).toBe(false)
    expect(org.isSubordinateOf('nobody', 'a1')).toBe(false)
  })

  it('inDepartment：本部门与下级部门；上级部门不算', () => {
    expect(org.inDepartment('a1', 'd1')).toBe(true)
    expect(org.inDepartment('a3', 'd1')).toBe(true)
    expect(org.inDepartment('a3', 'd3')).toBe(true)
    expect(org.inDepartment('a1', 'd2')).toBe(false)
    expect(org.inDepartment('a4', 'd1')).toBe(false)
    expect(org.inDepartment('nobody', 'd1')).toBe(false)
  })

  it('上级关系成环时不死循环', () => {
    const o = createStaticOrg({ managers: { x: 'y', y: 'x' }, departments: {}, members: {} })
    expect(o.isSubordinateOf('x', 'y')).toBe(true)
    expect(o.isSubordinateOf('x', 'x')).toBe(false)
  })
})

describe('createCel 中的组织函数', () => {
  const user = { id: 'a1', roles: [], departments: ['d1'] }
  const now = new Date('2026-12-10T02:00:00Z')

  it('通过注入的 org 求值', () => {
    const cel = createCel({ timeZone: 'Asia/Shanghai', org })
    expect(cel.evaluate("isSubordinateOf('a3', user.id)", { self: {}, user, now })).toBe(true)
    expect(cel.evaluate("inDepartment(user.id, 'd2')", { self: {}, user, now })).toBe(false)
  })

  it('未注入 org 时调用是求值错误', () => {
    const cel = createCel({ timeZone: 'Asia/Shanghai' })
    expect(() => cel.evaluate("isSubordinateOf('a3', user.id)", { self: {}, user, now })).toThrow()
    expect(() => cel.evaluate("inDepartment(user.id, 'd1')", { self: {}, user, now })).toThrow()
  })
})

describe('deptUnder（ADR-077）', () => {
  it('部门本身与下级部门；上级与其他树为 false；未知部门只等于自身时也为 false', () => {
    expect(org.deptUnder('d1', 'd1')).toBe(true)
    expect(org.deptUnder('d3', 'd1')).toBe(true)
    expect(org.deptUnder('d1', 'd3')).toBe(false)
    expect(org.deptUnder('d4', 'd1')).toBe(false)
    expect(org.deptUnder('zz', 'zz')).toBe(false)
  })
  it('在 CEL 中可用；user.level 缺省为 0', () => {
    const cel = createCel({ timeZone: 'Asia/Shanghai', org })
    const user = { id: 'a1', roles: [], departments: ['d1'] }
    const now = new Date()
    expect(cel.evaluate("deptUnder('d2', 'd1')", { self: {}, user, now })).toBe(true)
    expect(cel.evaluate('user.level == 0', { self: {}, user, now })).toBe(true)
    expect(cel.evaluate('user.level >= 5', { self: {}, user: { ...user, level: 6 }, now })).toBe(true)
  })
})
