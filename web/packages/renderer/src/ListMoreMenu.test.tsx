import { describe, expect, it } from 'vitest'
import { ListMoreMenu, listMoreKeys } from './ListMoreMenu.tsx'
import { render } from './testing.tsx'

describe('列表页头的 "更多"（ADR-140）：每页一个主按钮，导入 / 导出 / 最近删除收进菜单', () => {
  it('按能力列出菜单项：导入、导出为 Excel、导出为 CSV、最近删除', () => {
    expect(listMoreKeys({ canImport: true, canExport: true, canRecover: true })).toEqual([
      'import',
      'export-xlsx',
      'export-csv',
      'recently-deleted',
    ])
    expect(listMoreKeys({ canImport: false, canExport: true, canRecover: false })).toEqual([
      'export-xlsx',
      'export-csv',
    ])
    expect(listMoreKeys({ canImport: false, canExport: false, canRecover: false })).toEqual([])
  })

  it('页头只渲染一个次要按钮 "更多"，没有可用项时不渲染', async () => {
    const html = await render(<ListMoreMenu keys={['import', 'export-xlsx']} onSelect={() => {}} />)
    expect(html).toContain('data-action="list-more"')
    expect(html).toContain('更多')
    expect(html).not.toContain('ant-btn-primary')
    expect(await render(<ListMoreMenu keys={[]} onSelect={() => {}} />)).not.toContain('list-more')
  })
})
