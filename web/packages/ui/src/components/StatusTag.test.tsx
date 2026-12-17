import { renderToString } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { STATUS_TONES, type StatusTone, toneColor } from '../theme/index.ts'
import { StatusTag } from './StatusTag.tsx'

describe('StatusTag 语义色（成功 / 进行中 / 警告 / 失败 / 中性 / 强调）', () => {
  it('tone 映射到六种状态色之一', () => {
    const want: Record<StatusTone, string> = {
      success: 'green',
      processing: 'blue',
      warning: 'orange',
      error: 'red',
      neutral: 'default',
      accent: 'purple',
    }
    for (const tone of STATUS_TONES) expect(toneColor(tone)).toBe(want[tone])
  })
  it('tone 写入 data-color，子元素作为文字', () => {
    const s = renderToString(<StatusTag tone="success">已上线</StatusTag>)
    expect(s).toContain('data-color="green"')
    expect(s).toContain('data-tone="success"')
    expect(s).toContain('已上线')
  })
  it('颜色经 CSS 变量取值（暗色主题可替换），带浅色回退', () => {
    const s = renderToString(<StatusTag tone="error">失败</StatusTag>)
    expect(s).toContain('var(--zk-status-red-fg, #B02A27)')
    expect(s).toContain('var(--zk-status-red-bg, #FDEEEE)')
  })
  it('透传 data-*、title 与 style；可覆盖 data-zk', () => {
    const s = renderToString(
      <StatusTag tone="accent" data-zk="delegated-from" data-risk="high" title="说明" style={{ marginInlineEnd: 0 }}>
        代审
      </StatusTag>,
    )
    expect(s).toContain('data-zk="delegated-from"')
    expect(s).toContain('data-risk="high"')
    expect(s).toContain('title="说明"')
    expect(s).toContain('margin-inline-end:0')
  })
  it('color 优先于 tone；只给 value 时仍按状态机自动配色', () => {
    expect(renderToString(<StatusTag tone="error" color="green" value="x" />)).toContain('data-color="green"')
    const sm = { initial: 'draft', transitions: [{ from: ['draft'], to: 'won' }] }
    expect(renderToString(<StatusTag value="won" stateMachine={sm} />)).toContain('data-color="green"')
  })
  it('克制配色（ADR-352）：成功 / 进行中 / 中性为中性底 + 彩色圆点，警告 / 失败 / 强调仍是彩色底', () => {
    const ok = renderToString(<StatusTag tone="success">已完成</StatusTag>)
    expect(ok).toContain('data-variant="quiet"')
    expect(ok).toContain('var(--zk-status-default-bg, #F0F2F5)')
    expect(ok).toContain('var(--zk-status-default-fg, #4E5669)')
    // 圆点用语义色
    expect(ok).toContain('background:var(--zk-status-green-fg, #16703F)')
    for (const tone of ['processing', 'neutral'] as const)
      expect(renderToString(<StatusTag tone={tone}>x</StatusTag>)).toContain('data-variant="quiet"')
    for (const tone of ['warning', 'error', 'accent'] as const) {
      const s = renderToString(<StatusTag tone={tone}>x</StatusTag>)
      expect(s).not.toContain('data-variant="quiet"')
    }
  })
  it('业务数据的状态（value / color，DSL 配色）保持彩色底', () => {
    const sm = { initial: 'draft', transitions: [{ from: ['draft'], to: 'won' }] }
    const s = renderToString(<StatusTag value="won" stateMachine={sm} />)
    expect(s).toContain('var(--zk-status-green-bg, #E8F5EE)')
    expect(s).not.toContain('data-variant="quiet"')
  })
})
