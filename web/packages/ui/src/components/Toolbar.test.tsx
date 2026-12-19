import { renderToString } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { Toolbar } from './Toolbar.tsx'

describe('Toolbar（列表上方的筛选与操作栏，第 12.10.4 节）', () => {
  it('筛选在左、操作在右，各自换行', () => {
    const s = renderToString(
      <Toolbar actions={<button type="button">导出</button>}>
        <input aria-label="搜索" />
      </Toolbar>,
    )
    expect(s).toContain('data-zk="toolbar"')
    const filters = s.indexOf('data-zk="toolbar-filters"')
    const actions = s.indexOf('data-zk="toolbar-actions"')
    expect(filters).toBeGreaterThan(-1)
    expect(actions).toBeGreaterThan(filters)
    expect(s).toMatch(/data-zk="toolbar"[^>]*style="[^"]*flex-wrap:wrap/)
    expect(s).toMatch(/data-zk="toolbar-actions"[^>]*style="[^"]*margin-inline-start:auto/)
  })

  it('没有操作时不渲染操作区；没有筛选时操作仍靠右', () => {
    expect(renderToString(<Toolbar>x</Toolbar>)).not.toContain('toolbar-actions')
    const s = renderToString(<Toolbar actions={<span>a</span>} />)
    expect(s).not.toContain('toolbar-filters')
    expect(s).toContain('toolbar-actions')
  })

  it('下边距用卡片间距 token（16），不是各页自写的 12 / 16', () => {
    expect(renderToString(<Toolbar>x</Toolbar>)).toMatch(/data-zk="toolbar"[^>]*style="[^"]*margin-bottom:16px/)
  })
})
