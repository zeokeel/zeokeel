import { describe, expect, it } from 'vitest'
import {
  emptyParamRow,
  formatParamValue,
  paramRowErrors,
  paramsToRows,
  paramsTotalError,
  parseParamValue,
  rowsToParams,
} from './modelParams.ts'

// 模型参数（ADR-520）：键值表格；值按 JSON 解析（数字、布尔、对象），不是合法 JSON 时按字符串。
describe('模型参数', () => {
  it('值：合法 JSON 按 JSON，否则按字符串；显示时可还原', () => {
    expect(parseParamValue('0.7')).toBe(0.7)
    expect(parseParamValue(' true ')).toBe(true)
    expect(parseParamValue('{"effort":"low"}')).toEqual({ effort: 'low' })
    expect(parseParamValue('low')).toBe('low')
    expect(parseParamValue('"0.7"')).toBe('0.7')
    expect(parseParamValue('')).toBe('')
    for (const v of [0.7, true, { effort: 'low' }, 'low', '0.7', 'null', '', [1, 2]]) {
      expect(parseParamValue(formatParamValue(v))).toEqual(v)
    }
    expect(formatParamValue('low')).toBe('low')
    expect(formatParamValue('0.7')).toBe('"0.7"')
  })

  it('行与对象互转：空行忽略，没有参数时为 null', () => {
    const rows = paramsToRows({ temperature: 0.3, reasoning: { effort: 'low' } })
    expect(rows).toEqual([
      { key: 'reasoning', value: '{"effort":"low"}' },
      { key: 'temperature', value: '0.3' },
    ])
    expect(rowsToParams(rows)).toEqual({ temperature: 0.3, reasoning: { effort: 'low' } })
    expect(rowsToParams([emptyParamRow(), { key: ' top_p ', value: '0.9' }])).toEqual({ top_p: 0.9 })
    expect(rowsToParams([emptyParamRow()])).toBeNull()
    expect(paramsToRows(null)).toEqual([])
    expect(paramsToRows(undefined)).toEqual([])
  })

  it('校验：参数名必填、格式、重复、按协议的保留字段', () => {
    const rows = [
      { key: '', value: '1' },
      { key: 'bad key', value: '1' },
      { key: 'top_p', value: '1' },
      { key: 'top_p', value: '2' },
      { key: 'max_tokens', value: '1' },
      { key: 'input', value: 'x' },
      emptyParamRow(),
    ]
    expect(paramRowErrors(rows, 'openai_compatible')).toEqual([
      'keyRequired',
      'keyInvalid',
      undefined,
      'duplicate',
      'reserved',
      undefined,
      undefined,
    ])
    expect(paramRowErrors(rows, 'openai_responses')[4]).toBeUndefined()
    expect(paramRowErrors(rows, 'openai_responses')[5]).toBe('reserved')
    expect(paramRowErrors(rows, 'anthropic')[4]).toBe('reserved')
    // 协议未知时按全部协议
    expect(paramRowErrors([{ key: 'instructions', value: 'x' }], '')).toEqual(['reserved'])
  })

  it('总量：最多 20 个、合计 8 KB', () => {
    const many = Array.from({ length: 21 }, (_, i) => ({ key: `k${i}`, value: '1' }))
    expect(paramsTotalError(many)).toBe('tooMany')
    expect(paramsTotalError(many.slice(0, 20))).toBeUndefined()
    expect(paramsTotalError([{ key: 'x', value: 'a'.repeat(8 * 1024) }])).toBe('tooLarge')
  })
})
