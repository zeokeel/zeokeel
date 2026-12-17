import type { AppItem, FederationServer } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { cssVar, RowActions, StatusTag, tokens } from '@zeokeel/ui'
import { Space, Table, Tag } from 'antd'
import { type McpGrantItem, stageTone, targetInfo, toolFilterSummary } from '../mcpGrant.ts'
import { filterSummaryText, stageLabel, subjectNameOf, subjectTypeLabel, targetText } from './parts.tsx'

// ---------- 已授权列表 ----------

export function McpGrantsTable({
  grants,
  apps,
  servers,
  busy,
  onEdit,
  onDelete,
}: {
  grants: readonly McpGrantItem[]
  apps: readonly Pick<AppItem, 'key' | 'name'>[]
  servers: readonly Pick<FederationServer, 'prefix' | 'title'>[]
  busy?: boolean
  onEdit: (g: McpGrantItem) => void
  onDelete: (g: McpGrantItem) => void
}) {
  const { t } = useTranslation()
  return (
    <Table<McpGrantItem>
      rowKey="id"
      dataSource={[...grants]}
      pagination={false}
      scroll={{ x: 760 }}
      columns={[
        {
          title: t('mcp.col.subject'),
          key: 'subject',
          render: (_: unknown, g: McpGrantItem) => (
            <Space size={tokens.space[1]} wrap>
              <Tag>{subjectTypeLabel(t, g.subjectType)}</Tag>
              <span style={{ color: cssVar('color.text') }}>{subjectNameOf(t, g)}</span>
              {g.subjectType === 'department' && g.includeSubDepartments && (
                <StatusTag tone="accent" data-zk="include-sub-tag">
                  {t('mcp.includeSubTag')}
                </StatusTag>
              )}
            </Space>
          ),
        },
        {
          title: t('mcp.col.target'),
          key: 'target',
          render: (_: unknown, g: McpGrantItem) => targetText(targetInfo(g.app, apps, servers), t),
        },
        {
          title: t('mcp.col.stage'),
          key: 'stage',
          render: (_: unknown, g: McpGrantItem) => (
            <StatusTag tone={stageTone(g.maxStage)} data-zk="grant-stage">
              {stageLabel(t, g.maxStage)}
            </StatusTag>
          ),
        },
        {
          title: t('mcp.col.tools'),
          key: 'tools',
          render: (_: unknown, g: McpGrantItem) => (
            <span style={{ color: cssVar('color.textSecondary') }}>
              {filterSummaryText(t, toolFilterSummary(g.toolFilter))}
            </span>
          ),
        },
        {
          title: t('ops.actions'),
          key: 'ops',
          width: 96,
          render: (_: unknown, g: McpGrantItem) => {
            const subject = subjectNameOf(t, g)
            const target = targetText(targetInfo(g.app, apps, servers), t)
            return (
              <RowActions
                inline={1}
                actions={[
                  {
                    key: 'edit',
                    label: t('ops.edit'),
                    action: 'grant-edit',
                    onClick: () => onEdit(g),
                  },
                  {
                    key: 'delete',
                    label: t('ops.delete'),
                    action: 'grant-delete',
                    danger: true,
                    disabled: busy,
                    confirm: {
                      title: t('mcp.deleteConfirmTitle'),
                      description: t('mcp.deleteConfirmDesc', { subject, target }),
                    },
                    onClick: () => onDelete(g),
                  },
                ]}
              />
            )
          },
        },
      ]}
    />
  )
}
