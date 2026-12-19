import { describe, expect, it } from 'vitest'
import { ChangeList } from './ChangeList.tsx'
import { renderHtml } from './testing.tsx'

const ITEMS = [
  { id: 'o', kind: 'Object', name: 'customer', title: '客户', change: 'added' as const, after: 'a: 1' },
  {
    id: 'v',
    kind: 'View',
    name: 'customer_list',
    title: '客户列表',
    change: 'added' as const,
    after: 'b: 1',
    requires: ['o'],
  },
  { id: 'r', kind: 'Role', name: 'sales', title: '销售', change: 'modified' as const, before: 'x', after: 'y' },
]

describe('ChangeList', () => {
  it('按组显示，含变更类型、依赖与查看差异', async () => {
    const s = await renderHtml(<ChangeList items={ITEMS} selected={new Set(['o', 'v'])} onSelectedChange={() => {}} />)
    expect(s).toContain('aria-label="数据模型"')
    expect(s).toContain('aria-label="界面"')
    expect(s).toContain('aria-label="权限"')
    expect(s.indexOf('aria-label="数据模型"')).toBeLessThan(s.indexOf('aria-label="权限"'))
    expect(s).toContain('依赖：客户')
    expect(s).toContain('查看差异')
    expect(s).toContain('已选 2 / 3 项')
    expect(s).toContain('新增')
    expect(s).toContain('修改')
  })
  it('窄列（草稿变更 ~340px）：资源标识单独一行并省略，不挤掉标题、不压在标签上（走查）', async () => {
    const s = await renderHtml(<ChangeList items={ITEMS} renderStatus={() => <span>已接受</span>} />)
    const ref = s.match(/<div[^>]*data-zk="change-ref"[^>]*>/)?.[0] ?? ''
    expect(ref).toContain('overflow:hidden')
    expect(ref).toContain('text-overflow:ellipsis')
    expect(ref).toContain('white-space:nowrap')
    const title = s.match(/<div[^>]*class="zk-change-title"[^>]*>/)?.[0] ?? ''
    expect(title).toContain('text-overflow:ellipsis')
    // 标识在标题行之外（标题独占一行）
    expect(s).toMatch(
      /class="zk-change-title"[^>]*>客户<\/div><div[^>]*data-zk="change-ref"[^>]*>Object(<!-- -->)?\/(<!-- -->)?customer/,
    )
  })
  it('只读清单（无 selected）没有复选框', async () => {
    expect(await renderHtml(<ChangeList items={ITEMS} />)).not.toContain('ant-checkbox')
  })
  it('空清单显示空状态', async () => {
    expect(await renderHtml(<ChangeList items={[]} />)).toContain('没有变更')
  })
})
