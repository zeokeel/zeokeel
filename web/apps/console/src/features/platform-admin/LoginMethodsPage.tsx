// /admin/login-methods：登录方式（第 9.1.3 节、第 23.6.1 节，ADR-421～423；用户追加 3）。
// 列出全部登录方式，每种都能开关：账号密码、飞书、钉钉、企业微信、单点登录（OIDC / OAuth）、LDAP。
// 飞书 / 钉钉 / 企业微信展开即填应用凭据，下方 "这份凭据还用于" 是通讯录同步与消息通知两个开关；
// 最后一种可用的登录方式不能关（后端 conflict，这里用对话框说明原因与下一步）。密钥只写不读，留空表示不修改。

import { useQuery, useQueryClient } from '@tanstack/react-query'
import { ApiError } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, ErrorState, errorText, hairline, PageHeader, px, StatusTag, tokens } from '@zeokeel/ui'
import { App, Button, Card, Form, Input, Radio, Skeleton, Space, Switch, Typography } from 'antd'
import { type ReactNode, useState } from 'react'
import { Link } from 'react-router'
import {
  APPS_KEY,
  type AppCheck,
  type AppForm,
  appSaveArgs,
  type EnterpriseApp,
  loginSetupInfo,
  type UseKey,
} from '../../shared/connectors.ts'
import { idem, useAction } from '../../shared/useAction.ts'
import { IDP_LIST_KEY, LoginMethodsSection } from './IdpPage.tsx'
import {
  alsoUses,
  imLoginApps,
  loginOn,
  otherUses,
  type PasswordLogin,
  passwordOffAction,
  passwordState,
} from './loginMethods.ts'

const A = 'integrationsPage.app'
const L = 'loginMethods'
const PASSWORD_KEY = ['platform.login.password.get'] as const

/** 一行登录方式：名称与说明在左，"设置" 与开关在右；展开时下方放设置内容。 */
function MethodRow({
  method,
  title,
  detail,
  control,
  extra,
  children,
}: {
  method: string
  title: string
  detail: ReactNode
  control: ReactNode
  extra?: ReactNode
  children?: ReactNode
}) {
  return (
    <div
      data-zk="login-method"
      data-method={method}
      style={{
        borderTop: hairline(),
        padding: `${px(tokens.space[3])} ${px(tokens.space[4])}`,
      }}
    >
      <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[3] }}>
        <div style={{ flex: 1, minWidth: 0 }}>
          <div style={{ fontWeight: tokens.font.weight.semibold }}>{title}</div>
          <div style={{ color: cssVar('color.textSecondary'), fontSize: tokens.font.size.xs }}>{detail}</div>
        </div>
        <Space size={tokens.space[2]}>
          {extra}
          {control}
        </Space>
      </div>
      {children}
    </div>
  )
}

/** 开启扫码登录前的提示：回调地址与可信域名要先在厂商后台登记；开启后登录页立即出现扫码按钮。 */
function LoginSetupNotice({ app }: { app: EnterpriseApp }) {
  const { t } = useTranslation()
  const info = loginSetupInfo(typeof window === 'undefined' ? '' : window.location.origin, app)
  return (
    <div data-zk="login-setup-notice" style={{ display: 'grid', gap: tokens.space[2] }}>
      <Typography.Text>{t(`${A}.login.onBody`, { title: app.title })}</Typography.Text>
      {info && (
        <>
          <Typography.Text type="secondary">{t(`${A}.login.callback`)}</Typography.Text>
          <Typography.Text code copyable={{ text: info.callback }} data-zk="login-callback">
            {info.callback}
          </Typography.Text>
          <Typography.Text type="secondary">{t(`${A}.login.trustedHost`, { host: info.host })}</Typography.Text>
        </>
      )}
    </div>
  )
}

