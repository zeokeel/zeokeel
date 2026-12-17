import type { InboundItem, InboundLogItem } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { InboundCards, InboundLogTable } from './InboundPage.tsx'

const items: InboundItem[] = [
  {
    kind: 'inbound',
    name: 'mail_in',
    title: '服务台邮箱',
    enabled: true,
    mode: 'emit',
    accept: 'email',
    auth: 'token',
    secretRef: 'mail_gateway',
    url: 'https://h/hooks/itsm/mail_in',
    testUrl: 'https://h/hooks/itsm/mail_in/test',
    ok24h: 12,
    failed24h: 1,
    lastAt: null,
  },
  {
    kind: 'public_form',
    name: 'repair',
    title: '设备报修',
    enabled: false,
    mode: 'form',
    object: 'ticket',
    url: 'https://h/p/itsm/repair',
    ok24h: 0,
    failed24h: 0,
    lastAt: null,
  },
]

describe('入站接口页', () => {
  it('卡片显示地址、测试版地址、密钥提示与 24 小时计数', async () => {
    const html = await renderHtml(<InboundCards items={items} />)
    for (const s of [
      '服务台邮箱',
      'https://h/hooks/itsm/mail_in',
      'https://h/hooks/itsm/mail_in/test',
      'mail_gateway',
      '交给流程',
      '令牌',
      '成功 12',
      '失败 1',
      '公开表单',
      '设备报修',
      '已停用',
      '尚未收到',
    ]) {
      expect(html).toContain(s)
    }
  })

  it('日志表显示结果与原因', async () => {
    const logs: InboundLogItem[] = [
      {
        id: '1',
        kind: 'inbound',
        name: 'mail_in',
        at: '2026-12-12T01:00:00Z',
        status: 401,
        outcome: 'rejected',
        remoteIp: '10.0.0.9',
        eventId: null,
        recordId: null,
        error: '签名不正确',
        durationMs: 3,
      },
    ]
    const html = await renderHtml(<InboundLogTable items={logs} loading={false} />)
    expect(html).toContain('已拒绝')
    expect(html).toContain('签名不正确')
    expect(html).toContain('10.0.0.9')
    // 日志类时间带秒（ADR-126）
    expect(html).toMatch(/2026\/12\/1[12] \d{2}:00:00/)
  })
})
