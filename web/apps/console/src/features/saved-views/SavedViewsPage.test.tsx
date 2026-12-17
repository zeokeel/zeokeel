import { App } from 'antd'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { SavedViewTable } from './SavedViewsPage.tsx'

const rows = [
  {
    view: { id: '2', object: 'opp', baseView: 'pipe', name: '<b>甲</b>', spec: {}, isDefault: true },
    objectTitle: '商机',
    baseViewTitle: '商机看板',
    link: '/apps/crm/views/pipe',
  },
]
const noop = async () => {}

describe('SavedViewTable', () => {
  it('显示名称（纯文本）、对象、所基于的视图、默认标记与操作', async () => {
    const html = await renderHtml(
      <App>
        <SavedViewTable rows={rows} onRename={noop} onSetDefault={noop} onDelete={noop} validate={() => undefined} />
      </App>,
    )
    expect(html).toContain('&lt;b&gt;甲&lt;/b&gt;')
    expect(html).toContain('商机看板')
    expect(html).toContain('href="/apps/crm/views/pipe"')
    expect(html).toContain('默认')
    expect(html).toContain('data-action="rename"')
    expect(html).toContain('data-action="delete"')
  })
  it('空列表提示（英文）', async () => {
    const html = await renderHtml(
      <App>
        <SavedViewTable rows={[]} onRename={noop} onSetDefault={noop} onDelete={noop} validate={() => undefined} />
      </App>,
      'en-US',
    )
    expect(html).toContain('No saved views yet')
  })
})
