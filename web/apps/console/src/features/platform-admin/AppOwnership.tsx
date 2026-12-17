// 平台管理：应用负责人人数、"接管应用"（platform.app.assign_owner，ADR-235）与人员详情 "应用与角色"（platform.user.app_access，ADR-239）。

import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { AssignOwnerOutput, ExplainedRole, UserAppAccessOutput } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, useMe } from '@zeokeel/renderer'
import { cssVar, EmptyState, ErrorState, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, Button, Input, List, Modal, Skeleton, Space, Typography } from 'antd'
import { useState } from 'react'
import { APPS_QUERY_KEY, useApps } from '../../shared/apps.ts'
import { UserSearchSelect } from '../../shared/pickers.tsx'
import { idem, useAction } from '../../shared/useAction.ts'
import { sourceText } from '../app-admin/roleMembers.ts'

/** 负责人列：0 人标红 "无负责人"；旧后端没有 ownerCount 时不显示。 */
export function OwnerCountCell({ count }: { count: number | undefined }) {
  const { t } = useTranslation()
  if (count === undefined) return null
  return count === 0 ? (
    <StatusTag tone="error" data-zk="owner-count" data-count={0}>
      {t('appOwnership.noOwner')}
    </StatusTag>
  ) : (
    <span data-zk="owner-count" data-count={count}>
      {t('appOwnership.ownerCount', { count })}
    </span>
  )
}

/** platform.app.assign_owner 的参数：人员与原因（去掉空白后）必填。 */
export function takeoverArgs(
  app: string,
  userId: string | undefined,
  reason: string,
): { app: string; userId: string; reason: string } | undefined {
  const r = reason.trim()
  if (!userId || !r) return undefined
  return { app, userId, reason: r }
}

/**
 * "接管应用" 对话框：选择人员（默认自己）、填写原因，调用 platform.app.assign_owner。
 * 该能力为最高风险、需要人工确认：后端返回 428 后由全局确认流程显示服务端摘要并要求重新认证。
 */
