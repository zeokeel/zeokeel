import { describe, expect, it } from 'vitest'
import { type FieldSchema, inferLogicalType, type LogicalType, widgetOf } from './widgets.ts'

describe('inferLogicalType（第 5.5.4 节推断规则）', () => {
  it.each<[FieldSchema, LogicalType | undefined]>([
    [{ type: 'string' }, 'text'],
    [{ type: 'string', format: 'date' }, 'date'],
    [{ type: 'string', format: 'date-time' }, 'datetime'],
    [{ type: 'string', format: 'time' }, 'time'],
    [{ type: 'string', format: 'email' }, 'email'],
    [{ type: 'string', format: 'uri' }, 'url'],
    [{ type: 'string', format: 'uuid', 'x-zeokeel-ref': { object: 'x' } }, 'ref'],
    [{ type: 'string', format: 'uuid' }, undefined],
    [{ type: 'string', oneOf: [{ const: 'a' }] }, 'enum'],
    [{ type: 'string', enum: ['a'] }, 'enum'],
    [{ type: 'integer' }, 'integer'],
    [{ type: 'number' }, 'decimal'],
    [{ type: 'boolean' }, 'boolean'],
    [{ type: 'object' }, 'json'],
    [{ type: 'array' }, undefined],
    [{ type: 'string', 'x-zeokeel-type': 'money' }, 'money'],
  ])('%j → %s', (s, want) => {
    expect(inferLogicalType(s)).toBe(want)
  })
})

describe('widgetOf（默认界面控件，x-zeokeel-ui.widget 可覆盖）', () => {
  it.each([
    ['text', 'input'],
    ['longtext', 'textarea'],
    ['richtext', 'richtext'],
    ['integer', 'number'],
    ['decimal', 'number'],
    ['money', 'money'],
    ['percent', 'percent'],
    ['boolean', 'switch'],
    ['date', 'date'],
    ['datetime', 'datetime'],
    ['time', 'time'],
    ['enum', 'select'],
    ['multienum', 'multiselect'],
    ['user', 'user'],
    ['multiuser', 'multiuser'],
    ['department', 'department'],
    ['ref', 'record'],
    ['multiref', 'multirecord'],
    ['file', 'upload'],
    ['multifile', 'multiupload'],
    ['email', 'email'],
    ['phone', 'phone'],
    ['url', 'url'],
    ['json', 'json'],
    ['autonumber', 'readonly'],
  ])('%s → %s', (type, widget) => {
    expect(widgetOf({ 'x-zeokeel-type': type as LogicalType })).toBe(widget)
  })

  it('x-zeokeel-ui.widget 覆盖默认控件', () => {
    expect(widgetOf({ type: 'string', 'x-zeokeel-ui': { widget: 'textarea' } })).toBe('textarea')
  })

  it('无法推断时为 undefined', () => {
    expect(widgetOf({ type: 'array' })).toBeUndefined()
  })
})
