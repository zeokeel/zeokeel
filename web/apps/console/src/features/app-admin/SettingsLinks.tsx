import { ApiOutlined, BarChartOutlined, KeyOutlined, RightOutlined } from '@ant-design/icons'
import { useTranslation } from '@zeokeel/i18n'
import { tokens } from '@zeokeel/ui'
import { Card, List } from 'antd'
import type { ReactNode } from 'react'
import { Link } from 'react-router'
import { useCapabilities } from '../useNav.ts'

export interface SettingsSubpage {
  key: 'secrets' | 'inbound' | 'bi'
  /** i18n 键 */
  title: string
  desc: string
  to: string
}

const SUBPAGES: ReadonlyArray<Omit<SettingsSubpage, 'to'> & { cap: string }> = [
  { key: 'secrets', title: 'secrets.title', desc: 'appSettings.secretsHint', cap: 'secret.list' },
  { key: 'inbound', title: 'inbound.title', desc: 'appSettings.inboundHint', cap: 'inbound.list' },
  { key: 'bi', title: 'bi.title', desc: 'appSettings.biHint', cap: 'bi.credentials.reset' },
]

const ICON: Record<SettingsSubpage['key'], ReactNode> = {
  secrets: <KeyOutlined />,
  inbound: <ApiOutlined />,
  bi: <BarChartOutlined />,
}

/** 构建工作室 "设置" 下的子页（第 12.2 节 settings/secrets、inbound、bi），按应用能力显示。 */
export function settingsSubpages(app: string, caps: ReadonlySet<string> | undefined): SettingsSubpage[] {
  if (!caps) return []
  return SUBPAGES.filter((s) => caps.has(`${app}.${s.cap}`)).map(({ cap: _cap, ...s }) => ({
    ...s,
    to: `/studio/${encodeURIComponent(app)}/settings/${s.key}`,
  }))
}

export function SettingsSubpagesView({ items }: { items: SettingsSubpage[] }) {
  const { t } = useTranslation()
  if (items.length === 0) return null
  return (
    <Card
      size="small"
      title={t('appSettings.integrations')}
      data-zk="settings-subpages"
      styles={{ body: { padding: 0 } }}
    >
      <List
        dataSource={items}
        renderItem={(s) => (
          <List.Item key={s.key} style={{ paddingInline: tokens.layout.cardPadding }} extra={<RightOutlined />}>
            <List.Item.Meta
              avatar={ICON[s.key]}
              title={
                <Link to={s.to} data-action={`settings-${s.key}`}>
                  {t(s.title)}
                </Link>
              }
              description={t(s.desc)}
            />
          </List.Item>
        )}
      />
    </Card>
  )
}

/** 应用设置页中的 "集成与访问" 卡片：密钥、入站接口、BI 访问（缺口 6，ADR-121）。 */
export function SettingsSubpages({ app }: { app: string }) {
  return <SettingsSubpagesView items={settingsSubpages(app, useCapabilities(app))} />
}
