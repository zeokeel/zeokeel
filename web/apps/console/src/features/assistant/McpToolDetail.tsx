// 我的 MCP 连接的步骤展示（ADR-341）：标题前加插头图标；失败时展开显示原因与 "去检查连接" 链接。

import { ApiOutlined } from '@ant-design/icons'
import { useTranslation } from '@zeokeel/i18n'
import { cssVar, tokens } from '@zeokeel/ui'
import { Link } from 'react-router'
import type { ChatEntry } from './personalAssistant.ts'

export function McpStepIcon({ entry }: { entry: ChatEntry }) {
  if (!entry.mcp) return null
  return (
    <ApiOutlined
      data-zk="step-mcp-icon"
      aria-hidden="true"
      style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textTertiary'), marginRight: tokens.space[1] }}
    />
  )
}

export function McpToolDetail({ entry }: { entry: ChatEntry }) {
  const { t } = useTranslation()
  if (!entry.mcp?.error) return null
  return (
    <div data-zk="step-mcp-error" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[1] }}>
      <span style={{ color: cssVar('color.textSecondary') }}>{entry.mcp.error}</span>
      <Link to="/me/mcp-connections" style={{ color: cssVar('color.primary'), alignSelf: 'flex-start' }}>
        {t('assistantSteps.mcpCheck')}
      </Link>
    </div>
  )
}
