import { useQuery } from '@tanstack/react-query'
import { ApiError, imAutoLoginHref, listLoginOptions, loginAccounts, loginHref, loginNext } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { Button, Divider, Form, Input, NoticeBar, Selector, Space } from 'antd-mobile'
import { useEffect, useState } from 'react'
import { useNavigate, useSearchParams } from 'react-router'
import { siteReturnTo } from '../paths.ts'

/**
 * 本地登录（POST /auth/login；启用 TOTP 时再 POST /auth/mfa，第 9.2.1 节）与 IdP 登录入口（GET /auth/idps，第 9.2.2 节）。
 * 在企业微信 / 钉钉 / 飞书客户端内打开时自动跳转免登（第 12.6 节，ADR-083；同一标签页只自动一次），失败回到本页按 ?error= 提示。
 */
export function LoginPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const navigate = useNavigate()
  const [params, setParams] = useSearchParams()
  const [mfa, setMfa] = useState(false)
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState(false)
  const options = useQuery({
    queryKey: ['auth.login-options'],
    queryFn: ({ signal }) => listLoginOptions({ signal }),
    retry: false,
  })
  const idpItems = options.data?.items
  const next = loginNext(params)
  const returnTo = siteReturnTo(next)
  const IM = ['wecom', 'dingtalk', 'feishu']
  const sso = (idpItems ?? []).flatMap((p) => {
    // 手机上 IM 的入口用免登地址（在客户端内打开），否则用扫码 / OIDC 登录入口
    const href = loginHref(p, returnTo)
    const name = IM.includes(p.kind) ? t(`imLogin.mobile.${p.kind}`) : p.name
    return href ? [{ id: p.id, name, href }] : []
  })
  // LDAP 目录账号（ADR-550）：有目录时选择账号类型，登录请求带 idp。
  // 账号密码登录关闭后平台管理员仍可从 "平台管理员登录"（?admin=1）用平台账号登录（ADR-551）
  const adminMode = params.get('admin') === '1'
  const accounts = options.data ? loginAccounts(options.data, { admin: adminMode }) : undefined
  const inAdmin = adminMode && accounts?.adminEntry === true
  const setAdmin = (on: boolean) => {
    setError(undefined)
    setParams(
      (p) => {
        const n = new URLSearchParams(p)
        if (on) n.set('admin', '1')
        else n.delete('admin')
        return n
      },
      { replace: true },
    )
  }
  const [account, setAccount] = useState<string | undefined>()
  // 管理员模式固定用平台账号：之前选过的目录不能带进登录请求
  const accountValue = inAdmin ? '' : (account ?? accounts?.defaultValue ?? '')
  const showForm = accounts ? accounts.showForm : !(options.data?.password === false && sso.length > 0)
  const loginError = params.get('error')
  const [autoLogin, setAutoLogin] = useState<string>()
  useEffect(() => {
    if (!idpItems) return
    let store: Storage | undefined
    try {
      store = window.sessionStorage
    } catch {
      store = undefined
    }
    const href = imAutoLoginHref(idpItems, navigator.userAgent, store, returnTo, loginError !== null)
    const p = href ? idpItems.find((x) => href.startsWith(`/auth/im/${x.id}/`)) : undefined
    if (href && p) {
      setAutoLogin(t(`imLogin.kinds.${p.kind}`))
      window.location.assign(href)
    }
  }, [idpItems, returnTo, loginError, t])

  const done = () => navigate(next, { replace: true })
  const run = async (fn: () => Promise<void>) => {
    setBusy(true)
    setError(undefined)
    try {
      await fn()
    } catch (e) {
      setError(e instanceof ApiError ? e.message : t('common.unknownError'))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="m-login">
      <h1 className="m-login-title">{mfa ? t('login.mfaTitle') : t('app.title')}</h1>
      {!mfa && <p className="m-login-tagline">{t('app.tagline')}</p>}
      {autoLogin && <NoticeBar color="info" content={t('imLogin.redirecting', { name: autoLogin })} wrap />}
      {!error && loginError && (
        <NoticeBar
          color="error"
          content={t(`imLogin.errors.${loginError}`, { defaultValue: t('imLogin.errors.generic') })}
          wrap
        />
      )}
      {error && <NoticeBar color="error" content={error} wrap />}
      {mfa ? (
        <Form
          key="mfa"
          layout="vertical"
          onFinish={(v: { code: string }) =>
            run(async () => {
              await client.auth.mfa(v)
              done()
            })
          }
          footer={
            <Button block type="submit" color="primary" size="large" loading={busy}>
              {t('login.mfaSubmit')}
            </Button>
          }
        >
          <Form.Item name="code" label={t('login.mfaCode')} rules={[{ required: true }]}>
            <Input autoComplete="one-time-code" inputMode="numeric" autoFocus />
          </Form.Item>
        </Form>
      ) : !showForm ? null : (
        // 账号密码登录关闭、且有其他登录入口时不显示账号密码（ADR-423）
        <Form
          key="pwd"
          layout="vertical"
          onFinish={(v: { username: string; password: string }) =>
            run(async () => {
              const r = await client.auth.login(accountValue ? { ...v, idp: accountValue } : v)
              if (r.status === 'mfa_required') setMfa(true)
              else done()
            })
          }
          footer={
            <Button block type="submit" color="primary" size="large" loading={busy}>
              {t('login.submit')}
            </Button>
          }
        >
          {inAdmin && (
            <Form.Item>
              <span data-zk="login-admin-hint">{t('login.adminHint')}</span>
            </Form.Item>
          )}
          {accounts && accounts.options.length > 1 && (
            <Form.Item label={t('login.account')}>
              <div data-zk="login-account">
                <Selector
                  columns={accounts.options.length}
                  value={[accountValue]}
                  onChange={(v) => v[0] !== undefined && setAccount(v[0])}
                  options={accounts.options.map((o) => ({ value: o.value, label: o.label ?? t('login.localAccount') }))}
                />
              </div>
            </Form.Item>
          )}
          {accounts && accounts.options.length === 1 && (
            <Form.Item>
              <span data-zk="login-account">
                {t('login.directoryAccount', { name: accounts.options[0]?.label ?? '' })}
              </span>
            </Form.Item>
          )}
          <Form.Item name="username" label={t('login.username')} rules={[{ required: true }]}>
            <Input autoComplete="username" autoCapitalize="off" />
          </Form.Item>
          <Form.Item name="password" label={t('login.password')} rules={[{ required: true }]}>
            <Input type="password" autoComplete="current-password" />
          </Form.Item>
        </Form>
      )}
      {!mfa && !inAdmin && sso.length > 0 && (
        <>
          <Divider>{t('login.sso')}</Divider>
          <Space direction="vertical" block>
            {sso.map((p) => (
              <Button key={p.id} block data-idp={p.id} onClick={() => window.location.assign(p.href)}>
                {p.name}
              </Button>
            ))}
          </Space>
        </>
      )}
      {!mfa && accounts?.adminEntry && (
        <Button
          block
          fill="none"
          size="small"
          data-zk={inAdmin ? 'login-admin-back' : 'login-admin'}
          onClick={() => setAdmin(!inAdmin)}
        >
          {inAdmin ? t('login.adminBack') : t('login.adminLogin')}
        </Button>
      )}
    </div>
  )
}