export function TakeoverDialog({
  app,
  onClose,
  onDone,
}: {
  app: { key: string; name: string }
  onClose: () => void
  onDone?: (out: AssignOwnerOutput) => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const me = useMe()
  const { busy, run, message } = useAction()
  const [user, setUser] = useState<{ id: string; label?: string | undefined }>()
  const [reason, setReason] = useState('')
  const picked = user ?? (me.data ? { id: me.data.id, label: me.data.displayName } : undefined)
  const args = takeoverArgs(app.key, picked?.id, reason)
  return (
    <Modal
      open
      title={t('appOwnership.takeoverTitle', { app: app.name })}
      onCancel={onClose}
      okText={t('appOwnership.takeoverOk')}
      okButtonProps={{ disabled: !args, danger: true, ...({ 'data-action': 'takeover-ok' } as object) }}
      confirmLoading={busy}
      onOk={() =>
        void run(async () => {
          if (!args) return
          const out = await client.call<AssignOwnerOutput>('platform.app.assign_owner', { ...args }, idem())
          void message.success(
            out.created ? t('appOwnership.takeoverDone', { app: app.name }) : t('appOwnership.alreadyOwner'),
          )
          onClose()
          await qc.invalidateQueries({ queryKey: APPS_QUERY_KEY })
          await qc.invalidateQueries({ queryKey: ['platform.user.app_access'] })
          onDone?.(out)
        })
      }
    >
      <Space orientation="vertical" style={{ width: '100%' }} data-zk="takeover-dialog">
        <Alert type="warning" showIcon title={t('appOwnership.takeoverHint')} />
        <Typography.Text>{t('appOwnership.takeoverUser')}</Typography.Text>
        <UserSearchSelect
          aria-label={t('appOwnership.takeoverUser')}
          value={picked?.id ?? null}
          initialLabel={picked?.label}
          onChange={(id, label) => setUser(id ? { id, label } : undefined)}
        />
        <Typography.Text>{t('appOwnership.reason')}</Typography.Text>
        <Input.TextArea
          aria-label={t('appOwnership.reason')}
          placeholder={t('appOwnership.reasonPlaceholder')}
          value={reason}
          onChange={(e) => setReason(e.target.value)}
          autoSize={{ minRows: 2, maxRows: 4 }}
          maxLength={500}
        />
      </Space>
    </Modal>
  )
}

function RoleLines({ roles }: { roles: ExplainedRole[] }) {
  const { t } = useTranslation()
  return (
    <Space orientation="vertical" size={2}>
      {roles.map((r) => (
        <span key={r.id}>
          <Typography.Text strong>{r.title || r.name}</Typography.Text>
          <span style={{ color: cssVar('color.textSecondary'), marginInlineStart: tokens.space[2] }}>
            {r.sources.map((s) => sourceText(t, s)).join('；')}
          </span>
        </span>
      ))}
    </Space>
  )
}

/** 人员详情 "应用与角色" 视图：各应用的有效角色与来源；无负责人的应用可 "接管应用"。 */
export function UserAppAccessView({
  data,
  ownerCounts,
  canTakeover,
  onTakeover,
}: {
  data: UserAppAccessOutput
  ownerCounts: Record<string, number | undefined>
  canTakeover: boolean
  onTakeover: (app: { key: string; name: string }) => void
}) {
  const { t } = useTranslation()
  const withRoles = data.apps.filter((a) => a.roles.length > 0 || testRoles(a.test).length > 0)
  const ownerless = data.apps.filter((a) => ownerCounts[a.key] === 0)
  const rows = [...withRoles, ...ownerless.filter((a) => !withRoles.includes(a))]
  if (rows.length === 0) return <EmptyState size="compact" illustration="apps" title={t('appOwnership.noApps')} />
  return (
    <List
      data-zk="user-app-access"
      dataSource={rows}
      renderItem={(a) => {
        const test = testRoles(a.test)
        return (
          <List.Item
            key={a.key}
            actions={
              canTakeover && ownerCounts[a.key] === 0
                ? [
                    <Button key="t" size="small" onClick={() => onTakeover(a)} data-action="app-takeover">
                      {t('appOwnership.takeover')}
                    </Button>,
                  ]
                : []
            }
          >
            <Space orientation="vertical" size={2} style={{ width: '100%' }}>
              <Space>
                <Typography.Text strong>{a.name}</Typography.Text>
                {ownerCounts[a.key] === 0 && <OwnerCountCell count={0} />}
              </Space>
              {a.roles.length > 0 ? (
                <RoleLines roles={a.roles} />
              ) : (
                <Typography.Text type="secondary">{t('appOwnership.noRoleInApp')}</Typography.Text>
              )}
              {test.length > 0 && (
                <div>
                  <Typography.Text type="secondary">{t('appRoles.testRoles')}：</Typography.Text>
                  <RoleLines roles={test} />
                </div>
              )}
            </Space>
          </List.Item>
        )
      }}
    />
  )
}

function testRoles(test: ExplainedRole[] | { roles: ExplainedRole[] } | undefined): ExplainedRole[] {
  if (!test) return []
  return Array.isArray(test) ? test : test.roles
}

/** 人员详情抽屉中的 "应用与角色" 区块（platform.user.app_access）。 */
export function UserAppAccess({ userId, canTakeover }: { userId: string; canTakeover: boolean }) {
  const client = useApiClient()
  const apps = useApps()
  const [takeover, setTakeover] = useState<{ key: string; name: string }>()
  const q = useQuery({
    queryKey: ['platform.user.app_access', userId],
    queryFn: ({ signal }) => client.call<UserAppAccessOutput>('platform.user.app_access', { userId }, { signal }),
  })
  const ownerCounts = Object.fromEntries((apps.data ?? []).map((a) => [a.key, a.ownerCount]))
  if (q.error) return <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  if (!q.data) return <Skeleton active />
  return (
    <>
      <UserAppAccessView data={q.data} ownerCounts={ownerCounts} canTakeover={canTakeover} onTakeover={setTakeover} />
      {takeover && <TakeoverDialog app={takeover} onClose={() => setTakeover(undefined)} />}
    </>
  )
}
