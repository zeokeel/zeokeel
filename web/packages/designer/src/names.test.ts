import { describe, expect, it } from 'vitest'
import { checkName } from './names.ts'

describe('名称规则（第 00 章 api_name 与保留名）', () => {
  it('api_name 格式与长度', () => {
    expect(checkName('field', 'opportunity_line')).toBeUndefined()
    expect(checkName('field', 'a1')).toBeUndefined()
    expect(checkName('field', '')).toBe('format')
    expect(checkName('field', 'Abc')).toBe('format')
    expect(checkName('field', 'a__b')).toBe('format')
    expect(checkName('field', 'a_')).toBe('format')
    expect(checkName('field', '1a')).toBe('format')
    expect(checkName('field', 'a'.repeat(49))).toBe('format')
  })

  it('字段名不得使用系统列名与 PG 系统列名', () => {
    for (const n of ['id', 'created_at', 'owner_id', 'row_version', 'deleted_by', 'xmin', 'ctid', 'tableoid']) {
      expect(checkName('field', n)).toBe('reserved')
    }
  })

  it('对象名保留名、流转名保留名、角色名 admin、审批名前缀 capability_', () => {
    expect(checkName('object', 'approval')).toBe('reserved')
    expect(checkName('object', 'customer')).toBeUndefined()
    expect(checkName('transition', 'delete')).toBe('reserved')
    expect(checkName('transition', 'win')).toBeUndefined()
    expect(checkName('role', 'admin')).toBe('reserved')
    expect(checkName('approval', 'capability_x')).toBe('reserved')
    expect(checkName('resource', 'anything')).toBeUndefined()
  })
})
