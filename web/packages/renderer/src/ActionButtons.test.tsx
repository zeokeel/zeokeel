import { describe, expect, it } from 'vitest'
import { ActionButtons } from './ActionButtons.tsx'
import type { NamedAction } from './actions.ts'
import { render } from './testing.tsx'

const a = (name: string, over: Partial<NamedAction> = {}): NamedAction => ({
  name,
  title: name === 'claim' ? '领取' : '合并',
  object: 'customer',
  kind: 'mutation',
  risk: 'low',
  confirm: 'none',
  bulk: false,
  ...over,
})

describe('ActionButtons（自定义动作按钮，ADR-050）', () => {
  it('按钮文字为动作显示名；高风险为危险样式', async () => {
    const html = await render(<ActionButtons actions={[a('claim'), a('merge', { risk: 'high' })]} onRun={() => {}} />)
    expect(html).toContain('领取')
    expect(html).toContain('data-action-name="claim"')
    expect(html).toMatch(
      /ant-btn-dangerous[^>]*data-action-name="merge"|data-action-name="merge"[^>]*ant-btn-dangerous/,
    )
  })
  it('列表中：非 bulk 的动作在选中多条时禁用；bulk 的动作可用', async () => {
    const html = await render(
      <ActionButtons actions={[a('claim', { bulk: true }), a('merge')]} selected={2} onRun={() => {}} />,
    )
    expect(html).toMatch(/<button data-action-name="merge"[^>]*disabled=""/)
    expect(html).not.toMatch(/<button data-action-name="claim"[^>]*disabled=""/)
  })
  it('没有动作时不渲染', async () => {
    expect(await render(<ActionButtons actions={[]} onRun={() => {}} />)).not.toContain('<button')
  })
})
