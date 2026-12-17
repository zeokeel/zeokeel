import { renderToString } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { CopyButton } from './CopyButton.tsx'

describe('CopyButton（统一复制按钮）', () => {
  it('icon 变体：data-action、无障碍名称、图标与可选成功文案', () => {
    const s = renderToString(
      <CopyButton text="const a = 1" label="复制代码" copiedLabel="已复制" action="md-code-copy" />,
    )
    expect(s).toContain('data-action="md-code-copy"')
    expect(s).toContain('aria-label="复制代码"')
    expect(s).toContain('title="复制代码"')
    expect(s).toContain('<svg')
    expect(s).toContain('type="button"')
  })

  it('text 变体：显示 children 文案（无 children 用 label）；disabled 输出 disabled', () => {
    const s = renderToString(
      <CopyButton variant="text" text="诊断信息" label="复制诊断信息" action="crash-copy">
        复制诊断信息
      </CopyButton>,
    )
    expect(s).toContain('data-action="crash-copy"')
    expect(s).toContain('复制诊断信息')
    expect(s).not.toContain('<svg')

    const plain = renderToString(<CopyButton text="x" label="复制地址" action="copy" disabled />)
    expect(plain).toContain('disabled=""')
    expect(plain).not.toContain('disabled="" disabled')
  })

  it('text 变体可自定义样式与类名（回答操作栏、诊断页复用）', () => {
    const s = renderToString(
      <CopyButton
        variant="icon"
        text="x"
        label="复制回答"
        action="msg-copy"
        className="zk-msg-btn"
        style={{ height: 32 }}
      />,
    )
    expect(s).toContain('class="zk-msg-btn"')
    expect(s).toContain('height:32px')
  })

  it('成功/失败文案同时作为可访问名称，避免按钮仍读成 "复制"', () => {
    const s = renderToString(
      <CopyButton variant="text" text="x" label="复制" copiedLabel="已复制" failedLabel="复制失败" />,
    )
    expect(s).toContain('aria-label="复制"')
    // 初始态不提前泄漏成功文案；状态切换由客户端 useState 驱动
    expect(s).not.toContain('aria-label="已复制"')
  })
})
