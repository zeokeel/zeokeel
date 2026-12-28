import { Form } from 'antd'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { LdapSyncFields } from './LdapSyncFields.tsx'
import { OidcIdpFields } from './OidcIdpFields.tsx'
import { OidcSyncFields } from './OidcSyncFields.tsx'
import { oidcForm } from './oidcIdp.ts'

// 单点登录 / LDAP 的配置表单（ADR-550）：不手写 JSON；回调地址可复制；内部 CA 证书与账号关联可在界面设置
describe('OIDC 身份源表单', () => {
  it('编辑已有身份源：显示可复制的回调地址与各项设置', async () => {
    const html = await renderHtml(
      <Form initialValues={{ oidc: oidcForm({ issuer: 'https://sso.corp.com', clientId: 'zk' }) }}>
        <OidcIdpFields id="idp-1" />
      </Form>,
    )
    expect(html).toContain('data-zk="oidc-callback"')
    expect(html).toMatch(/\/auth\/oidc\/idp-1\/callback/)
    for (const label of [
      '签发方地址（issuer）',
      '客户端 ID',
      '按邮箱关联已有账号',
      '仅允许已存在的用户',
      '内部 CA 证书',
    ]) {
      expect(html).toContain(label)
    }
    expect(html).not.toContain('配置（JSON）')
  })

  it('新建：回调地址在保存后显示', async () => {
    const html = await renderHtml(
      <Form initialValues={{ oidc: oidcForm({}) }}>
        <OidcIdpFields />
      </Form>,
    )
    expect(html).not.toContain('data-zk="oidc-callback"')
    expect(html).toContain('保存后显示回调地址')
  })

  it('组织同步开关写明只用于以 OIDC 方式接入的企业微信 / 钉钉', async () => {
    const html = await renderHtml(
      <Form>
        <OidcSyncFields />
      </Form>,
    )
    expect(html).toContain('Azure AD、Okta、Keycloak 等不需要开启')
  })
})

describe('LDAP 身份源表单', () => {
  it('有内部 CA 证书与账号关联设置', async () => {
    const html = await renderHtml(
      <Form>
        <LdapSyncFields />
      </Form>,
    )
    for (const label of ['内部 CA 证书', '按邮箱关联已有账号', '目录中的邮箱已验证', '仅允许已存在的用户']) {
      expect(html).toContain(label)
    }
  })
})
