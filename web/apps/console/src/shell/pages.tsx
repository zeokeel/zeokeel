import { ExportOutlined, RightOutlined } from '@ant-design/icons'
import type { AppItemV2 } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import {
  AppIcon,
  appStage,
  cssVar,
  EmptyState,
  ErrorState,
  PageHeader,
  Section,
  StatusTag,
  TemplateCard,
} from '@zeokeel/ui'
import { Button, Skeleton } from 'antd'
import { Link, Navigate, useLocation, useParams } from 'react-router'
import { useApps } from '../shared/apps.ts'
import { legacyRedirect } from './redirects.ts'
import { STUDIO_NAV } from './studioNav.ts'
import { useTemplates } from './useConsole.ts'

/** /apps/:app/*（v1 地址）→ 新地址（第 12.2 节）。 */
export function LegacyRedirect() {
  const { pathname, search, hash } = useLocation()
  return <Navigate to={legacyRedirect(pathname, search, hash) ?? '/'} replace />
}

/** 404：空状态 + 回到工作台。 */
export function ConsoleNotFound() {
  const { t } = useTranslation()
  return (
    <div className="zk-container">
      <EmptyState
        size="large"
        illustration="search"
        title={t('shell.notFoundTitle')}
        description={t('shell.notFoundHint')}
        action={
          <Link to="/" tabIndex={-1}>
            <Button type="primary">{t('shell.backHome')}</Button>
          </Link>
        }
      />
    </div>
  )
}

const STAGE_COLOR = {
  provisioning: 'default',
  building: 'blue',
  pending: 'orange',
  live: 'green',
  disabled: 'default',
} as const

/**
 * /studio/:app 概览的占位（没有功能提供工作室概览页时使用）：应用信息、站点入口与可用的管理页面。
 * 完整的概览（下一步建议、变更清单、测试版状态）由构建工作室功能提供（第 12.11.3 节）。
 */
export function StudioFallbackOverview() {
  const { t } = useTranslation()
  const { app = '' } = useParams()
  const apps = useApps()
  const info = ((apps.data ?? []) as AppItemV2[]).find((a) => a.key === app)
  const name = info?.name ?? app
  const stage = info ? appStage(info) : undefined
  return (
    <div className="zk-container">
      <PageHeader
        icon={
          <AppIcon
            name={name}
            icon={info?.branding?.icon}
            logo={info?.branding?.logo}
            color={info?.branding?.primaryColor}
            size={40}
          />
        }
        title={name}
        tags={stage && <StatusTag value={stage} color={STAGE_COLOR[stage]} label={t(`zk.app.${stage}`)} dot />}
        description={info?.description ?? undefined}
        actions={
          <a href={`/a/${encodeURIComponent(app)}`} target="_blank" rel="noreferrer">
            <Button icon={<ExportOutlined />} iconPlacement="end">
              {t('zk.app.open')}
            </Button>
          </a>
        }
      />
      <Section title={t('appAdmin.title')} flush>
        {STUDIO_NAV.filter((n) => n.path !== '').map((n) => (
          <Link key={n.key} to={`/studio/${encodeURIComponent(app)}/${n.path}`} className="zk-row-link">
            <span style={{ flex: 1 }}>{t(n.label)}</span>
            <RightOutlined aria-hidden="true" style={{ color: cssVar('color.textTertiary') }} />
          </Link>
        ))}
      </Section>
    </div>
  )
}

/** /templates 的占位（没有功能提供模板库页面时使用）：模板卡片网格。 */
export function TemplatesFallbackPage() {
  const { t } = useTranslation()
  const q = useTemplates()
  return (
    <div className="zk-container-wide">
      <PageHeader title={t('shell.templates')} description={t('workbench.fromTemplateHint')} />
      {q.error ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : q.isPending ? (
        <Skeleton active />
      ) : (q.data ?? []).length === 0 ? (
        <div className="zk-section">
          <EmptyState
            illustration="start"
            title={t('workbench.fromTemplateTitle')}
            description={t('workbench.noAiHint')}
          />
        </div>
      ) : (
        <div className="zk-grid zk-grid-templates">
          {(q.data ?? []).map((tp) => (
            <TemplateCard key={tp.name} template={tp} href={`/templates/${encodeURIComponent(tp.name)}`} />
          ))}
        </div>
      )}
    </div>
  )
}
