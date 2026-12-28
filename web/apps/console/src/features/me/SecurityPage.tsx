import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { TotpSetup, WebAuthnCredential, WebAuthnListOutput } from '@zeokeel/api-client'
import { registerSecurityKey, webauthnSupported } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { ConfirmButton, EmptyState, errorText, queryEmpty, RowActions, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, Button, Card, Input, List, QRCode, Space, Typography } from 'antd'
import { useState } from 'react'
import { useAction } from '../../shared/useAction.ts'
import { MyLoginSessionsCard } from './LoginSessions.tsx'
import { PasswordCard } from './PasswordCard.tsx'
import { normalizeTotpCode } from './totp.ts'

const SESSION_KEY = ['auth.session']

/** TOTP 状态（GET /auth/session 的 totpEnabled、recoveryCodesRemaining）。 */
export function TotpState({ enabled, recoveryCodesRemaining }: { enabled: boolean; recoveryCodesRemaining?: number }) {
  const { t } = useTranslation()
  return (
    <Space>
      <StatusTag tone={enabled ? 'success' : 'neutral'}>{enabled ? t('totp.stateOn') : t('totp.stateOff')}</StatusTag>
      {enabled && recoveryCodesRemaining !== undefined && (
        <Typography.Text type="secondary">{t('totp.remaining', { count: recoveryCodesRemaining })}</Typography.Text>
      )}
    </Space>
  )
}

/** 新生成的恢复码：只显示这一次（第 9.2.1 节）。 */
export function RecoveryCodeList({ codes }: { codes: readonly string[] }) {
  const { t } = useTranslation()
  return (
    <Alert
      type="warning"
      showIcon
      title={t('totp.recoveryHint')}
      description={
        <Typography.Paragraph copyable={{ text: codes.join('\n') }} style={{ marginBottom: 0 }}>
          {codes.map((c) => (
            <Typography.Text key={c} code style={{ display: 'block' }}>
              {c}
            </Typography.Text>
          ))}
        </Typography.Paragraph>
      }
    />
  )
}

/**
 * TOTP（POST /auth/totp/setup → enable {enrollToken, code} → 恢复码；disable；recovery-codes 重新生成，第 9.2.1 节）。
 * 这些端点要求最近认证，否则返回 403 reauthRequired。
 */
function TotpCard() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const session = useQuery({ queryKey: SESSION_KEY, queryFn: () => client.auth.session() })
  const [setup, setSetup] = useState<TotpSetup | null>(null)
  const [codes, setCodes] = useState<string[] | null>(null)
  const [code, setCode] = useState('')
  const valid = normalizeTotpCode(code)
  const enabled = session.data?.totpEnabled === true
  const refresh = () => qc.invalidateQueries({ queryKey: SESSION_KEY })
  return (
    <Card title={t('totp.title')}>
      {session.error && <Alert type="error" showIcon title={errorText(t, session.error)} />}
      {session.data && (
        <div style={{ marginBottom: tokens.space[3] }}>
          <TotpState
            enabled={enabled}
            {...(session.data.recoveryCodesRemaining !== undefined
              ? { recoveryCodesRemaining: session.data.recoveryCodesRemaining }
              : {})}
          />
        </div>
      )}
      {codes && (
        <div style={{ marginBottom: tokens.space[3] }}>
          <RecoveryCodeList codes={codes} />
        </div>
      )}
      {!setup ? (
        <Space>
          {!enabled && (
            <Button
              type="primary"
              loading={busy}
              disabled={!session.data}
              onClick={() =>
                void run(async () => {
                  setCodes(null)
                  setSetup(await client.auth.totpSetup())
                })
              }
            >
              {t('totp.enroll')}
            </Button>
          )}
          {enabled && (
            <ConfirmButton
              disabled={busy}
              confirm={{ title: t('totp.regenerateConfirm') }}
              onConfirm={() =>
                void run(async () => {
                  setCodes((await client.auth.totpRecoveryCodes()).recoveryCodes)
                  await refresh()
                })
              }
            >
              {t('totp.regenerate')}
            </ConfirmButton>
          )}
          {enabled && (
            <ConfirmButton
              danger
              disabled={busy}
              confirm={{ title: t('totp.disableConfirm') }}
              onConfirm={() =>
                void run(async () => {
                  await client.auth.totpDisable()
                  setCodes(null)
                  void message.success(t('totp.disabled'))
                  await refresh()
                })
              }
            >
              {t('totp.disable')}
            </ConfirmButton>
          )}
        </Space>
      ) : (
        <Space orientation="vertical">
          <Typography.Paragraph>{t('totp.intro')}</Typography.Paragraph>
          <QRCode value={setup.otpauthUrl} />
          <Typography.Text>
            {t('totp.secret')}：
            <Typography.Text code copyable>
              {setup.secret}
            </Typography.Text>
          </Typography.Text>
          <Space.Compact>
            <Input
              aria-label={t('totp.code')}
              placeholder={t('totp.code')}
              inputMode="numeric"
              autoComplete="one-time-code"
              value={code}
              onChange={(e) => setCode(e.target.value)}
              status={code && !valid ? 'error' : ''}
            />
            <Button
              type="primary"
              disabled={!valid}
              loading={busy}
              onClick={() =>
                void run(async () => {
                  if (!valid) return
                  const out = await client.auth.totpEnable({ enrollToken: setup.enrollToken, code: valid })
                  setCodes(out.recoveryCodes)
                  void message.success(t('totp.enabled'))
                  setSetup(null)
                  setCode('')
                  await refresh()
                })
              }
            >
              {t('totp.verify')}
            </Button>
          </Space.Compact>
          {code && !valid && <Typography.Text type="danger">{t('totp.codeInvalid')}</Typography.Text>}
        </Space>
      )}
    </Card>
  )
}

