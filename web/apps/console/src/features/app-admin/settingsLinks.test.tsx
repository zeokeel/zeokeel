import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { SettingsSubpagesView, settingsSubpages } from './SettingsLinks.tsx'

describe('应用设置的子页入口（缺口 6，ADR-121）', () => {
  it('按能力列出密钥、入站接口、BI 访问', () => {
    const caps = new Set(['crm.secret.list', 'crm.inbound.list', 'crm.bi.credentials.reset'])
    expect(settingsSubpages('crm', caps).map((l) => l.to)).toEqual([
      '/studio/crm/settings/secrets',
      '/studio/crm/settings/inbound',
      '/studio/crm/settings/bi',
    ])
    expect(settingsSubpages('crm', new Set(['crm.inbound.list'])).map((l) => l.key)).toEqual(['inbound'])
    expect(settingsSubpages('crm', undefined)).toEqual([])
  })

  it('渲染为带说明的链接卡片；没有可见项时不渲染', async () => {
    const html = await renderHtml(
      <SettingsSubpagesView items={settingsSubpages('crm', new Set(['crm.secret.list']))} />,
    )
    expect(html).toContain('href="/studio/crm/settings/secrets"')
    expect(html).toContain('密钥')
    expect(html).toContain('data-zk="settings-subpages"')
    expect(await renderHtml(<SettingsSubpagesView items={[]} />)).toBe('')
  })
})
