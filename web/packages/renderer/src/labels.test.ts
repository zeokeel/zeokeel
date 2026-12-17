import { describe, expect, it } from 'vitest'
import { entityIds, withLabels } from './labels.ts'
import type { ObjectSchema } from './schema.ts'

// 人员、部门字段的值是 ID：列表、看板、详情显示时换成显示名（第 12.3 节；查询的 expand 只适用于 ref）。
const schema: ObjectSchema = {
  type: 'object',
  properties: {
    name: { type: 'string', title: '名称' },
    owner: { type: 'string', format: 'uuid', title: '负责人', 'x-zeokeel-type': 'user' },
    dept: { type: 'string', format: 'uuid', title: '部门', 'x-zeokeel-type': 'department' },
  },
}
const rows = [
  { id: 'r1', name: '甲', owner: 'u1', dept: 'd1' },
  { id: 'r2', name: '乙', owner: 'u2', dept: null },
  { id: 'r3', name: '丙', owner: 'u1' },
]

describe('entityIds', () => {
  it('收集人员、部门字段中的 ID（去重，忽略空值）', () => {
    expect(entityIds(rows, schema)).toEqual({ user: ['u1', 'u2'], department: ['d1'] })
  })
})

describe('withLabels', () => {
  it('已知显示名的人员、部门值换成 {id, title}，其他字段与未知 ID 不变', () => {
    const names = new Map([
      ['u1', '张三'],
      ['d1', '销售部'],
    ])
    expect(withLabels(rows, schema, names)).toEqual([
      { id: 'r1', name: '甲', owner: { id: 'u1', title: '张三' }, dept: { id: 'd1', title: '销售部' } },
      { id: 'r2', name: '乙', owner: 'u2', dept: null },
      { id: 'r3', name: '丙', owner: { id: 'u1', title: '张三' } },
    ])
  })
  it('没有显示名时原样返回同一数组', () => {
    expect(withLabels(rows, schema, new Map())).toBe(rows)
  })
})
