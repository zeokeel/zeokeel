import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, usePermissionSet } from '@zeokeel/renderer'
import { cssVar, EmptyState, ErrorState, tokens } from '@zeokeel/ui'
import { Alert, Button, Card, Skeleton, Space, Typography } from 'antd'
import { useMemo, useState } from 'react'
import { appsQuery } from '../../shared/apps.ts'
import { idem, useAction } from '../../shared/useAction.ts'
import { AdminPage } from './AdminPage.tsx'
import { AdminScopeBanner } from './AdminScopeBanner.tsx'
import { EffectivePreview } from './McpPage/EffectivePreview.tsx'
import { GrantDialog } from './McpPage/GrantDialog.tsx'
import { McpGrantsTable } from './McpPage/McpGrantsTable.tsx'
import {
  EFFECTIVE_QUERY_KEY,
  extPrefixesFromGrants,
  federationQuery,
  GRANTS_QUERY_KEY,
  grantsQuery,
  MANUAL_TARGET,
  type McpGrantItem,
  mcpRole,
  removeGrant,
  targetChoices,
} from './mcpGrant.ts'

export { EffectiveResultView } from './McpPage/EffectiveResultView.tsx'
export { McpGrantsTable } from './McpPage/McpGrantsTable.tsx'

/**
 * /admin/mcp：MCP 人员授权与有效权限预览（第 20.4.1、20.6.7 节）。
 * 主路径：选主体 → 选目标 → 选模板（高级里再设工具限制）；预览卡说明「该用户在该目标上实际可用阶段与工具」。
 * 分级管理员（org_admin）只能管理外部服务（ext:<prefix>）的授权与预览，且不调用仅平台管理员可用的外部服务清单。
 */
export function McpPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const perms = usePermissionSet()
  // 管理范围只读权限集（ADR-232、233）：mcpAccess = all 管理全部；ext 只管理外部服务
  const role = mcpRole(perms?.mcpAccess)
  const admin = role === 'all'
  const [dialog, setDialog] = useState<{ mode: 'create' } | { mode: 'edit'; grant: McpGrantItem } | null>(null)
  const grantsQ = useQuery(grantsQuery(client))
  const appsQ = useQuery({ ...appsQuery(client), enabled: admin })
  const serversQ = useQuery({ ...federationQuery(client), enabled: admin })
  const grants = grantsQ.data?.items ?? []
  const apps = admin ? (appsQ.data ?? []) : []
  const servers = admin ? (serversQ.data?.servers ?? []) : []
  const knownExtPrefixes = useMemo(() => extPrefixesFromGrants(grants), [grants])
  const appsFailed = admin && appsQ.isError
  const serversFailed = admin && serversQ.isError
  const manualExt = !admin || serversFailed
  const extCount = targetChoices({ role, apps, servers, knownExtPrefixes, allowAll: true, manualExt }).filter(
    (c) => c.kind === 'ext',
  ).length
  const defaultTarget = role === 'ext' && extCount === 0 ? MANUAL_TARGET : undefined

  const refresh = () => {
    void qc.invalidateQueries({ queryKey: GRANTS_QUERY_KEY })
    void qc.invalidateQueries({ queryKey: [EFFECTIVE_QUERY_KEY] })
  }
  const openCreate = () => setDialog({ mode: 'create' })
  const openEdit = (g: McpGrantItem) => setDialog({ mode: 'edit', grant: g })
  const remove = (g: McpGrantItem) =>
    void run(async () => {
      await removeGrant(client, g.id, idem())
      void message.success(t('mcp.deleted'))
      refresh()
    })

  if (perms === undefined) {
    return (
      <AdminPage title={t('mcp.title')} description={t('mcp.subtitle')}>
        <Skeleton active />
      </AdminPage>
    )
  }

  return (
    <AdminPage
      title={t('mcp.title')}
      description={t('mcp.subtitle')}
      actions={
        <Button type="primary" data-action="add-grant" onClick={openCreate}>
          {t('mcp.add')}
        </Button>
      }
    >
      <AdminScopeBanner />
      {!admin && (
        <Alert
          type="info"
          showIcon
          data-zk="mcp-org-hint"
          style={{ marginBottom: tokens.space[4] }}
          title={t('mcp.orgHint.title')}
          description={t('mcp.orgHint.desc')}
        />
      )}
      {appsFailed && (
        <Alert
          type="warning"
          showIcon
          data-zk="mcp-apps-unavailable"
          style={{ marginBottom: tokens.space[4] }}
          title={t('mcp.appsUnavailable')}
          action={
            <Button size="small" onClick={() => void appsQ.refetch()}>
              {t('zk.empty.retry')}
            </Button>
          }
        />
      )}
      {serversFailed && (
        <Alert
          type="warning"
          showIcon
          data-zk="mcp-servers-unavailable"
          style={{ marginBottom: tokens.space[4] }}
          title={t('mcp.serversUnavailable')}
          action={
            <Button size="small" onClick={() => void serversQ.refetch()}>
              {t('zk.empty.retry')}
            </Button>
          }
        />
      )}
      <Space orientation="vertical" size={tokens.layout.cardGap} style={{ width: '100%' }}>
        <Card data-zk="mcp-preview" title={t('mcp.preview.title')}>
          <Typography.Paragraph type="secondary" style={{ marginTop: 0 }}>
            {t('mcp.preview.subtitle')}
          </Typography.Paragraph>
          <EffectivePreview
            role={role}
            apps={apps}
            servers={servers}
            knownExtPrefixes={knownExtPrefixes}
            manualExt={manualExt}
          />
        </Card>
        <Card
          data-zk="mcp-grants"
          title={t('mcp.grants.title')}
          extra={
            grants.length > 0 ? (
              <span
                data-zk="mcp-grant-count"
                style={{ color: cssVar('color.textSecondary'), fontSize: tokens.font.size.xs }}
              >
                {t('mcp.grants.count', { count: grants.length })}
              </span>
            ) : undefined
          }
        >
          {grantsQ.isError && grantsQ.data === undefined ? (
            <ErrorState error={grantsQ.error} onRetry={() => void grantsQ.refetch()} />
          ) : grantsQ.isPending ? (
            <Skeleton active />
          ) : grants.length === 0 ? (
            <EmptyState
              illustration="inbox"
              title={admin ? t('mcp.empty.title') : t('mcp.empty.extTitle')}
              description={admin ? t('mcp.empty.desc') : t('mcp.empty.extDesc')}
              action={
                <Button type="link" data-action="empty-add-grant" onClick={openCreate}>
                  {admin ? t('mcp.empty.action') : t('mcp.empty.extAction')}
                </Button>
              }
            />
          ) : (
            <McpGrantsTable
              grants={grants}
              apps={apps}
              servers={servers}
              busy={busy}
              onEdit={openEdit}
              onDelete={remove}
            />
          )}
        </Card>
      </Space>
      <GrantDialog
        open={dialog !== null}
        editing={dialog?.mode === 'edit' ? dialog.grant : null}
        role={role}
        apps={apps}
        servers={servers}
        knownExtPrefixes={knownExtPrefixes}
        manualExt={manualExt}
        appsLoading={admin && appsQ.isPending}
        serversLoading={admin && serversQ.isPending}
        defaultTarget={defaultTarget}
        onClose={() => setDialog(null)}
        onSaved={refresh}
      />
    </AdminPage>
  )
}
