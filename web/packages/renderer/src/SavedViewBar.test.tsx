import { describe, expect, it } from 'vitest'
import { SavedViewBar } from './SavedViewBar.tsx'
import type { SavedView } from './savedViews.ts'
import { render } from './testing.tsx'

const views: SavedView[] = [
  { id: 'a', object: 'opp', name: '我的商机', spec: {}, isDefault: true },
  { id: 'b', object: 'opp', name: '本月', spec: {}, isDefault: false },
]
const noop = async () => {}
const base = {
  views,
  onSelect: () => {},
  onSaveAs: noop,
  onSetDefault: noop,
  onDelete: noop,
  validate: () => undefined,
}

describe('SavedViewBar', () => {
  it('显示当前视图名称、默认标记与 "另存为"', async () => {
    const html = await render(<SavedViewBar {...base} activeId="a" />)
    expect(html).toContain('我的商机')
    expect(html).toContain('另存为')
    expect(html).toContain('aria-label="视图"')
    expect(html).toContain('data-saved-view="a"')
  })
  it('未选择保存的视图时显示 "默认视图"，不显示管理菜单', async () => {
    const html = await render(<SavedViewBar {...base} />)
    expect(html).toContain('默认视图')
    expect(html).not.toContain('data-action="manage"')
  })
  it('选中视图且有修改时显示 "保存"（覆盖）', async () => {
    const html = await render(<SavedViewBar {...base} activeId="b" dirty onOverwrite={noop} />)
    expect(html).toContain('data-action="overwrite"')
    expect(html).toContain('data-action="manage"')
  })
  it('无修改时不显示 "保存"', async () => {
    const html = await render(<SavedViewBar {...base} activeId="b" onOverwrite={noop} />)
    expect(html).not.toContain('data-action="overwrite"')
  })
  it('部分条件失效时提示', async () => {
    const html = await render(<SavedViewBar {...base} activeId="a" invalid />)
    expect(html).toContain('部分条件已失效')
  })
})
