import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

// 认证页（登录 / 确认 / 授权）的液态玻璃与动效样式
const css = readFileSync(fileURLToPath(new URL('./auth.css', import.meta.url)), 'utf8').replace(/\s+/g, ' ')

/** 取出某个 @media / @supports 块的内容（按花括号配对）。 */
function block(head: string): string {
  const i = css.indexOf(head)
  if (i < 0) return ''
  let depth = 0
  for (let j = css.indexOf('{', i); j < css.length; j++) {
    if (css[j] === '{') depth++
    else if (css[j] === '}' && --depth === 0) return css.slice(i, j + 1)
  }
  return ''
}

describe('认证页玻璃材质（GlassSurface，ADR-478）', () => {
  it('卡片是 GlassSurface：玻璃面（模糊、透镜、指针光、边缘高光）来自 @zeokeel/ui 的 .zk-glass 规则，这里只给底色', () => {
    // 外沿很透（--zk-auth-edge-alpha），底色强度随凝结系数 --zk-glass-k 从 0 调到 1
    expect(css).toMatch(
      /\.zk-auth \.zk-auth-card \{[^}]*--zk-glass-fill: color-mix\( ?in srgb, var\(--zk-color-bg-container\) calc\(var\(--zk-auth-edge-alpha\) \* var\(--zk-glass-k\)\), transparent ?\)/,
    )
    // 文字区再叠一层很薄的 vibrancy 填充（--zk-auth-fill-alpha），合成后为 cardAlpha
    expect(css).toMatch(
      /\.zk-auth-fill \{[^}]*color-mix\( ?in srgb, var\(--zk-color-bg-container\) calc\(var\(--zk-auth-fill-alpha\) \* var\(--zk-glass-k\)\), transparent ?\)/,
    )
    // 旧的分层（独立玻璃面、噪声折射边）不再存在；卡片本身不加背景滤镜
    expect(css).not.toMatch(/\.zk-auth-pane\b|\.zk-auth-rim\b|zk-auth-refract/)
    expect(css).not.toMatch(/\.zk-auth-card \{[^}]*backdrop-filter/)
  })
  it('背景有可透过玻璃看到的流动光斑，并缓慢呼吸', () => {
    expect(css).toMatch(/\.zk-auth-blob \{[^}]*animation: zk-auth-drift [^;]*, zk-auth-breathe/)
    expect(css).toMatch(/@keyframes zk-auth-drift/)
    expect(css).toMatch(/@keyframes zk-auth-breathe/)
  })
  it('要点是小尺寸控件玻璃（轻模糊），不是重度磨砂', () => {
    const m = css.match(/\.zk-auth-point \{[^}]*backdrop-filter: blur\((\d+)px\)/)
    expect(Number(m?.[1])).toBeLessThanOrEqual(6)
  })
  it('深色单独调参（确认 / 授权页跟随明暗；登录页固定浅色）', () => {
    expect(css).toMatch(/html\[data-zk-scheme="dark"\] \.zk-auth\[data-scheme="follow"\] \{/)
  })
  it('样式表不写死颜色：颜色走 --zk-* 与场景变量（白色高光除外）', () => {
    expect(css).not.toMatch(/#[0-9a-fA-F]{3,6}\b/)
  })
})

describe('降级', () => {
  it('不支持 backdrop-filter 时卡片为实底，文字仍可读', () => {
    const b = block('@supports not ((backdrop-filter: blur(1px)) or (-webkit-backdrop-filter: blur(1px)))')
    expect(b).toMatch(/\.zk-auth-card \{[^}]*background-color: var\(--zk-color-bg-container\)/)
  })
  it('减少透明度（data-zk-glass="off"）时卡片实底、关闭卡片背后的色块', () => {
    expect(css).toMatch(
      /html\[data-zk-glass="off"\] \.zk-auth-card \{[^}]*background-color: var\(--zk-color-bg-container\)/,
    )
    expect(css).toMatch(/html\[data-zk-glass="off"\] \.zk-auth-card-wrap > \.zk-auth-blob \{[^}]*display: none/)
  })
})

describe('动效', () => {
  it('进场是凝结（GlassSurface condense），卡片与外层都不做整体淡入；内容按序号依次出现', () => {
    expect(css).not.toMatch(/\.zk-auth-card \{[^}]*animation:/)
    expect(css).not.toMatch(/zk-auth-fade\b/)
    expect(css).toMatch(/\.zk-auth-seq \{[^}]*animation-delay: calc\(var\(--zk-auth-i, 0\) \* /)
  })
  it('输入框聚焦光晕；按钮按压与回弹交给全站玻璃规则（不再悬停上浮）；提交中的进度条', () => {
    expect(css).toMatch(/\.ant-input-affix-wrapper-focused[^{]*\{[^}]*box-shadow/)
    expect(css).not.toMatch(/translateY\(-1px\)/)
    expect(css).toMatch(/\.zk-auth-card\[data-state="busy"\] \.zk-auth-progress \{/)
  })
  it('失败时卡片抖动（两套关键帧交替，连续失败也能重放）；成功时玻璃消散（凝结系数回到 0），不靠卡片淡出', () => {
    expect(css).toMatch(/\.zk-auth-card\[data-shake="1"\] \{[^}]*animation: zk-auth-shake-a/)
    expect(css).toMatch(/\.zk-auth-card\[data-shake="2"\] \{[^}]*animation: zk-auth-shake-b/)
    expect(css).toMatch(/\.zk-auth-card\[data-state="done"\] \{[^}]*animation: zk-auth-leave/)
    const leave = css.slice(css.indexOf('@keyframes zk-auth-leave'))
    expect(leave.slice(0, leave.indexOf('} }') + 3)).toMatch(/--zk-glass-k: 0/)
    expect(leave.slice(0, leave.indexOf('} }') + 3)).not.toMatch(/opacity/)
  })
  it('自动填充不出现浏览器默认的黄 / 蓝底', () => {
    expect(css).toMatch(/input:-webkit-autofill/)
    expect(css).toMatch(/-webkit-text-fill-color: var\(--zk-color-text\)/)
  })
  it('减少动效：关掉位移、漂移、呼吸、抖动与进场动画', () => {
    const b = block('@media (prefers-reduced-motion: reduce)')
    expect(b).toMatch(/\.zk-auth-blob/)
    expect(b).toMatch(/\.zk-auth-card\[data-shake\]/)
    expect(b).toMatch(/\.zk-auth-seq/)
    expect(b).toMatch(/animation: none/)
    expect(b).toMatch(/transform: none/)
  })
})
