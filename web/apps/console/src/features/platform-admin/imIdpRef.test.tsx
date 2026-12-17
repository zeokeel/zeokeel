import { Form } from 'antd'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { ImIdpFields } from './ImIdpFields.tsx'

// IM 身份源的完整设置：凭据区引用登录方式页那一行的应用凭据（第 23.6.1 节，ADR-381、386、421）
describe('IM 身份源：凭据引用登录方式里的应用凭据', () => {
  it('编辑已有身份源：显示应用 ID 与 "在登录方式页对应一行里修改"，不再显示密钥输入框；登录设置保留', async () => {
    const html = await renderHtml(
      <Form initialValues={{ im: { clientId: 'ww-fake', agentId: '1000002' } }}>
        <ImIdpFields kind="wecom" id="w1" hasSecret />
      </Form>,
    )
    expect(html).toContain('data-zk="im-idp-app-ref"')
    expect(html).toContain('ww-fake')
    expect(html).toContain('应用凭据在登录方式页对应一行里展开修改')
    expect(html).not.toContain('/admin/enterprise-apps')
    expect(html).not.toContain('autoComplete="new-password"')
    expect(html).not.toMatch(/type="password"/)
    expect(html).toContain('扫码登录')
  })
  it('新建：仍可直接填写凭据，并说明与登录方式页是同一份', async () => {
    const html = await renderHtml(
      <Form>
        <ImIdpFields kind="wecom" hasSecret={false} />
      </Form>,
    )
    expect(html).not.toContain('data-zk="im-idp-app-ref"')
    expect(html).toMatch(/type="password"/)
    expect(html).toContain('与登录方式页里的是同一份')
  })
})
