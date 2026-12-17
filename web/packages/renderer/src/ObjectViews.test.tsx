import { createI18n, I18nextProvider } from '@zeokeel/i18n'
import { renderToString } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { ObjectDetailView, ObjectListView } from './ObjectViews.tsx'
import type { ObjectSchema } from './schema.ts'

const schema: ObjectSchema = {
  type: 'object',
  properties: {
    name: { type: 'string', title: '名称' },
    stage: { type: 'string', title: '阶段', oneOf: [{ const: 'won', title: '赢单' }] },
    secret: { type: 'string', title: '内部备注', 'x-zeokeel-access': 'none' },
    hot: { type: 'boolean', title: '重点' },
  },
}

const rows = [
  { id: 'r1', row_version: 1, name: '<img src=x onerror=alert(1)>', stage: 'won', secret: '不应显示', hot: true },
  { id: 'r2', row_version: 1, name: '乙', stage: 'won', hot: false },
]

async function render(node: React.ReactNode): Promise<string> {
  const i18n = await createI18n('zh-CN')
  return renderToString(<I18nextProvider i18n={i18n}>{node}</I18nextProvider>)
}

describe('ObjectListView（自动生成的列表页）', () => {
  it('列头为字段显示名，排除不可读字段', async () => {
    const html = await render(<ObjectListView schema={schema} rows={rows} />)
    expect(html).toContain('名称')
    expect(html).toContain('阶段')
    expect(html).toContain('重点')
    expect(html).not.toContain('内部备注')
    expect(html).not.toContain('不应显示')
  })

  it('单元格按字段类型格式化，字符串按纯文本显示', async () => {
    const html = await render(<ObjectListView schema={schema} rows={rows} />)
    expect(html).toContain('赢单')
    expect(html).toContain('是')
    expect(html).toContain('否')
    expect(html).not.toContain('<img')
    expect(html).toContain('&lt;img src=x onerror=alert(1)&gt;')
  })

  it('行键为记录 id', async () => {
    const html = await render(<ObjectListView schema={schema} rows={rows} />)
    expect(html).toContain('data-row-key="r1"')
    expect(html).toContain('data-row-key="r2"')
  })

  it('hasMore 时显示加载更多', async () => {
    const html = await render(<ObjectListView schema={schema} rows={rows} hasMore onLoadMore={() => {}} />)
    expect(html).toContain('data-action="load-more"')
    const html2 = await render(<ObjectListView schema={schema} rows={rows} />)
    expect(html2).not.toContain('data-action="load-more"')
  })

  it('加载中显示骨架屏', async () => {
    const html = await render(<ObjectListView schema={schema} rows={[]} loading />)
    expect(html).toContain('ant-skeleton')
  })
})

describe('ObjectDetailView（自动生成的详情页）', () => {
  it('显示全部可读字段', async () => {
    const html = await render(<ObjectDetailView schema={schema} record={rows[0] ?? {}} />)
    expect(html).toContain('名称')
    expect(html).toContain('赢单')
    expect(html).not.toContain('内部备注')
    expect(html).not.toContain('不应显示')
    expect(html).not.toContain('<img')
  })
})
