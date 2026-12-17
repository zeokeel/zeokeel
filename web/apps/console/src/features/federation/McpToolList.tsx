import { useTranslation } from '@zeokeel/i18n'
import { cssVar, EmptyState, StatusTag, tokens } from '@zeokeel/ui'
import { Typography } from 'antd'
import type { PersonalMcpTool } from './myMcp.ts'

/** 工具清单：业务名 + 说明；只读工具标 "只读"。 */
export function McpToolList({ tools }: { tools: readonly PersonalMcpTool[] }) {
  const { t } = useTranslation()
  if (tools.length === 0) return <EmptyState size="inline" title={t('myMcp.noTools')} />
  return (
    <ul
      data-zk="my-mcp-tools"
      style={{ margin: 0, paddingLeft: tokens.space[4], display: 'grid', gap: tokens.space[1] }}
    >
      {tools.map((tl) => (
        <li key={tl.name}>
          <Typography.Text strong>{tl.title || tl.name}</Typography.Text>
          {tl.readOnly && (
            <StatusTag tone="neutral" style={{ marginLeft: tokens.space[2] }}>
              {t('myMcp.readOnly')}
            </StatusTag>
          )}
          {tl.description && (
            <div style={{ color: cssVar('color.textSecondary'), fontSize: tokens.font.size.xs }}>
              {tl.description.length > 160 ? `${tl.description.slice(0, 160)}…` : tl.description}
            </div>
          )}
        </li>
      ))}
    </ul>
  )
}
