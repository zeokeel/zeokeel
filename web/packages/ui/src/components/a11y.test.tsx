import { createI18n, I18nextProvider } from '@zeokeel/i18n'
import { renderToString } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { focusFallback, SkipLink, trapTarget } from './a11y.tsx'

describe('SkipLink（跳到主要内容）', () => {
  it('指向 #main，文案来自 i18n，带 zk-skip-link 类（未聚焦时移出视口）', async () => {
    const i18n = await createI18n('zh-CN')
    const html = renderToString(
      <I18nextProvider i18n={i18n}>
        <SkipLink />
      </I18nextProvider>,
    )
    expect(html).toContain('href="#main"')
    expect(html).toContain('zk-skip-link')
    expect(html).toContain('跳到主要内容')
  })
})

describe('trapTarget（对话框内 Tab 循环）', () => {
  const [a, b, c] = ['a', 'b', 'c']
  const list = [a, b, c]
  it('最后一个元素按 Tab 回到第一个', () => {
    expect(trapTarget(list, c, false)).toBe(a)
  })
  it('第一个元素按 Shift+Tab 到最后一个', () => {
    expect(trapTarget(list, a, true)).toBe(c)
  })
  it('焦点在中间时交给浏览器（返回 undefined）', () => {
    expect(trapTarget(list, b, false)).toBeUndefined()
    expect(trapTarget(list, b, true)).toBeUndefined()
  })
  it('焦点不在对话框内（例如在对话框容器本身）时：Tab 到第一个，Shift+Tab 到最后一个', () => {
    expect(trapTarget(list, 'root', false)).toBe(a)
    expect(trapTarget(list, 'root', true)).toBe(c)
    expect(trapTarget(list, null, false)).toBe(a)
  })
  it('没有可聚焦元素时不移动', () => {
    expect(trapTarget([], a, false)).toBeUndefined()
  })
})

// 关闭对话框后焦点回到触发元素（第 12.10.6 节）；触发元素已被移除（确认后按钮消失、列表刷新）时，
// 回到它原来所在、仍在页面上的最近祖先，不落到 <body>（下一次 Tab 会跳到 "跳到主要内容"）（ADR-480）
describe('focusFallback（触发元素已移除时焦点的去处）', () => {
  const node = (name: string, connected: boolean) => ({ name, isConnected: connected })
  it('触发元素仍在页面上时不处理（交给对话框自己还原）', () => {
    expect(focusFallback([node('btn', true), node('card', true)])).toBeUndefined()
  })
  it('触发元素已移除时返回最近的仍在页面上的祖先', () => {
    const card = node('card', true)
    expect(focusFallback([node('btn', false), node('row', false), card, node('main', true)])).toBe(card)
  })
  it('没有记录或祖先都已移除时不处理', () => {
    expect(focusFallback([])).toBeUndefined()
    expect(focusFallback([node('btn', false), node('row', false)])).toBeUndefined()
  })
})
