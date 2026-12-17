import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, px, tokens } from '@zeokeel/ui'
import { Card, Switch, Typography } from 'antd'
import { idem, useAction } from '../../shared/useAction.ts'
import type { PersonalMcpAdmin } from './myMcp.ts'

const KEY = ['platform.federation.personal.get'] as const

/** 管理员：是否允许员工添加个人 MCP 连接，以及使用情况（第 10.14.10 节，ADR-342）。 */
export function PersonalMcpAdminCard() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const q = useQuery({
    queryKey: KEY,
    queryFn: () => client.call<PersonalMcpAdmin>('platform.federation.personal.get', {}),
  })
  if (!q.data) return null
  const d = q.data
  return (
    <Card size="small" data-zk="personal-mcp-admin" style={{ marginBottom: tokens.layout.cardGap }}>
      <div style={{ display: 'flex', gap: tokens.space[3], alignItems: 'center', flexWrap: 'wrap' }}>
        <Switch
          data-action="personal-mcp-allow"
          aria-label={t('myMcpAdmin.allow')}
          checked={d.allowed}
          loading={busy}
          onChange={(on) =>
            void run(async () => {
              await client.call('platform.federation.personal.set', { allowed: on }, idem())
              void message.success(on ? t('myMcpAdmin.onOk') : t('myMcpAdmin.offOk'))
              await qc.invalidateQueries({ queryKey: KEY })
            })
          }
        />
        <div data-zk="personal-mcp-text" style={{ flex: 1, minWidth: px(200) }}>
          <Typography.Text strong>{t('myMcpAdmin.allow')}</Typography.Text>
          <div style={{ color: cssVar('color.textSecondary'), fontSize: tokens.font.size.xs }}>
            {d.allowed ? t('myMcpAdmin.onDesc') : t('myMcpAdmin.offDesc')}
          </div>
        </div>
        <Typography.Text type="secondary" data-zk="personal-mcp-stats">
          {t('myMcpAdmin.stats', { servers: d.servers, users: d.users, enabled: d.enabledServers })}
        </Typography.Text>
      </div>
    </Card>
  )
}
