import { DesktopOutlined, MobileOutlined, TabletOutlined } from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { LoginSession, LoginSessionListOutput } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { EmptyState, StatusTag, TimeText } from '@zeokeel/ui'
import { Button, Card, List, Popconfirm, Space, Typography } from 'antd'
import { idem, useAction } from '../../shared/useAction.ts'
import { ME_SESSIONS_KEY, otherSessionCount, sessionDevice, userSessionsKey } from './loginSessions.ts'

const ICON = { desktop: DesktopOutlined, mobile: MobileOutlined, tablet: TabletOutlined, app: MobileOutlined }

/**
 * 登录设备列表（ADR-292）。mode=me：本人（当前设备标记、不能单独下线、"退出其他所有设备"）；
 * mode=admin：管理员查看某员工（每个会话可下线、"全部下线"）。
 */
export function LoginSessionsView({
  mode,
  sessions,
  busy,
  loading,
  onRevoke,
  onRevokeAll,
}: {
  mode: 'me' | 'admin'
  sessions: readonly LoginSession[]
  busy: boolean
  loading?: boolean
  onRevoke: (s: LoginSession) => void
  onRevokeAll: () => void
}) {
  const { t } = useTranslation()
  const others = otherSessionCount(sessions)
  const showAll = mode === 'admin' ? sessions.length > 0 : others > 0
  return (
    <div data-zk="login-sessions">
      <List<LoginSession>
        dataSource={[...sessions]}
        loading={loading}
        locale={{
          emptyText: (
            <EmptyState
              size="compact"
              illustration="start"
              title={t('loginSessions.empty')}
              description={t('loginSessions.emptyHint')}
            />
          ),
        }}
        renderItem={(s) => {
          const Icon = ICON[s.deviceType] ?? DesktopOutlined
          const ip = s.ip ? `${s.ip}（${t(`loginSessions.ip.${s.ipKind}`)}）` : t('loginSessions.ip.unknown')
          return (
            <List.Item
              key={s.id}
              data-session={s.id}
              actions={
                s.current
                  ? []
                  : [
                      <Popconfirm
                        key="r"
                        title={t('loginSessions.revokeConfirm', { device: sessionDevice(s) })}
                        okButtonProps={{ danger: true }}
                        onConfirm={() => onRevoke(s)}
                      >
                        <Button
                          type="link"
                          danger
                          disabled={busy}
                          data-action="session-revoke"
                          style={{ paddingInline: 0 }}
                        >
                          {t('loginSessions.revoke')}
                        </Button>
                      </Popconfirm>,
                    ]
              }
            >
              <List.Item.Meta
                avatar={<Icon aria-hidden="true" style={{ fontSize: 20 }} />}
                title={
                  <Space size={8} wrap>
                    <span>{sessionDevice(s)}</span>
                    {s.current && <StatusTag tone="success">{t('loginSessions.current')}</StatusTag>}
                  </Space>
                }
                description={
                  <Space size={4} wrap split={<Typography.Text type="secondary">·</Typography.Text>}>
                    <Typography.Text type="secondary">{ip}</Typography.Text>
                    <Typography.Text type="secondary">
                      {t('loginSessions.lastActive')} <TimeText value={s.lastSeenAt} relative />
                    </Typography.Text>
                    <Typography.Text type="secondary">
                      {t('loginSessions.signedIn')} <TimeText value={s.createdAt} />
                    </Typography.Text>
                  </Space>
                }
              />
            </List.Item>
          )
        }}
      />
      {showAll && (
        <Popconfirm
          title={
            mode === 'me'
              ? t('loginSessions.revokeOthersConfirm', { count: others })
              : t('loginSessions.revokeAllConfirm')
          }
          okButtonProps={{ danger: true }}
          onConfirm={onRevokeAll}
        >
          <Button
            danger
            loading={busy}
            data-action={mode === 'me' ? 'session-revoke-others' : 'session-revoke-all'}
            style={{ marginTop: 12 }}
          >
            {mode === 'me' ? t('loginSessions.revokeOthers') : t('loginSessions.revokeAll')}
          </Button>
        </Popconfirm>
      )}
    </div>
  )
}

/** /me/security 的 "登录设备" 卡片。 */
export function MyLoginSessionsCard() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const q = useQuery({
    queryKey: ME_SESSIONS_KEY,
    queryFn: () => client.call<LoginSessionListOutput>('platform.me.session.list'),
  })
  const refresh = () => qc.invalidateQueries({ queryKey: ME_SESSIONS_KEY })
  return (
    <Card title={t('loginSessions.title')} data-zk="my-login-sessions">
      <Typography.Paragraph type="secondary">{t('loginSessions.hint')}</Typography.Paragraph>
      <LoginSessionsView
        mode="me"
        sessions={q.data?.items ?? []}
        loading={q.isPending}
        busy={busy}
        onRevoke={(s) =>
          void run(async () => {
            await client.call('platform.me.session.revoke', { id: s.id }, idem())
            void message.success(t('loginSessions.revoked'))
            await refresh()
          })
        }
        onRevokeAll={() =>
          void run(async () => {
            const r = await client.call<{ revoked: number }>('platform.me.session.revoke_others', {}, idem())
            void message.success(t('loginSessions.revokedOthers', { count: r.revoked }))
            await refresh()
          })
        }
      />
    </Card>
  )
}

/** 管理员在用户详情中查看与强制下线（platform.user.session.list / revoke；全部下线用 platform.user.revoke_sessions）。 */
export function UserLoginSessions({ userId }: { userId: string }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const q = useQuery({
    queryKey: userSessionsKey(userId),
    queryFn: () => client.call<LoginSessionListOutput>('platform.user.session.list', { userId }),
  })
  const refresh = () => qc.invalidateQueries({ queryKey: userSessionsKey(userId) })
  return (
    <LoginSessionsView
      mode="admin"
      sessions={q.data?.items ?? []}
      loading={q.isPending}
      busy={busy}
      onRevoke={(s) =>
        void run(async () => {
          await client.call('platform.user.session.revoke', { userId, id: s.id }, idem())
          void message.success(t('loginSessions.revoked'))
          await refresh()
        })
      }
      onRevokeAll={() =>
        void run(async () => {
          await client.call('platform.user.revoke_sessions', { id: userId }, idem())
          void message.success(t('loginSessions.revokedAll'))
          await refresh()
        })
      }
    />
  )
}
