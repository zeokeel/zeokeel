import { createI18n, I18nextProvider } from '@zeokeel/i18n'
import type { ReactNode } from 'react'
import { renderToString } from 'react-dom/server'
import { beforeAll, describe, expect, it } from 'vitest'
import { formatDuration, formatSpan } from './format.ts'
import { MessageActionBar, MessageEditor, UserMessageActions } from './MessageActionBar.tsx'

let i18n: Awaited<ReturnType<typeof createI18n>>
beforeAll(async () => {
  i18n = await createI18n('zh-CN')
})
const html = (n: ReactNode) => renderToString(<I18nextProvider i18n={i18n}>{n}</I18nextProvider>)

// 回答操作栏（ADR-331，修 r6 前端走查 P2）
describe('MessageActionBar', () => {
  it('复制、重新生成、赞、踩与用时', () => {
    const h = html(
      <MessageActionBar
        copyText="**答**"
        onRate={() => {}}
        onRegenerate={() => {}}
        timing={{ startedAt: '2026-12-16T01:21:05Z', endedAt: '2026-12-16T01:21:26Z', ms: 21000 }}
      />,
    )
    expect(h).toContain('data-zk="message-actions"')
    for (const a of ['msg-copy', 'msg-regenerate', 'msg-up', 'msg-down']) expect(h).toContain(`data-action="${a}"`)
    expect(h).toContain('aria-label="复制回答"')
    expect(h).toContain('aria-label="重新生成"')
    expect(h).toContain('共 21 秒') // N6（ADR-374）
    expect(h).toMatch(/title="开始 [^"]+ · 完成 [^"]+"/)
  })
  it('没有重新生成回调时不显示按钮；已赞时按钮为按下状态', () => {
    const h = html(<MessageActionBar copyText="x" rating="up" onRate={() => {}} />)
    expect(h).not.toContain('msg-regenerate')
    expect(h).toMatch(/data-action="msg-up"[^>]*aria-pressed="true"/)
    expect(h).toMatch(/data-action="msg-down"[^>]*aria-pressed="false"/)
  })
  it('停止后：有 "继续" 按钮（带文字）；没有回答文字时不显示复制（U5，ADR-367）', () => {
    const h = html(<MessageActionBar copyText="" onContinue={() => {}} onRegenerate={() => {}} />)
    expect(h).toContain('data-action="msg-continue"')
    expect(h).toContain('继续')
    expect(h).toContain('title="从停下的地方接着做"')
    expect(h).not.toContain('msg-copy')
    expect(h).toContain('msg-regenerate')
    expect(html(<MessageActionBar copyText="x" />)).not.toContain('msg-continue')
  })
  it('没有评价回调时不显示赞踩', () => {
    const h = html(<MessageActionBar copyText="x" />)
    expect(h).not.toContain('msg-up')
  })
})

describe('员工消息', () => {
  it('复制与编辑', () => {
    const h = html(<UserMessageActions text="问" onEdit={() => {}} />)
    expect(h).toContain('data-action="msg-user-copy"')
    expect(h).toContain('data-action="msg-edit"')
  })
  it('不可编辑时只给复制', () => {
    const h = html(<UserMessageActions text="问" />)
    expect(h).not.toContain('msg-edit')
  })
  it('编辑框：原文、提示、取消与发送', () => {
    const h = html(<MessageEditor initial="原来的问题" onCancel={() => {}} onSubmit={async () => true} />)
    expect(h).toContain('原来的问题')
    expect(h).toContain('将从这里重新开始，之后的对话会被替换；已经执行的操作不会撤销')
    expect(h).toContain('data-action="msg-edit-cancel"')
    expect(h).toContain('data-action="msg-edit-send"')
  })
})

describe('时间格式', () => {
  it('用时', () => {
    expect(formatDuration(800)).toEqual({ key: 'seconds', n: 1 })
    expect(formatDuration(21000)).toEqual({ key: 'seconds', n: 21 })
    expect(formatDuration(125000)).toEqual({ key: 'minutes', m: 2, s: 5 })
    expect(formatDuration(3_780_000)).toEqual({ key: 'hours', h: 1, m: 3 })
  })
  it('开始与完成：同一天时完成只显示时分秒', () => {
    const s = new Date(2026, 11, 16, 9, 21, 5).toISOString()
    const e = new Date(2026, 11, 16, 9, 21, 26).toISOString()
    expect(formatSpan(s, e)).toEqual({ start: '12-16 09:21:05', end: '09:21:26' })
    const e2 = new Date(2026, 11, 17, 8, 0, 0).toISOString()
    expect(formatSpan(s, e2)).toEqual({ start: '12-16 09:21:05', end: '12-17 08:00:00' })
  })
})
