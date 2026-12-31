import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { AppItemV2, CompanyItem, CompanyListOutput, SettingsGetOutput } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, errorText, hairline, PageHeader, StatusTag, type StatusTone, tokens } from '@zeokeel/ui'
import { Alert, Card, Descriptions, Select, Skeleton, Space, Table, Tag, Typography } from 'antd'
import { useState } from 'react'
import { Link, useParams } from 'react-router'
import { McpAddress, useSiteBase } from '../../shared/McpConnect.tsx'
import { mcpEndpoints } from '../../shared/mcpConnect.ts'
import { idem, useAction } from '../../shared/useAction.ts'
import { BasicInfoCard } from '../builder/BasicInfoCard.tsx'
import { testEnvLoaded } from '../builder/logic.ts'
import { useCapabilities } from '../useNav.ts'
import { type AppMcpSettings, appMcpSettings, clientPoliciesFor, effectiveStage } from './adminLogic.ts'
import { SettingsSubpages } from './SettingsLinks.tsx'

const enc = encodeURIComponent

/** 所属公司（platform.app.set_company，ADR-095）：平台管理员可选择或清除，其他人只读显示。 */
/** MCP 接入阶段：与"连接 AI 工具"页同一配色（只读蓝、需确认橙、可写绿、关闭灰）。 */
const STAGE_TONE: Record<string, StatusTone> = {
  off: 'neutral',
  readonly: 'processing',
  write_confirm: 'warning',
  write: 'success',
}

export function AppCompanyView({
  companyId,
  companies,
  canEdit,
  busy,
  onChange,
}: {
  companyId: string | null | undefined
  companies: CompanyItem[]
  canEdit: boolean
  busy: boolean
  onChange: (companyId: string | null) => void
}) {
  const { t } = useTranslation()
  const name = companies.find((c) => c.id === companyId)?.name
  return (
    <Card title={t('appSettings.company')} size="small">
      <Typography.Paragraph type="secondary">{t('appSettings.companyHint')}</Typography.Paragraph>
      {canEdit ? (
        <Select
          data-testid="app-company-select"
          style={{ minWidth: 240 }}
          allowClear
          disabled={busy}
          placeholder={t('appSettings.companyPlaceholder')}
          value={companyId ?? undefined}
          options={companies.map((c) => ({ value: c.id, label: c.name }))}
          onChange={(v?: string) => onChange(v ?? null)}
        />
      ) : (
        <Typography.Text>{name ?? t('appSettings.noCompany')}</Typography.Text>
      )}
    </Card>
  )
}

/** 所属公司卡片：读取应用与公司列表，平台管理员修改时调用 platform.app.set_company。 */
function AppCompanyCard({ app }: { app: string }) {
  const client = useApiClient()
  const qc = useQueryClient()
  const caps = useCapabilities()
  const { busy, run } = useAction()
  const info = useQuery({
    queryKey: ['platform.app.get', app],
    queryFn: () => client.call<{ companyId?: string | null }>('platform.app.get', { key: app }),
  })
  const companies = useQuery({
    queryKey: ['platform.company.list'],
    queryFn: () => client.call<CompanyListOutput>('platform.company.list'),
  })
  if (!info.data || !companies.data || companies.data.items.length === 0) return null
  const change = (companyId: string | null) =>
    void run(async () => {
      await client.call('platform.app.set_company', { key: app, companyId }, idem())
      await qc.invalidateQueries({ queryKey: ['platform.app.get', app] })
    })
  return (
    <AppCompanyView
      companyId={info.data.companyId}
      companies={companies.data.items}
      canEdit={caps?.has('platform.app.set_company') ?? false}
      busy={busy}
      onChange={change}
    />
  )
}

