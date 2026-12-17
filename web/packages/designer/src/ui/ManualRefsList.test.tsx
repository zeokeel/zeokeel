import { describe, expect, it } from 'vitest'
import { render } from '../testing.tsx'
import { ManualRefsList } from './ManualRefsList.tsx'

describe('ManualRefsList', () => {
  it('列出资源、路径、片段，每项可定位', async () => {
    const html = await render(
      <ManualRefsList
        refs={[
          {
            resource: 'Role/sales',
            kind: 'Role',
            name: 'sales',
            index: 1,
            path: '/spec/permissions/0/when',
            snippet: 'self.amount > 0',
            line: 9,
          },
        ]}
        onLocate={() => {}}
        onClose={() => {}}
      />,
    )
    expect(html).toContain('可能引用了旧字段名')
    expect(html).toContain('Role/sales')
    expect(html).toContain('/spec/permissions/0/when')
    expect(html).toContain('self.amount &gt; 0')
    expect(html).toContain('data-action="locate"')
  })

  it('没有位置时不渲染', async () => {
    expect(await render(<ManualRefsList refs={[]} onLocate={() => {}} onClose={() => {}} />)).not.toContain('旧字段名')
  })
})
