import type { AppItemV2 } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { PageHeader, tokens } from '@zeokeel/ui'
import { Link } from 'react-router'
import { useApps } from '../../shared/apps.ts'
import { McpConnectView, useSiteBase } from '../../shared/McpConnect.tsx'
import { mcpAppEndpoints } from '../../shared/mcpConnect.ts'
import { PageGuide } from '../../shared/PageGuide.tsx'

/** /me/mcp：在其他 AI 工具中使用（原名 "连接 AI 助手"，ADR-342）——聚合地址、接入步骤与配置示例、可单独连接的平台与应用端点（第 10.10.2 节，ADR-105）。 */
export function McpConnectPage() {
  const { t } = useTranslation()
  const base = useSiteBase()
  const apps = useApps()
  // 缓存中的项来自 platform.app.list 的 v2 输出（含 myAccess、branding）
  const rows = mcpAppEndpoints((apps.data ?? []) as AppItemV2[], base)
  return (
    <div data-zk="mcp-connect">
      <PageHeader title={t('mcpConnect.title')} description={t('mcpConnect.intro')} />
      <PageGuide
        text={{
          whatLabel: t('meGuide.whatLabel'),
          what: t('meGuide.mcp.what'),
          todoLabel: t('meGuide.todoLabel'),
          todo: t('meGuide.mcp.todo'),
        }}
        style={{ marginBottom: tokens.layout.cardGap }}
      />
      <McpConnectView base={base} apps={rows} techLabel={t('meGuide.forTech')} />
      <div data-zk="my-mcp-link" style={{ marginTop: tokens.layout.cardGap, fontSize: tokens.font.size.xs }}>
        {t('mcpConnect.myMcpHint')} <Link to="/me/mcp-connections">{t('myMcp.title')}</Link>
      </div>
    </div>
  )
}
