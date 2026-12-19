import { renderToString } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { GlassSurface } from './GlassSurface.tsx'

// 可复用的液态玻璃面（ADR-478）：样式由 glassCss 的 .zk-glass 规则提供，透镜 / 指针光 / 按压由 glassRuntime 处理。
describe('GlassSurface', () => {
  it('缺省为导航尺寸的 div，带 zk-glass 类', () => {
    const html = renderToString(<GlassSurface>内容</GlassSurface>)
    expect(html).toMatch(/^<div class="zk-glass" data-glass-size="nav">内容<\/div>$/)
  })
  it('as / size / className / 其余属性透传', () => {
    const html = renderToString(
      <GlassSurface as="section" size="overlay" className="zk-auth-card" aria-labelledby="t" data-state="busy">
        x
      </GlassSurface>,
    )
    expect(html).toContain('<section')
    expect(html).toContain('class="zk-glass zk-auth-card"')
    expect(html).toContain('data-glass-size="overlay"')
    expect(html).toContain('aria-labelledby="t"')
    expect(html).toContain('data-state="busy"')
  })
  it('自定义透镜、可按压、凝结进场、聚焦光晕', () => {
    const html = renderToString(
      <GlassSurface lens={{ scale: 40, bezel: 24 }} pressable condense focusGlow>
        x
      </GlassSurface>,
    )
    expect(html).toContain('data-glass-lens="40,24"')
    expect(html).toContain('data-pressable=""')
    expect(html).toContain('class="zk-glass zk-glass-condense"')
    expect(html).toContain('data-focus-glow=""')
  })
})