const WEBAUTHN_KEY = ['platform.auth.webauthn.list']

/** WebAuthn 凭据：注册走 POST /auth/webauthn/register/begin|finish；列表与删除为 platform.auth.webauthn.list / delete（仅界面，第 9.2.3 节）。 */
function WebAuthnCard() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const [name, setName] = useState('')
  const supported = webauthnSupported()
  const q = useQuery({
    queryKey: WEBAUTHN_KEY,
    queryFn: () => client.call<WebAuthnListOutput>('platform.auth.webauthn.list'),
  })
  const add = () =>
    void run(async () => {
      const ok = await registerSecurityKey(client.auth, name, (o) => navigator.credentials.create(o))
      if (!ok) {
        void message.info(t('webauthn.cancelled'))
        return
      }
      void message.success(t('webauthn.added'))
      setName('')
      await qc.invalidateQueries({ queryKey: WEBAUTHN_KEY })
    })
  return (
    <Card title={t('webauthn.title')}>
      {!supported && (
        <Alert type="info" showIcon title={t('webauthn.unsupported')} style={{ marginBottom: tokens.space[3] }} />
      )}
      <Space.Compact style={{ marginBottom: tokens.space[3] }}>
        <Input
          aria-label={t('webauthn.name')}
          placeholder={t('webauthn.namePlaceholder')}
          value={name}
          maxLength={64}
          onChange={(e) => setName(e.target.value)}
        />
        <Button type="primary" disabled={!supported || !name.trim()} loading={busy} onClick={add}>
          {t('webauthn.add')}
        </Button>
      </Space.Compact>
      <List<WebAuthnCredential>
        dataSource={q.data?.items ?? []}
        loading={q.isPending}
        locale={{
          emptyText: queryEmpty(
            q,
            <EmptyState
              size="compact"
              illustration="start"
              title={t('webauthn.empty')}
              description={t('webauthn.emptyHint')}
            />,
          ),
        }}
        renderItem={(c) => (
          <List.Item
            key={c.id}
            actions={[
              <RowActions
                key="d"
                actions={[
                  {
                    key: 'delete',
                    label: t('ops.delete'),
                    action: 'webauthn-delete',
                    danger: true,
                    confirm: { title: t('webauthn.deleteConfirm') },
                    onClick: () =>
                      void run(async () => {
                        await client.call('platform.auth.webauthn.delete', { id: c.id })
                        await qc.invalidateQueries({ queryKey: WEBAUTHN_KEY })
                      }),
                  },
                ]}
              />,
            ]}
          >
            <List.Item.Meta
              title={c.name}
              description={`${t('ops.createdAt')} ${c.createdAt}${c.lastUsedAt ? ` · ${t('webauthn.lastUsed')} ${c.lastUsedAt}` : ''}`}
            />
          </List.Item>
        )}
      />
    </Card>
  )
}

/** /me/security：安全设置（密码、TOTP、WebAuthn、登录设备 ADR-292）。需要重新认证时由确认流程 / 后端错误提示（第 9.2.4 节）。 */
export function SecurityPage() {
  const { t } = useTranslation()
  return (
    <Space orientation="vertical" style={{ width: '100%' }}>
      <Alert type="info" showIcon title={t('me.reauthHint')} />
      <PasswordCard />
      <TotpCard />
      <WebAuthnCard />
      <MyLoginSessionsCard />
    </Space>
  )
}
