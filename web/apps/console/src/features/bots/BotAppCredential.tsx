// 渠道里的应用凭据（用户追加 3，ADR-421）：企业微信智能机器人的 BotID / Secret、微信服务号的 AppID / AppSecret
// 在渠道设置里填写（原在 "企业应用" 页）；全平台一份、所有机器人共用，经 platform.enterprise_app.save 保存。
// 飞书、钉钉用 "登录方式" 里的应用凭据，这里只说明来源，没配置时给 "去登录方式配置"。
import type { BotEnterpriseApp } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, Button, Form, Input, Space, Typography } from 'antd'
import { useState } from 'react'
import { Link } from 'react-router'
import { idem, useAction } from '../../shared/useAction.ts'
import { botCredentialArgs } from './botLogic.ts'

const P = 'botsPage.channel.cred'
const LOGIN_METHODS_PATH = '/admin/login-methods'

/** 飞书、钉钉：说明用的是登录方式里的应用凭据；没有可用应用时给去登录方式配置的链接。 */
export function BotLoginCredentialNote({ app, missing }: { app: string; missing: boolean }) {
  const { t } = useTranslation()
  if (missing) {
    return (
      <Alert
        type="warning"
        showIcon
        style={{ marginBottom: tokens.space[3] }}
        data-zk="bot-channel-cred-missing"
        title={t(`${P}.loginMissing`, { app })}
        action={
          <Link to={LOGIN_METHODS_PATH} data-action="bot-channel-go-login">
            <Button size="small">{t(`${P}.goLogin`)}</Button>
          </Link>
        }
      />
    )
  }
  return (
    <Typography.Paragraph type="secondary" style={{ marginBottom: tokens.space[2] }} data-zk="bot-channel-cred-note">
      {t(`${P}.fromLogin`, { app })}
    </Typography.Paragraph>
  )
}

/** 企业微信智能机器人、微信服务号：在渠道里填写凭据（已填写时显示状态与 "修改"）。 */
export function BotAppCredential({
  appKind,
  app,
  onSaved,
}: {
  appKind: 'wecom_bot' | 'wechat_mp'
  app: BotEnterpriseApp | undefined
  onSaved: () => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const { busy, run, message } = useAction()
  const configured = app?.configured === true
  const [editing, setEditing] = useState(!configured)
  const [id, setId] = useState(app?.appId ?? '')
  const [secret, setSecret] = useState('')
  const idLabel = t(`${P}.id.${appKind}`)
  const secretLabel = t(`${P}.secret.${appKind}`)
  const save = () =>
    run(async () => {
      await client.call('platform.enterprise_app.save', botCredentialArgs(appKind, { id, secret }), idem())
      setSecret('')
      setEditing(false)
      void message.success(t(`${P}.saved`))
      onSaved()
    })
  return (
    <section
      data-zk="bot-channel-cred"
      data-kind={appKind}
      style={{
        marginBottom: tokens.space[3],
        padding: tokens.space[3],
        borderRadius: tokens.radius.control,
        background: cssVar('color.fillHover'),
      }}
    >
      <Space wrap style={{ marginBottom: tokens.space[2] }}>
        <Typography.Text strong>{t(`${P}.title`)}</Typography.Text>
        <StatusTag tone={configured ? 'success' : 'warning'} dot label={t(configured ? `${P}.set` : `${P}.unset`)} />
      </Space>
      <Typography.Paragraph type="secondary" style={{ marginBottom: tokens.space[2] }}>
        {t(`${P}.shared`)}
      </Typography.Paragraph>
      {editing ? (
        <Form layout="vertical" component="div">
          <Form.Item label={idLabel} style={{ marginBottom: tokens.space[2] }}>
            <Input value={id} onChange={(e) => setId(e.target.value)} autoComplete="off" data-field="credId" />
          </Form.Item>
          <Form.Item label={secretLabel} style={{ marginBottom: tokens.space[2] }}>
            <Input.Password
              value={secret}
              onChange={(e) => setSecret(e.target.value)}
              autoComplete="new-password"
              placeholder={configured ? t(`${P}.secretKeep`) : undefined}
              data-field="credSecret"
            />
          </Form.Item>
          <Space wrap>
            <Button
              type="primary"
              loading={busy}
              disabled={id.trim() === '' || (!configured && secret.trim() === '')}
              onClick={() => void save()}
              data-action="bot-channel-cred-save"
            >
              {t(`${P}.save`)}
            </Button>
            {configured && <Button onClick={() => setEditing(false)}>{t('common.cancel')}</Button>}
          </Space>
        </Form>
      ) : (
        <Space wrap>
          <Typography.Text>
            {idLabel}：{app?.appId || '—'}
          </Typography.Text>
          <Button size="small" onClick={() => setEditing(true)} data-action="bot-channel-cred-edit">
            {t(`${P}.edit`)}
          </Button>
        </Space>
      )}
    </section>
  )
}
