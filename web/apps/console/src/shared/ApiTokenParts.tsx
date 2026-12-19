// 访问令牌的通用界面部件（个人 "我的 API 令牌" 与平台管理 "服务账号密钥" 共用；ADR-080）。
import { type ApiToken, apiTokenExample, parseTokenScope, type TokenLevel } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { EmptyState, RowActions, StatusTag, type StatusTone, tokens } from '@zeokeel/ui'
import { Alert, Form, Radio, Select, Space, Table, Tag, Typography } from 'antd'
import { useDateTime } from './datetime.ts'

const STATUS_TONE = { active: 'success', expired: 'neutral', revoked: 'error' } as const
/** 权限级别：只读、读写、管理（与记录共享的 "可查看 / 可编辑" 同一配色）。 */
const LEVEL_TONE: Record<string, StatusTone> = { read: 'processing', write: 'warning', admin: 'error' }

/** 访问范围标签：平台 · 只读、客户管理 · 读写……（不显示内部 scope 写法）。 */
export function TokenScopeTags({ scopes, appName }: { scopes: readonly string[]; appName: (key: string) => string }) {
  const { t } = useTranslation()
  return (
    <Space size={[4, 4]} wrap>
      {scopes.map((s) => {
        const p = parseTokenScope(s)
        if (!p) return <Tag key={s}>{s}</Tag>
        const target = p.target === 'platform' ? t('apiToken.platform') : appName(p.app)
        return (
          <StatusTag key={s} tone={LEVEL_TONE[p.level] ?? 'error'}>
            {`${target} · ${t(`apiToken.level.${p.level}`)}`}
          </StatusTag>
        )
      })}
    </Space>
  )
}

/** 令牌列表：名称与前缀、访问范围、到期、最近使用、状态；有效的可吊销。 */
export function ApiTokenTable({
  items,
  appName,
  busy,
  loading,
  onRevoke,
}: {
  items: ApiToken[]
  appName: (key: string) => string
  busy?: boolean
  loading?: boolean
  onRevoke: (t: ApiToken) => void
}) {
  const { t } = useTranslation()
  const dt = useDateTime()
  return (
    <Table<ApiToken>
      rowKey="id"
      size="middle"
      loading={loading}
      dataSource={items}
      pagination={false}
      locale={{
        emptyText: (
          <EmptyState
            size="compact"
            illustration="inbox"
            title={t('apiToken.empty')}
            description={t('apiToken.emptyHint')}
          />
        ),
      }}
      columns={[
        {
          title: t('apiToken.name'),
          key: 'name',
          render: (_: unknown, x) => (
            <Space orientation="vertical" size={0}>
              <Typography.Text strong>{x.name}</Typography.Text>
              <Typography.Text type="secondary" code>
                {`${x.displayPrefix}…`}
              </Typography.Text>
            </Space>
          ),
        },
        {
          title: t('apiToken.scopes'),
          key: 'scopes',
          render: (_: unknown, x) => <TokenScopeTags scopes={x.scopes} appName={appName} />,
        },
        { title: t('apiToken.expiresAt'), dataIndex: 'expiresAt', render: (v: string) => dt(v) },
        {
          title: t('apiToken.lastUsed'),
          key: 'lastUsed',
          render: (_: unknown, x) =>
            x.lastUsedAt ? `${dt(x.lastUsedAt)}${x.lastUsedIp ? ` · ${x.lastUsedIp}` : ''}` : t('apiToken.neverUsed'),
        },
        {
          title: t('apiToken.status'),
          dataIndex: 'status',
          render: (s: ApiToken['status']) => <StatusTag tone={STATUS_TONE[s]}>{t(`apiToken.statuses.${s}`)}</StatusTag>,
        },
        {
          title: '',
          key: 'ops',
          render: (_: unknown, x) =>
            x.status === 'active' ? (
              <RowActions
                actions={[
                  {
                    key: 'revoke',
                    label: t('apiToken.revoke'),
                    action: 'token-revoke',
                    danger: true,
                    disabled: !!busy,
                    confirm: { title: t('apiToken.revokeConfirm') },
                    onClick: () => onRevoke(x),
                  },
                ]}
              />
            ) : null,
        },
      ]}
    />
  )
}

export interface ScopeApp {
  key: string
  name: string
  /** 可授予的最高级别（个人令牌：应用管理员为 admin，其余为 write）。 */
  max: Exclude<TokenLevel, 'none'>
}

const APP_LEVELS: TokenLevel[] = ['none', 'read', 'write', 'admin']

/** 访问范围字段（放在 Form 中）：平台（不需要 / 只读 / 读写）与每个应用（不访问 / 只读 / 读写 / 管理）。 */
export function TokenScopeFields({ apps }: { apps: ScopeApp[] }) {
  const { t } = useTranslation()
  return (
    <>
      <Form.Item name="platform" label={t('apiToken.platformAccess')} extra={t('apiToken.platformHint')}>
        <Radio.Group
          options={(['none', 'read', 'write'] as const).map((l) => ({ value: l, label: t(`apiToken.level.${l}`) }))}
        />
      </Form.Item>
      <Form.Item label={t('apiToken.appAccess')} extra={apps.length ? t('apiToken.appHint') : t('apiToken.noApps')}>
        <Space orientation="vertical" style={{ width: '100%' }}>
          {apps.map((a) => (
            <Space key={a.key} style={{ width: '100%', justifyContent: 'space-between' }}>
              <Typography.Text>{a.name}</Typography.Text>
              <Form.Item name={['apps', a.key]} noStyle>
                <Select
                  aria-label={t('apiToken.appLevel', { name: a.name })}
                  style={{ width: tokens.control.width.sm }}
                  options={APP_LEVELS.slice(0, APP_LEVELS.indexOf(a.max) + 1).map((l) => ({
                    value: l,
                    label: t(`apiToken.level.${l}`),
                  }))}
                />
              </Form.Item>
            </Space>
          ))}
        </Space>
      </Form.Item>
    </>
  )
}

/** 新令牌：只显示这一次，可复制，并给出调用示例。 */
export function TokenCreatedView({ token, site, scopes }: { token: string; site: string; scopes: readonly string[] }) {
  const { t } = useTranslation()
  return (
    <Space orientation="vertical" style={{ width: '100%' }} data-zk="token-created">
      <Alert type="warning" showIcon title={t('apiToken.showOnce')} />
      <Typography.Paragraph copyable={{ text: token }} code style={{ wordBreak: 'break-all' }} data-zk="token-value">
        {token}
      </Typography.Paragraph>
      <Typography.Text type="secondary">{t('apiToken.example')}</Typography.Text>
      <Typography.Paragraph copyable>
        <pre style={{ margin: 0, whiteSpace: 'pre-wrap', wordBreak: 'break-all' }}>
          {apiTokenExample(site, token, scopes)}
        </pre>
      </Typography.Paragraph>
    </Space>
  )
}
