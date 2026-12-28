import { LockOutlined, SafetyOutlined, UserOutlined } from '@ant-design/icons'
import { useQuery } from '@tanstack/react-query'
import {
  imAutoLoginHref,
  type LoginIdp,
  listLoginOptions,
  loginAccounts,
  loginHref,
  loginReturnTo,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { errorText, tokens } from '@zeokeel/ui'
import { Alert, Button, Divider, Form, Input, type InputRef, Segmented } from 'antd'
import { useEffect, useRef, useState } from 'react'
import { useNavigate, useSearchParams } from 'react-router'
import type { AuthState } from './AuthScene.tsx'
import { successDelay } from './authScene.ts'
import { seq } from './GlassCard.tsx'
import { LoginLayout } from './LoginLayout.tsx'
import { resetAfterFail } from './loginFail.ts'

const IM_KINDS = new Set(['wecom', 'dingtalk', 'feishu'])

/** 登录页的 IdP 按钮文字：企业微信 / 钉钉 / 飞书为 "xx 扫码登录"，其余为 IdP 名称。 */
export function ssoLabel(p: LoginIdp, t: (k: string) => string): string {
  return IM_KINDS.has(p.kind) ? t(`imLogin.scan.${p.kind}`) : p.name
}

/** 读取当前标签页的 sessionStorage（隐私模式等不可用时为 undefined）。 */
export function sessionStore(): Storage | undefined {
  try {
    return window.sessionStorage
  } catch {
    return undefined
  }
}

/**
 * 本地登录（POST /auth/login；启用 TOTP 时再 POST /auth/mfa，第 9.2.1 节）与 IdP 登录入口（OIDC、企业微信 / 钉钉 / 飞书扫码）。
 * 在企业微信 / 钉钉 / 飞书客户端内打开时自动跳转免登（ADR-083，同一标签页只自动一次）；登录失败回到本页时按 ?error= 提示。
 */
/** 是否显示账号密码表单：管理员关闭了账号密码登录、且有其他登录入口时不显示（ADR-423）。 */
export function showPasswordForm(password: boolean | undefined, ssoCount: number): boolean {
  return password !== false || ssoCount === 0
}

export function LoginPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const navigate = useNavigate()
  const [params, setParams] = useSearchParams()
  const [mfa, setMfa] = useState(false)
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState(false)
  // 成功离场与失败抖动（auth.css）：shake 在 1 / 2 之间切换，连续失败也能重放
  const [leaving, setLeaving] = useState(false)
  const [shake, setShake] = useState(0)
  // 登录 / 验证码失败后清空密码（验证码）并聚焦该输入框（第八轮审计）
  const [form] = Form.useForm()
  const passwordRef = useRef<InputRef>(null)
  const codeRef = useRef<InputRef>(null)

  const returnTo = loginReturnTo(params)
  // IdP 登录入口（GET /auth/idps，第 9.2.2 节）同样带 returnTo；登录页使用平台品牌，不暴露应用信息
  const options = useQuery({
    queryKey: ['auth.login-options'],
    queryFn: ({ signal }) => listLoginOptions({ signal }),
    retry: false,
  })
  const idpItems = options.data?.items
  const sso = (idpItems ?? []).flatMap((p) => {
    const href = loginHref(p, returnTo)
    return href ? [{ id: p.id, name: ssoLabel(p, t), href }] : []
  })
  // LDAP 目录账号（ADR-550）：有目录时在表单上方选择账号类型，登录请求带 idp。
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
  const passwordForm = accounts ? accounts.showForm : showPasswordForm(options.data?.password, sso.length)
  const [account, setAccount] = useState<string | undefined>()
  // 管理员模式固定用平台账号：之前选过的目录不能带进登录请求
  const accountValue = inAdmin ? '' : (account ?? accounts?.defaultValue ?? '')
  const loginError = params.get('error')
  const [autoLogin, setAutoLogin] = useState<string>()
  useEffect(() => {
    if (!idpItems) return
    const href = imAutoLoginHref(idpItems, navigator.userAgent, sessionStore(), returnTo, loginError !== null)
    const p = href ? idpItems.find((x) => href.startsWith(`/auth/im/${x.id}/`)) : undefined
    if (href && p) {
      setAutoLogin(t(`imLogin.kinds.${p.kind}`))
      window.location.assign(href)
    }
  }, [idpItems, returnTo, loginError, t])
  const done = () => {
    setLeaving(true)
    const reduced = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches === true
    const go = () => navigate(returnTo, { replace: true })
    const ms = successDelay(reduced)
    if (ms === 0) go()
    else window.setTimeout(go, ms)
  }
  const fail = (e: unknown) => {
    setError(errorText(t, e))
    setShake((n) => (n === 1 ? 2 : 1))
  }
  const state: AuthState = leaving ? 'done' : busy ? 'busy' : 'idle'

  const onLogin = async (v: { username: string; password: string }) => {
    setBusy(true)
    setError(undefined)
    try {
      const r = await client.auth.login(accountValue ? { ...v, idp: accountValue } : v)
      if (r.status === 'mfa_required') setMfa(true)
      else done()
    } catch (e) {
      fail(e)
      resetAfterFail(form, 'password', passwordRef.current)
    } finally {
      setBusy(false)
    }
  }

  const onMfa = async (v: { code: string }) => {
    setBusy(true)
    setError(undefined)
    try {
      await client.auth.mfa(v)
      done()
    } catch (e) {
      fail(e)
      resetAfterFail(form, 'code', codeRef.current)
    } finally {
      setBusy(false)
    }
  }

  return (
    <LoginLayout state={state} shake={shake}>
      <h1 id="zk-login-title" className="zk-auth-title zk-auth-seq" style={seq(1)}>
        {mfa ? t('login.mfaTitle') : t('loginPage.welcome')}
      </h1>
      <p className="zk-auth-hint zk-auth-seq" style={seq(2)}>
        {mfa ? t('login.mfaCode') : t('loginPage.hint')}
      </p>
      {/* 成功时读屏软件播报 "登录成功"（离场动画期间） */}
      <div className="zk-auth-sr" role="status" aria-live="polite">
        {leaving ? t('loginPage.success') : ''}
      </div>
      {autoLogin && (
        <Alert className="zk-auth-alert" type="info" showIcon title={t('imLogin.redirecting', { name: autoLogin })} />
      )}
      {!error && loginError && (
        <Alert
          className="zk-auth-alert"
          type="error"
          showIcon
          data-zk="login-error"
          title={t(`imLogin.errors.${loginError}`, { defaultValue: t('imLogin.errors.generic') })}
        />
      )}
      {/* key 随每次失败变化：同一条错误再次出现时也重新播放出现动画 */}
      {error && <Alert key={shake} className="zk-auth-alert" type="error" showIcon title={error} />}
      {mfa ? (
        <Form
          form={form}
          layout="vertical"
          size="large"
          requiredMark={false}
          onFinish={onMfa}
          className="zk-auth-seq"
          style={seq(3)}
        >
          <Form.Item name="code" label={t('login.mfaCode')} rules={[{ required: true }]}>
            <Input
              ref={codeRef}
              prefix={<SafetyOutlined />}
              autoComplete="one-time-code"
              inputMode="numeric"
              autoFocus
            />
          </Form.Item>
          <Button type="primary" htmlType="submit" block loading={busy || leaving} className="zk-auth-submit">
            {t('login.mfaSubmit')}
          </Button>
        </Form>
      ) : passwordForm ? (
        <Form
          form={form}
          layout="vertical"
          size="large"
          requiredMark={false}
          onFinish={onLogin}
          className="zk-auth-seq"
          style={seq(3)}
        >
          {inAdmin && (
            <p className="zk-auth-hint" data-zk="login-admin-hint">
              {t('login.adminHint')}
            </p>
          )}
          {accounts && accounts.options.length > 1 && (
            <Form.Item label={t('login.account')}>
              <Segmented
                block
                data-zk="login-account"
                value={accountValue}
                onChange={(v) => setAccount(String(v))}
                options={accounts.options.map((o) => ({ value: o.value, label: o.label ?? t('login.localAccount') }))}
              />
            </Form.Item>
          )}
          {accounts && accounts.options.length === 1 && (
            <p className="zk-auth-hint" data-zk="login-account">
              {t('login.directoryAccount', { name: accounts.options[0]?.label ?? '' })}
            </p>
          )}
          <Form.Item name="username" label={t('login.username')} rules={[{ required: true }]}>
            <Input prefix={<UserOutlined />} autoComplete="username" autoFocus />
          </Form.Item>
          <Form.Item name="password" label={t('login.password')} rules={[{ required: true }]}>
            <Input.Password ref={passwordRef} prefix={<LockOutlined />} autoComplete="current-password" />
          </Form.Item>
          <Button type="primary" htmlType="submit" block loading={busy || leaving} className="zk-auth-submit">
            {t('login.submit')}
          </Button>
        </Form>
      ) : null}
      {!mfa && !inAdmin && sso.length > 0 && (
        <div className="zk-auth-seq" style={seq(4)}>
          {passwordForm && (
            <Divider plain style={{ marginTop: tokens.space[6], marginBottom: tokens.space[5] }}>
              {t('login.sso')}
            </Divider>
          )}
          <div className="zk-auth-sso">
            {sso.map((p) => (
              <Button key={p.id} block size="large" href={p.href} data-idp={p.id}>
                {p.name}
              </Button>
            ))}
          </div>
        </div>
      )}
      {!mfa && accounts?.adminEntry && (
        <Button
          type="link"
          block
          size="small"
          data-zk={inAdmin ? 'login-admin-back' : 'login-admin'}
          onClick={() => setAdmin(!inAdmin)}
          style={{ marginTop: tokens.space[4] }}
        >
          {inAdmin ? t('login.adminBack') : t('login.adminLogin')}
        </Button>
      )}
    </LoginLayout>
  )
}
