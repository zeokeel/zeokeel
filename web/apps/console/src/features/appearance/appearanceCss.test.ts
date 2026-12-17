import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

// 有背景图时的外壳样式（第 12.10.7 节，ADR-435）：随背景层按需加载，不进首屏
const css = readFileSync(fileURLToPath(new URL('./appearance.css', import.meta.url)), 'utf8').replace(/\s+/g, ' ')

describe('背景层样式（外壳玻璃已移入随主题注入的 glass.ts，ADR-442）', () => {
  it('背景层固定在最底层，模糊时外扩，暗化层叠在图片上', () => {
    expect(css).toMatch(/\.zk-backdrop \{[^}]*position: fixed/)
    expect(css).toMatch(/\.zk-backdrop-img \{[^}]*background-size: cover/)
    expect(css).toMatch(/\.zk-backdrop-dim \{[^}]*background: var\(--zk-color-bg-layout\)/)
    expect(css).toMatch(/html\[data-zk-bg="image"\] body \{[^}]*background: transparent/)
  })
  it('外壳玻璃不再依赖背景图（不再出现 data-zk-bg 门控的侧栏 / 内容层规则）', () => {
    expect(css).not.toMatch(/html\[data-zk-bg="image"\] \.zk-shell-sider/)
    expect(css).not.toMatch(/html\[data-zk-bg="image"\] \.zk-shell-col/)
  })
  it('只看背景层与外观页：不写死颜色（颜色一律走 --zk-* 变量）', () => {
    expect(css).not.toMatch(/#[0-9a-fA-F]{3,6}\b/)
  })
})

describe('全站默认背景的按钮（r8 复走查：三个按钮各占一行）', () => {
  const page = readFileSync(fileURLToPath(new URL('./AppearancePage.tsx', import.meta.url)), 'utf8')
  it('按钮排成一行、放不下再换行；不借用 "我的图片" 那组竖排的样式', () => {
    expect(page).toMatch(/className="zk-ap-site-actions"/)
    expect(page).not.toMatch(/<Space wrap className="zk-ap-custom">/)
    expect(css).toMatch(/\.zk-ap-site-actions \{[^}]*margin-top/)
  })
})