/** 应用设置视图（基本信息之外）：外观入口、MCP 接入阶段（DSL 中设置）与适用的客户端策略（平台设置 mcp.client_policy）。 */
export function AppSettingsView({
  app,
  base = '',
  hasTest = false,
  mcp,
  policies,
  canManagePolicies,
}: {
  app: string
  /** 站点地址（useSiteBase），用于显示本应用的 MCP 地址（第 10.10.2 节，ADR-105）。 */
  base?: string
  /** 测试版已可用时附测试版地址。 */
  hasTest?: boolean
  mcp: AppMcpSettings | undefined
  policies: Array<{ clientId: string; maxStage: AppMcpSettings['stage'] }> | undefined
  canManagePolicies: boolean
}) {
  const { t } = useTranslation()
  const stage = mcp?.stage ?? 'readonly'
  const endpoints = mcpEndpoints(base)
  return (
    <Space orientation="vertical" style={{ width: '100%' }}>
      <Card title={t('appSettings.appearance')} size="small">
        <Typography.Paragraph type="secondary">{t('appSettings.appearanceHint')}</Typography.Paragraph>
        <Link to={`/studio/${enc(app)}/settings/appearance`} data-action="appearance">
          {t('appSettings.editAppearance')}
        </Link>
      </Card>
      <Card title={t('appSettings.mcp')} size="small">
        <Descriptions
          column={1}
          size="small"
          items={[
            {
              key: 'stage',
              label: t('appSettings.stage'),
              children: <StatusTag tone={STAGE_TONE[stage] ?? 'neutral'}>{t(`stage.${stage}`)}</StatusTag>,
            },
            ...(mcp?.exposure
              ? [
                  {
                    key: 'exposure',
                    label: t('appSettings.exposure'),
                    children: t(`appSettings.exposureName.${String(mcp.exposure)}`, {
                      defaultValue: String(mcp.exposure),
                    }),
                  },
                ]
              : []),
          ]}
        />
        <Typography.Paragraph data-zk="mcp-stage-desc" style={{ marginTop: tokens.space[2] }}>
          {t(`mcpConnect.app.stageDesc.${stage}`)}
        </Typography.Paragraph>
        {stage === 'off' && (
          <Alert
            type="warning"
            showIcon
            title={t('mcpConnect.app.offAlert')}
            style={{ marginBottom: tokens.space[3] }}
          />
        )}
        <Space
          orientation="vertical"
          style={{ width: '100%', marginBottom: tokens.space[3] }}
          data-zk="mcp-app-endpoints"
        >
          <Typography.Text strong>{t('mcpConnect.app.address')}</Typography.Text>
          <McpAddress url={endpoints.app(app)} zk="mcp-app-url" />
          {hasTest && (
            <>
              <Typography.Text strong>{t('mcpConnect.app.testAddress')}</Typography.Text>
              <McpAddress url={endpoints.appTest(app)} zk="mcp-app-test-url" />
            </>
          )}
          <Typography.Text type="secondary">{t('mcpConnect.app.addressHint')}</Typography.Text>
        </Space>
        <Typography.Paragraph type="secondary">{t('appSettings.stageHint')}</Typography.Paragraph>
        <Link to={`/studio/${enc(app)}/advanced/dsl`}>{t('appSettings.editDsl')}</Link>
      </Card>
      <Card title={t('appSettings.clientPolicy')} size="small">
        <Typography.Paragraph type="secondary">{t('appSettings.clientPolicyHint')}</Typography.Paragraph>
        {policies === undefined ? null : policies.length === 0 ? (
          <Typography.Text>{t('appSettings.noPolicy')}</Typography.Text>
        ) : (
          <Table
            rowKey="clientId"
            size="small"
            pagination={false}
            dataSource={policies}
            columns={[
              { title: t('oauthClient.clientId'), dataIndex: 'clientId' },
              { title: t('oauthClient.maxStage'), dataIndex: 'maxStage', render: (s: string) => t(`stage.${s}`) },
              {
                title: t('appSettings.effective'),
                key: 'eff',
                render: (_: unknown, p) => <Tag>{t(`stage.${effectiveStage(stage, p.maxStage)}`)}</Tag>,
              },
            ]}
          />
        )}
        {canManagePolicies && (
          <div style={{ marginTop: tokens.space[2] }}>
            <Link to="/admin/oauth-clients">{t('appSettings.manage')}</Link>
          </div>
        )}
      </Card>
    </Space>
  )
}

/** /studio/:app/settings：应用设置——基本信息（名称、描述）、外观入口、MCP 接入阶段与客户端策略（第 10.9.3、12.2 节）。 */
export function AppSettingsPage() {
  const { app = '' } = useParams()
  const { t } = useTranslation()
  const client = useApiClient()
  const [moreOpen, setMoreOpen] = useState(false)
  const platformCaps = useCapabilities()
  const canReadSettings = platformCaps?.has('platform.settings.get') ?? false
  const dsl = useQuery({
    queryKey: [app, 'dsl.get'],
    queryFn: () => client.call<{ content?: unknown }>(`${app}.dsl.get`),
  })
  const base = useSiteBase()
  const info = useQuery({
    queryKey: ['platform.app.get', app],
    queryFn: () => client.call<AppItemV2>('platform.app.get', { key: app }),
  })
  const policy = useQuery({
    queryKey: ['platform.settings.get', 'mcp.client_policy'],
    enabled: canReadSettings,
    queryFn: () => client.call<SettingsGetOutput>('platform.settings.get', { keys: ['mcp.client_policy'] }),
  })
  if (dsl.error) return <Alert type="error" showIcon title={errorText(t, dsl.error)} />
  if (!dsl.data) return <Skeleton active />
  // 页面标题在卡片外（ADR-140）；各设置分组是同级卡片，不再套在外层卡片里
  return (
    <>
      <PageHeader title={t('appSettings.title')} />
      <Space orientation="vertical" size={tokens.space[4]} style={{ width: '100%' }} data-zk="app-settings">
        <BasicInfoCard app={app} />
        {/* 绝大多数应用只需要改基本信息；外观、公司、集成与 MCP 等低频高级设置默认收起（ADR-555） */}
        <details
          data-zk="app-settings-more"
          open={moreOpen}
          onToggle={(e) => setMoreOpen(e.currentTarget.open)}
          style={{
            padding: tokens.layout.cardPadding,
            border: hairline(cssVar('color.border')),
            borderRadius: tokens.radius.card,
            background: cssVar('color.bgContainer'),
          }}
        >
          <summary style={{ cursor: 'pointer', fontWeight: tokens.font.weight.semibold }}>
            {t('appSettings.moreSettings')}
            <Typography.Text
              type="secondary"
              style={{
                display: 'block',
                marginTop: tokens.space[1],
                fontWeight: tokens.font.weight.regular,
                fontSize: tokens.font.size.xs,
              }}
            >
              {t('appSettings.moreSettingsHint')}
            </Typography.Text>
          </summary>
          <Space orientation="vertical" size={tokens.space[4]} style={{ width: '100%', marginTop: tokens.space[4] }}>
            <AppCompanyCard app={app} />
            <SettingsSubpages app={app} />
            <AppSettingsView
              app={app}
              base={base}
              hasTest={testEnvLoaded(info.data?.testEnvStatus)}
              mcp={appMcpSettings(dsl.data.content)}
              policies={policy.data ? clientPoliciesFor(policy.data.settings['mcp.client_policy'], app) : undefined}
              canManagePolicies={platformCaps?.has('platform.oauth.client.policy.update') ?? false}
            />
          </Space>
        </details>
      </Space>
    </>
  )
}
