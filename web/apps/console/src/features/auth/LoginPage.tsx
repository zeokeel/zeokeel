import { LockOutlined, SafetyOutlined, UserOutlined } from '@ant-design/icons'
import { useQuery } from '@tanstack/react-query'
import { imAutoLoginHref, type LoginIdp, listLoginOptions, loginHref, loginReturnTo } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, errorText, tokens } from '@zeokeel/ui'
import { Alert, Button, Divider, Form, Input, type InputRef, Space } from 'antd'
import { useEffect, useRef, useState } from 'react'
import { useNavigate, useSearchParams } from 'react-router'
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
  const [params] = useSearchParams()
  const [mfa, setMfa] = useState(false)
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState(false)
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
  const passwordForm = showPasswordForm(options.data?.password, sso.length)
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
  const done = () => navigate(returnTo, { replace: true })
  const fail = (e: unknown) => setError(errorText(t, e))

  const onLogin = async (v: { username: string; password: string }) => {
    setBusy(true)
    setError(undefined)
    try {
      const r = await client.auth.login(v)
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
    <LoginLayout>
      <h2 style={{ margin: 0, fontSize: 28, lineHeight: 1.3, fontWeight: 600, color: cssVar('color.text') }}>
        {mfa ? t('login.mfaTitle') : t('loginPage.welcome')}
      </h2>
      <p
        style={{
          margin: 0,
          marginTop: tokens.space[2],
          marginBottom: tokens.space[8],
          fontSize: tokens.font.size.base,
          color: cssVar('color.textSecondary'),
        }}
      >
        {mfa ? t('login.mfaCode') : t('loginPage.hint')}
      </p>
      {autoLogin && (
        <Alert
          type="info"
          showIcon
          title={t('imLogin.redirecting', { name: autoLogin })}
          style={{ marginBottom: 20 }}
        />
      )}
      {!error && loginError && (
        <Alert
          type="error"
          showIcon
          data-zk="login-error"
          title={t(`imLogin.errors.${loginError}`, { defaultValue: t('imLogin.errors.generic') })}
          style={{ marginBottom: 20 }}
        />
      )}
      {error && <Alert type="error" showIcon title={error} style={{ marginBottom: 20 }} />}
      {mfa ? (
        <Form form={form} layout="vertical" size="large" requiredMark={false} onFinish={onMfa}>
          <Form.Item name="code" label={t('login.mfaCode')} rules={[{ required: true }]}>
            <Input
              ref={codeRef}
              prefix={<SafetyOutlined />}
              autoComplete="one-time-code"
              inputMode="numeric"
              autoFocus
            />
          </Form.Item>
          <Button type="primary" htmlType="submit" block loading={busy} style={{ marginTop: 8 }}>
            {t('login.mfaSubmit')}
          </Button>
        </Form>
      ) : passwordForm ? (
        <Form form={form} layout="vertical" size="large" requiredMark={false} onFinish={onLogin}>
          <Form.Item name="username" label={t('login.username')} rules={[{ required: true }]}>
            <Input prefix={<UserOutlined />} autoComplete="username" autoFocus />
          </Form.Item>
          <Form.Item name="password" label={t('login.password')} rules={[{ required: true }]}>
            <Input.Password ref={passwordRef} prefix={<LockOutlined />} autoComplete="current-password" />
          </Form.Item>
          <Button type="primary" htmlType="submit" block loading={busy} style={{ marginTop: 8 }}>
            {t('login.submit')}
          </Button>
        </Form>
      ) : null}
      {!mfa && sso.length > 0 && (
        <>
          {passwordForm && (
            <Divider plain style={{ marginTop: tokens.space[6] + 4, marginBottom: tokens.space[5] }}>
              {t('login.sso')}
            </Divider>
          )}
          <Space orientation="vertical" style={{ width: '100%' }}>
            {sso.map((p) => (
              <Button key={p.id} block size="large" href={p.href} data-idp={p.id}>
                {p.name}
              </Button>
            ))}
          </Space>
        </>
      )}
    </LoginLayout>
  )
}