/** 飞书 / 钉钉 / 企业微信的应用凭据（内嵌表单，原 "企业应用" 编辑弹窗的应用部分）。 */
function CredentialForm({ app, onSaved }: { app: EnterpriseApp; onSaved: () => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const { busy, run, message } = useAction()
  const [form] = Form.useForm<AppForm>()
  const [check, setCheck] = useState<AppCheck | undefined>()
  const [checking, setChecking] = useState(false)
  const req = (label: string) => [{ required: true, whitespace: true, message: t(`${A}.form.required`, { label }) }]
  const appIdLabel = t(`${A}.form.appId.${app.kind}`)
  const save = async () => {
    const f = await form.validateFields()
    await run(async () => {
      await client.call('platform.enterprise_app.save', appSaveArgs(app.kind, f), idem())
      form.setFieldValue('secret', '')
      form.setFieldValue('contactSecret', '')
      setCheck(undefined)
      void message.success(t(`${A}.saved`))
      onSaved()
    })
  }
  const runCheck = () => {
    setChecking(true)
    void run(async () => {
      setCheck(await client.call<AppCheck>('platform.enterprise_app.check', { kind: app.kind }))
    }).finally(() => setChecking(false))
  }
  return (
    <section data-zk="login-method-credentials" style={{ marginTop: tokens.space[3] }}>
      <Typography.Text strong>{t(`${L}.credentials`)}</Typography.Text>
      <Form
        form={form}
        layout="vertical"
        data-zk="enterprise-app-form"
        style={{ marginTop: tokens.space[2], maxWidth: 520 }}
        initialValues={{
          appId: app.appId,
          agentId: app.agentId ?? '',
          corpId: app.corpId ?? '',
          domain: app.domain || 'feishu',
        }}
      >
        <Form.Item name="appId" label={appIdLabel} rules={req(appIdLabel)}>
          <Input autoComplete="off" data-field="appId" />
        </Form.Item>
        <Form.Item
          name="secret"
          label={t(`${A}.form.secret`)}
          extra={app.hasSecret ? t(`${A}.form.secretKeep`) : undefined}
          rules={app.hasSecret ? [] : req(t(`${A}.form.secret`))}
        >
          <Input.Password autoComplete="new-password" data-field="secret" />
        </Form.Item>
        {app.kind === 'wecom' && (
          <Form.Item
            name="agentId"
            label={t(`${A}.form.agentId`)}
            rules={[...req(t(`${A}.form.agentId`)), { pattern: /^\d+$/, message: t('imIdp.agentIdInvalid') }]}
          >
            <Input inputMode="numeric" autoComplete="off" data-field="agentId" />
          </Form.Item>
        )}
        {app.kind === 'dingtalk' && (
          <>
            <Form.Item
              name="agentId"
              label={t(`${A}.form.agentId`)}
              rules={[{ pattern: /^\d*$/, message: t('imIdp.agentIdInvalid') }]}
            >
              <Input inputMode="numeric" autoComplete="off" />
            </Form.Item>
            <Form.Item name="corpId" label={t(`${A}.form.corpId`)}>
              <Input autoComplete="off" />
            </Form.Item>
          </>
        )}
        {app.kind === 'feishu' && (
          <Form.Item name="domain" label={t(`${A}.form.domain`)}>
            <Radio.Group
              options={(['feishu', 'lark'] as const).map((v) => ({ value: v, label: t(`${A}.form.domains.${v}`) }))}
            />
          </Form.Item>
        )}
        {app.kind === 'wecom' && (
          <Form.Item name="contactSecret" label={t(`${A}.form.contactSecret`)}>
            <Input.Password autoComplete="new-password" />
          </Form.Item>
        )}
        <Space wrap>
          <Button
            type="primary"
            loading={busy && !checking}
            onClick={() => void save()}
            data-action="enterprise-app-save"
          >
            {t(`${L}.saveCredentials`)}
          </Button>
          {app.configured && (
            <Button loading={checking} onClick={runCheck} data-action="enterprise-app-check">
              {t(`${A}.check`)}
            </Button>
          )}
          {check && (
            <span data-zk="enterprise-app-check-result" data-ok={check.ok ? 'true' : 'false'}>
              <StatusTag
                tone={check.ok ? 'success' : 'error'}
                dot
                label={t(check.ok ? `${A}.checkOk` : `${A}.checkFail`)}
              />{' '}
              {check.items
                .filter((i) => !i.ok)
                .map((i) => i.message)
                .join('；')}
            </span>
          )}
        </Space>
      </Form>
    </section>
  )
}

/** 飞书 / 钉钉 / 企业微信一行：登录开关；展开后填凭据，"这份凭据还用于" 通讯录同步与消息通知。 */
function ImMethod({
  app,
  open,
  onOpen,
  toggling,
  onToggle,
  onMore,
  onSaved,
}: {
  app: EnterpriseApp
  open: boolean
  onOpen: (open: boolean) => void
  toggling: UseKey | undefined
  onToggle: (use: UseKey, on: boolean) => void
  onMore: () => void
  onSaved: () => void
}) {
  const { t } = useTranslation()
  const login = app.uses.find((u) => u.key === 'login')
  return (
    <MethodRow
      method={app.kind}
      title={app.title}
      detail={app.configured ? (login?.detail ?? t(`${L}.configured`, { id: app.appId })) : t(`${L}.notConfigured`)}
      extra={
        <Button
          type="link"
          size="small"
          aria-expanded={open}
          onClick={() => onOpen(!open)}
          data-action="login-method-expand"
          data-kind={app.kind}
        >
          {t(open ? `${L}.collapse` : `${L}.expand`)}
        </Button>
      }
      control={
        <Switch
          checked={loginOn(app)}
          disabled={!app.configured}
          loading={toggling === 'login'}
          onChange={(on) => onToggle('login', on)}
          aria-label={`${app.title} ${login?.label ?? ''}`}
          data-action="enterprise-app-use"
          data-use="login"
        />
      }
    >
      {open && (
        <div data-zk="enterprise-app" data-kind={app.kind} style={{ paddingTop: tokens.space[1] }}>
          <CredentialForm app={app} onSaved={onSaved} />
          <section data-zk="enterprise-app-uses" style={{ marginTop: tokens.space[4] }}>
            <Typography.Text strong>{t(`${L}.alsoFor`)}</Typography.Text>
            <div style={{ display: 'grid', gap: tokens.space[2], marginTop: tokens.space[2], maxWidth: 520 }}>
              {alsoUses(app).map((u) => (
                <div
                  key={u.key}
                  data-zk="enterprise-app-use"
                  data-use={u.key}
                  style={{ display: 'flex', alignItems: 'center', gap: tokens.space[3] }}
                >
                  <div style={{ flex: 1, minWidth: 0 }}>
                    <div>{u.label}</div>
                    <div style={{ color: cssVar('color.textSecondary'), fontSize: tokens.font.size.xs }}>
                      {app.configured ? u.detail : t(`${A}.needCredential`)}
                    </div>
                  </div>
                  <Switch
                    checked={u.state === 'on'}
                    disabled={!app.configured}
                    loading={toggling === u.key}
                    onChange={(on) => onToggle(u.key, on)}
                    aria-label={`${app.title} ${u.label}`}
                    data-action="enterprise-app-use"
                    data-use={u.key}
                  />
                </div>
              ))}
            </div>
            {otherUses(app).length > 0 && (
              <div style={{ marginTop: tokens.space[3], display: 'grid', gap: tokens.space[1] }}>
                <Typography.Text type="secondary">{t(`${L}.usedBy`)}</Typography.Text>
                {otherUses(app).map((u) => (
                  <div
                    key={u.key}
                    data-zk="enterprise-app-use"
                    data-use={u.key}
                    style={{ fontSize: tokens.font.size.xs }}
                  >
                    {u.label}：{u.detail}
                    {u.link && (
                      <>
                        {' '}
                        <Link to={u.link}>{t(`${A}.useGo`)}</Link>
                      </>
                    )}
                  </div>
                ))}
              </div>
            )}
            {app.configured && app.idpId && (
              <Button
                type="link"
                style={{ paddingInline: 0, marginTop: tokens.space[2] }}
                onClick={onMore}
                data-action="enterprise-app-more"
              >
                {t(`${L}.more`)}
              </Button>
            )}
          </section>
        </div>
      )}
    </MethodRow>
  )
}

export function LoginMethodsPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { modal, message } = App.useApp()
  const [openKind, setOpenKind] = useState<string | undefined>()
  const [toggling, setToggling] = useState<{ kind: string; use: UseKey | 'password' } | undefined>()
  const [moreId, setMoreId] = useState<string | undefined>()
  const q = useQuery({
    queryKey: APPS_KEY,
    queryFn: ({ signal }) => client.call<{ items: EnterpriseApp[] }>('platform.enterprise_app.list', {}, { signal }),
  })
  const pw = useQuery({
    queryKey: PASSWORD_KEY,
    queryFn: ({ signal }) => client.call<PasswordLogin>('platform.login.password.get', {}, { signal }),
  })
  // 最后一个登录方式（ADR-423）：用对话框说明原因与下一步，而不是一闪而过的提示
  const explain = (e: unknown) => {
    if (e instanceof ApiError && e.code === 'conflict') {
      modal.warning({ title: t(`${L}.lastTitle`), content: e.hint ? `${e.message}。${e.hint}` : e.message })
    } else {
      void message.error(errorText(t, e))
    }
  }
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: APPS_KEY })
    void qc.invalidateQueries({ queryKey: IDP_LIST_KEY })
    void qc.invalidateQueries({ queryKey: PASSWORD_KEY })
  }
  const apply = async (app: EnterpriseApp, use: UseKey, on: boolean) => {
    setToggling({ kind: app.kind, use })
    try {
      await client.call('platform.enterprise_app.set_use', { kind: app.kind, use, on }, idem())
      await qc.invalidateQueries({ queryKey: APPS_KEY })
      void qc.invalidateQueries({ queryKey: IDP_LIST_KEY })
      // 其他登录方式开关后，账号密码 "能否关闭" 随之变化
      void qc.invalidateQueries({ queryKey: PASSWORD_KEY })
      void message.success(
        use === 'login' && on
          ? t(`${A}.login.onDone`, { title: app.title })
          : t(on ? `${A}.useOn` : `${A}.useOff`, { use: app.uses.find((u) => u.key === use)?.label ?? '' }),
      )
    } catch (e) {
      explain(e)
    } finally {
      setToggling(undefined)
    }
  }
  const toggle = (app: EnterpriseApp, use: UseKey, on: boolean) => {
    if (use !== 'login') {
      void apply(app, use, on)
      return
    }
    if (on) {
      modal.confirm({
        title: t(`${A}.login.onTitle`, { title: app.title }),
        content: <LoginSetupNotice app={app} />,
        okText: t(`${A}.login.onOk`),
        width: 520,
        onOk: () => apply(app, use, true),
      })
      return
    }
    modal.confirm({
      title: t(`${A}.login.offTitle`, { title: app.title }),
      content: t(`${A}.login.offBody`, { title: app.title }),
      okText: t(`${A}.login.offOk`),
      okButtonProps: { danger: true },
      onOk: () => apply(app, use, false),
    })
  }
  const setPassword = async (on: boolean) => {
    setToggling({ kind: 'password', use: 'password' })
    try {
      await client.call<PasswordLogin>('platform.login.password.set', { on }, idem())
      await qc.invalidateQueries({ queryKey: PASSWORD_KEY })
      void message.success(t(on ? `${L}.password.on` : `${L}.password.off`))
    } catch (e) {
      explain(e)
    } finally {
      setToggling(undefined)
    }
  }
  const togglePassword = (on: boolean) => {
    if (on) {
      void setPassword(true)
      return
    }
    const action = passwordOffAction(pw.data)
    if (action !== 'confirm') {
      const body = action === 'noAdmin' ? 'noAdminBody' : 'lastBody'
      modal.warning({ title: t(`${L}.lastTitle`), content: t(`${L}.password.${body}`) })
      return
    }
    modal.confirm({
      title: t(`${L}.password.offTitle`),
      content: t(`${L}.password.offBody`),
      okText: t(`${L}.password.offOk`),
      okButtonProps: { danger: true },
      onOk: () => setPassword(false),
    })
  }
  const apps = imLoginApps(q.data?.items ?? [])
  const pass = passwordState(pw.data)
  const imIdps = apps.map((a) => a.idpId).filter((id): id is string => !!id)
  return (
    <div data-zk="login-methods-page" style={{ display: 'flex', flexDirection: 'column', gap: tokens.layout.cardGap }}>
      <PageHeader title={t(`${L}.nav`)} description={t(`${L}.intro`)} />
      {q.isPending ? (
        <Skeleton active />
      ) : q.error && !q.data ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <Card
          aria-label={t(`${L}.listTitle`)}
          data-zk="login-method-list"
          styles={{ body: { padding: 0, marginTop: -1 } }}
        >
          <MethodRow
            method="password"
            title={t(`${L}.password.title`)}
            detail={
              pass.on && pw.data
                ? `${t(pass.detail)} · ${t(`${L}.password.accounts`, { count: pw.data.accounts })}`
                : t(pass.detail)
            }
            control={
              <Switch
                checked={pass.on}
                disabled={pw.isPending}
                loading={toggling?.use === 'password'}
                onChange={togglePassword}
                aria-label={t(`${L}.password.title`)}
                data-action="login-method-password"
              />
            }
          />
          {apps.map((app) => (
            <ImMethod
              key={app.kind}
              app={app}
              open={openKind === app.kind}
              onOpen={(o) => setOpenKind(o ? app.kind : undefined)}
              toggling={toggling?.kind === app.kind && toggling.use !== 'password' ? toggling.use : undefined}
              onToggle={(use, on) => toggle(app, use, on)}
              onMore={() => setMoreId(app.idpId ?? undefined)}
              onSaved={refresh}
            />
          ))}
        </Card>
      )}
      {!q.isPending && (
        <LoginMethodsSection
          hiddenIds={imIdps}
          editId={moreId}
          onEditDone={() => setMoreId(undefined)}
          onChanged={() => {
            void qc.invalidateQueries({ queryKey: APPS_KEY })
            void qc.invalidateQueries({ queryKey: PASSWORD_KEY })
          }}
        />
      )}
    </div>
  )
}
