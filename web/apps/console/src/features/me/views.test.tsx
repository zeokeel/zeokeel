import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { ConsentTable } from './ConsentsPage.tsx'
import { RecoveryCodeList, TotpState } from './SecurityPage.tsx'

describe('我的授权', () => {
  it('客户端名称按纯文本显示，显示 scope 与撤销按钮', async () => {
    const html = await renderHtml(
      <ConsentTable
        items={[
          {
            clientId: 'c1',
            clientName: '<img src=x>',
            resource: 'https://h/mcp/crm',
            app: 'crm',
            scopes: ['app:crm:read'],
            grantedAt: '2026-01-01',
          },
        ]}
        onRevoke={() => {}}
      />,
    )
    expect(html).toContain('&lt;img src=x&gt;')
    expect(html).toContain('app:crm:read')
    expect(html).toContain('data-action="row-more"')
  })

  it('空列表提示（英文）', async () => {
    expect(await renderHtml(<ConsentTable items={[]} onRevoke={() => {}} />, 'en-US')).toContain(
      'You have not authorized any client',
    )
  })
})

describe('安全设置（/auth/session、/auth/totp/*）', () => {
  it('已启用时显示剩余恢复码数量', async () => {
    const html = await renderHtml(<TotpState enabled recoveryCodesRemaining={3} />)
    expect(html).toContain('已启用')
    expect(html).toContain('剩余 3 个恢复码')
  })

  it('未启用', async () => {
    expect(await renderHtml(<TotpState enabled={false} />)).toContain('未启用')
  })

  it('恢复码列表只显示一次并提示保存', async () => {
    const html = await renderHtml(<RecoveryCodeList codes={['abcde-fghij', 'klmno-pqrst']} />)
    expect(html).toContain('abcde-fghij')
    expect(html).toContain('klmno-pqrst')
    expect(html).toContain('只显示这一次')
  })
})
