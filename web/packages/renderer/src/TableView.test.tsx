import { describe, expect, it } from 'vitest'
import { fieldsOf, type ObjectSchema } from './schema.ts'
import { initialFilterDraft, TableView } from './TableView.tsx'
import { render } from './testing.tsx'

const schema: ObjectSchema = {
  type: 'object',
  properties: {
    name: { type: 'string', title: '名称' },
    stage: { type: 'string', title: '阶段', oneOf: [{ const: 'won', title: '赢单' }] },
    total: { type: 'string', title: '金额', 'x-zeokeel-type': 'money', 'x-zeokeel-backfilling': true },
    note: { type: 'string', title: '备注' },
  },
}
const columns = fieldsOf(schema)
const rows = [{ id: 'r1', name: '甲', stage: 'won', total: '1.00', note: 'n' }]
const base = { schema, columns, rows, sort: [], onSortChange: () => {}, hidden: [], onHiddenChange: () => {} }

describe('TableView（View(table)：筛选、排序、列设置、keyset 分页，第 12.3.2 节）', () => {
  it('显示列与格式化的值', async () => {
    const html = await render(<TableView {...base} />)
    expect(html).toContain('名称')
    expect(html).toContain('赢单')
    expect(html).toContain('data-row-key="r1"')
  })

  it('列设置：隐藏的列不显示', async () => {
    const html = await render(<TableView {...base} hidden={['note']} />)
    expect(html).not.toContain('备注')
    expect(html).toContain('data-action="columns"')
  })

  it('排序状态显示在列头', async () => {
    const html = await render(<TableView {...base} sort={[{ field: 'name', dir: 'desc' }]} />)
    expect(html).toContain('aria-sort="descending"')
  })

  it('回填中的字段显示“计算中”，不可排序', async () => {
    const html = await render(<TableView {...base} />)
    expect(html).toContain('计算中')
  })

  it('快捷筛选与高级筛选入口', async () => {
    const html = await render(
      <TableView {...base} quickFilters={['name', 'stage']} quick={{}} onQuickChange={() => {}} />,
    )
    expect(html).toContain('data-quick-filter="name"')
    expect(html).toContain('data-quick-filter="stage"')
    expect(html).toContain('data-action="advanced-filter"')
  })

  it('工具栏一行（ADR-140）：视图选择、快捷筛选、高级筛选、列设置在同一个工具栏里', async () => {
    const html = await render(
      <TableView
        {...base}
        quickFilters={['name']}
        quick={{}}
        onQuickChange={() => {}}
        onAdvancedChange={() => {}}
        toolbarStart={<span data-testid="views">视图</span>}
      />,
    )
    const bar = /data-zk="table-toolbar"[\s\S]*?data-action="columns"/.exec(html)?.[0] ?? ''
    expect(bar).toContain('data-testid="views"')
    expect(bar).toContain('data-quick-filter="name"')
    expect(bar).toContain('data-action="advanced-filter"')
  })

  it('窄屏（< 768）高级筛选与列设置只显示图标（文字随 zk-hide-narrow 隐藏，按钮名不变），与视图选择留在同一行（ADR-480）', async () => {
    const html = await render(<TableView {...base} onAdvancedChange={() => {}} />)
    for (const [action, label] of [
      ['advanced-filter', '高级筛选'],
      ['columns', '列设置'],
    ]) {
      const btn = new RegExp(`<button[^>]*data-action="${action}"[^>]*>[\\s\\S]*?</button>`).exec(html)?.[0] ?? ''
      expect(btn).toContain(`aria-label="${label}"`)
      expect(btn).toContain('anticon')
      expect(btn).toMatch(new RegExp(`<span class="zk-hide-narrow">${label}</span>`))
    }
  })

  it('文本快捷筛选是带搜索图标的输入框，不再每个框各带一个搜索按钮', async () => {
    const html = await render(<TableView {...base} quickFilters={['name']} quick={{}} onQuickChange={() => {}} />)
    expect(html).toContain('data-quick-filter="name"')
    expect(html).not.toContain('ant-input-search-button')
    expect(html).toContain('ant-input-suffix')
  })

  it('高级筛选打开时默认带一条条件（第一个可筛选的字段），已有条件时沿用', () => {
    const fields = fieldsOf(schema)
    expect(initialFilterDraft([], fields)).toEqual([{ field: 'name', op: 'contains', value: undefined }])
    const rows = [{ field: 'stage', op: 'eq' as const, value: 'won' }]
    expect(initialFilterDraft(rows, fields)).toEqual(rows)
    expect(initialFilterDraft([], [])).toEqual([])
  })

  it('keyset 分页：有下一页时显示加载更多', async () => {
    const html = await render(<TableView {...base} hasMore onLoadMore={() => {}} />)
    expect(html).toContain('data-action="load-more"')
  })
})

describe('TableView（DataTable 约定，第 12.10.4 节）', () => {
  const s2: ObjectSchema = {
    type: 'object',
    properties: {
      name: { type: 'string', title: '名称' },
      status: {
        type: 'string',
        title: '状态',
        oneOf: [
          { const: 'draft', title: '草稿' },
          { const: 'done', title: '已完成' },
        ],
      },
      qty: { type: 'integer', title: '数量' },
    },
  }
  const sm = { field: 'status', initial: 'draft', transitions: [{ name: 'finish', from: ['draft'], to: 'done' }] }
  const b2 = {
    schema: s2,
    columns: fieldsOf(s2),
    rows: [{ id: 'r1', name: '甲', status: 'done', qty: 1200 }],
    sort: [],
    onSortChange: () => {},
    hidden: [],
    onHiddenChange: () => {},
  }

  it('数字列右对齐且等宽数字；状态列用 StatusTag', async () => {
    const html = await render(<TableView {...b2} stateMachine={sm} />)
    expect(html).toMatch(/ant-table-cell[^"]*"[^>]*style="text-align:right"/)
    expect(html).toContain('tabular-nums')
    expect(html).toContain('data-zk="status"')
    expect(html).toContain('data-color="green"')
  })

  it('首列为记录标题链接（真实 href，可新标签页打开）；操作列在最右', async () => {
    const html = await render(
      <TableView
        {...b2}
        rowHref={(r) => `/a/x/objects/o/${String(r.id)}`}
        rowActions={() => [
          { key: 'open', label: '查看', onClick: () => {} },
          { key: 'edit', label: '编辑', onClick: () => {} },
          { key: 'del', label: '删除', onClick: () => {} },
        ]}
      />,
    )
    expect(html).toContain('href="/a/x/objects/o/r1"')
    expect(html).toContain('操作')
    expect(html).toContain('查看')
    expect(html).toContain('编辑')
    expect(html).not.toContain('>删除<')
    expect(html).toContain('data-action="row-more"')
    // 固定操作列带分隔阴影的类名与固定宽度（ADR-140）
    expect(html).toMatch(/<th[^>]*class="[^"]*zk-col-actions/)
    expect(html).toMatch(/<col style="width:140px"/)
  })

  it('显示总数；没有记录时显示空状态', async () => {
    expect(await render(<TableView {...b2} total={1284} />)).toContain('共 1,284 条')
    const empty = await render(<TableView {...b2} rows={[]} empty={<span>EMPTY-STATE</span>} />)
    expect(empty).toContain('EMPTY-STATE')
  })
})
