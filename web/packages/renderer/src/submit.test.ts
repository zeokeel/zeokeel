import { ApiError } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import type { ObjectSchema } from './schema.ts'
import { classifySubmitError, createArgs, isPendingApproval, overwriteArgs, toFormData, updateArgs } from './submit.ts'

const schema: ObjectSchema = {
  type: 'object',
  properties: {
    name: { type: 'string', 'x-zeokeel-access': 'write' },
    customer: { type: 'string', format: 'uuid', 'x-zeokeel-ref': { object: 'c' }, 'x-zeokeel-access': 'write' },
    owners: { type: 'array', 'x-zeokeel-type': 'multiuser', 'x-zeokeel-access': 'write' },
    stage: { type: 'string', oneOf: [{ const: 'lead' }], 'x-zeokeel-access': 'write' },
    total: { type: 'string', readOnly: true, 'x-zeokeel-type': 'money' },
    secret: { type: 'string', 'x-zeokeel-access': 'none' },
    note: { type: 'string', 'x-zeokeel-access': 'read' },
  },
}
const opts = { exclude: ['stage'] }

describe('toFormData（记录 → 表单数据）', () => {
  it('expand 的 {id, title} 转为 ID，显示名进入 labels；系统列保留', () => {
    const { data, labels } = toFormData(schema, {
      id: 'r1',
      row_version: 3,
      name: 'a',
      customer: { id: 'c1', title: '甲' },
      owners: ['u1'],
      _truncated: ['x'],
    })
    expect(data).toEqual({ id: 'r1', row_version: 3, name: 'a', customer: 'c1', owners: ['u1'] })
    expect(labels).toEqual({ customer: [{ value: 'c1', label: '甲' }] })
  })
})

describe('createArgs（create 的输入，第 10.4.3 节）', () => {
  it('只包含可写、非只读、非状态字段，省略空值', () => {
    expect(
      createArgs(
        schema,
        { name: 'a', customer: 'c1', stage: 'lead', total: '1', secret: 's', note: 'n', owners: undefined },
        opts,
      ),
    ).toEqual({ name: 'a', customer: 'c1' })
  })
})

describe('updateArgs（update 的输入：id、row_version 与修改过的字段）', () => {
  const original = { id: 'r1', row_version: 3, name: 'a', customer: 'c1', owners: ['u1'] }

  it('只提交修改过的字段；清空的字段提交 null', () => {
    expect(updateArgs(schema, original, { ...original, name: 'b', customer: undefined }, opts)).toEqual({
      id: 'r1',
      row_version: 3,
      name: 'b',
      customer: null,
    })
  })

  it('数组按值比较', () => {
    expect(updateArgs(schema, original, { ...original, owners: ['u1'] }, opts)).toEqual({ id: 'r1', row_version: 3 })
  })
})

describe('overwriteArgs（409 后 "覆盖" = 用最新 row_version 重新提交本人修改的字段，第 12.3.4 节）', () => {
  it('使用最新记录的 row_version', () => {
    expect(overwriteArgs({ id: 'r1', row_version: 3, name: 'b' }, { id: 'r1', row_version: 5, name: 'z' })).toEqual({
      id: 'r1',
      row_version: 5,
      name: 'b',
    })
  })
})

describe('classifySubmitError', () => {
  const err = (status: number, code: string, extra: Record<string, unknown> = {}) =>
    new ApiError(status, { code: code as never, message: 'm', retryable: false, ...extra })

  it('409 conflict', () => {
    expect(classifySubmitError(err(409, 'conflict'))).toEqual({ kind: 'conflict' })
  })

  it('422 record_locked', () => {
    expect(classifySubmitError(err(422, 'record_locked'))).toEqual({ kind: 'locked' })
  })

  it('422 校验失败：fieldErrors 转为 ajv ErrorObject，字段路径 .a.b → /a/b', () => {
    const r = classifySubmitError(
      err(422, 'validation_failed', {
        fieldErrors: [
          { field: 'name', reason: 'FieldValueRequired', message: '必填' },
          { field: '.reason', reason: 'FieldValueInvalid', message: '需要理由' },
          { field: '', reason: 'x', message: '整体错误' },
        ],
      }),
    )
    expect(r.kind).toBe('validation')
    if (r.kind !== 'validation') return
    expect(r.errors.map((e) => [e.instancePath, e.message])).toEqual([
      ['/name', '必填'],
      ['/reason', '需要理由'],
      ['', '整体错误'],
    ])
    expect(r.message).toBe('m')
  })

  it('rule_violated 也按校验失败处理', () => {
    expect(classifySubmitError(err(422, 'rule_violated')).kind).toBe('validation')
  })

  it('其他错误', () => {
    expect(classifySubmitError(new Error('x'))).toEqual({ kind: 'other', message: 'x' })
  })
})

describe('isPendingApproval（10.6.4 审批型确认的返回）', () => {
  it('识别 pending_approval', () => {
    expect(isPendingApproval({ status: 'pending_approval', approvalInstanceId: 'a1' })).toBe(true)
    expect(isPendingApproval({ id: 'r1' })).toBe(false)
  })
})
