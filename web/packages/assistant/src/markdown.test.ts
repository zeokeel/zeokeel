import { describe, expect, it } from 'vitest'
import { splitMarkdownTables } from './markdown.ts'

describe('splitMarkdownTables（助手回答中的 Markdown 表格，第 14.10 节）', () => {
  it('没有表格时原样返回一段文字', () => {
    expect(splitMarkdownTables('上月华东区共签了 3 份合同。')).toEqual([
      { type: 'text', text: '上月华东区共签了 3 份合同。' },
    ])
    expect(splitMarkdownTables('')).toEqual([])
  })

  it('表格前后的文字与表格分段；单元格去掉空白，支持 \\| 转义与对齐行', () => {
    const md = [
      '按区域统计：',
      '',
      '| 区域 | 合同数 | 金额 |',
      '| :--- | ---: | :-: |',
      '| 华东区 | 3 | 120,000.00 |',
      '|华北区|1| a\\|b |',
      '',
      '以上仅含您有权查看的数据。',
    ].join('\n')
    expect(splitMarkdownTables(md)).toEqual([
      { type: 'text', text: '按区域统计：' },
      {
        type: 'table',
        header: ['区域', '合同数', '金额'],
        rows: [
          ['华东区', '3', '120,000.00'],
          ['华北区', '1', 'a|b'],
        ],
      },
      { type: 'text', text: '以上仅含您有权查看的数据。' },
    ])
  })

  it('行的单元格数与表头不同时补齐或截断', () => {
    const md = '| a | b |\n|---|---|\n| 1 |\n| 1 | 2 | 3 |'
    expect(splitMarkdownTables(md)).toEqual([
      {
        type: 'table',
        header: ['a', 'b'],
        rows: [
          ['1', ''],
          ['1', '2'],
        ],
      },
    ])
  })

  it('没有分隔行的竖线文字不当作表格', () => {
    expect(splitMarkdownTables('| 只是一行 |\n普通文字')).toEqual([{ type: 'text', text: '| 只是一行 |\n普通文字' }])
  })
})
