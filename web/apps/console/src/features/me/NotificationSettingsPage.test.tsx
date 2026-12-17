import type { NotificationPreference } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { NotificationMatrix, toggleChannel } from './NotificationSettingsPage.tsx'

const prefs: NotificationPreference[] = [
  { kind: 'approval', channels: ['im'], custom: false },
  { kind: 'mention', channels: ['email', 'im'], custom: true },
  { kind: 'automation', channels: [], custom: false },
  { kind: 'system', channels: [], custom: false },
  { kind: 'sla', channels: ['im'], custom: false },
]

describe('toggleChannel', () => {
  it('打开或关闭一个渠道，只提交这一类通知，渠道按 email、im 排序', () => {
    expect(toggleChannel(prefs, 'approval', 'email', true)).toEqual({
      items: [{ kind: 'approval', channels: ['email', 'im'] }],
    })
    expect(toggleChannel(prefs, 'mention', 'email', false)).toEqual({ items: [{ kind: 'mention', channels: ['im'] }] })
    expect(toggleChannel(prefs, 'automation', 'im', true)).toEqual({
      items: [{ kind: 'automation', channels: ['im'] }],
    })
  })
})

describe('NotificationMatrix', () => {
  it('五类通知 × 站内 / 邮件 / IM；站内始终开启不可改；未自定义的显示 "默认"', async () => {
    const html = await renderHtml(<NotificationMatrix items={prefs} onToggle={() => {}} />)
    for (const s of ['审批', '提及', '自动化', '系统', '时限', '站内', '邮件', 'IM 工作通知']) expect(html).toContain(s)
    expect(html.match(/data-channel="inapp"/g)?.length).toBe(5)
    expect(html.match(/data-zk="pref-default"/g)?.length).toBe(4)
    expect(html).toContain('aria-label="审批 · 邮件"')
  })
})
