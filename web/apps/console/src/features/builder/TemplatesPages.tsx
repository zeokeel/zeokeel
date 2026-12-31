// 模板库与模板详情（第 12.11.4、14.8 节）。

import { useQuery } from '@tanstack/react-query'
import { type TemplateDetail, templateCategoryOrder } from '@zeokeel/api-client'
import { listResources, RelationGraphView } from '@zeokeel/designer'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import {
  AppIcon,
  cssVar,
  EmptyState,
  ErrorState,
  hairline,
  LinkButton,
  PageHeader,
  Section,
  TemplateCard,
  tokens,
} from '@zeokeel/ui'
import { Input, Menu, Segmented, Select, Skeleton, Tag, Typography } from 'antd'
import { useMemo, useState } from 'react'
import { Link, useParams, useSearchParams } from 'react-router'
import { useAiConfigured, useConsoleContext, useTemplates } from '../../shell/useConsole.ts'
import './templates.css'
import { filterTemplates, shownShots, templateIndustries } from './logic.ts'

const enc = encodeURIComponent

/** /templates：左侧分类，顶部搜索与 "行业" 筛选，主区模板卡片网格。 */
export function TemplatesPage() {
  const { t } = useTranslation()
  const templates = useTemplates()
  const ctx = useConsoleContext()
  // AI 可用时默认用一句话创建；未配置 AI 时才回退到手工分步构建（第 14.7 节兜底，ADR-555）
  const ai = useAiConfigured(ctx.apps, true)
  const createHref = ai.data === false ? '/new?mode=steps' : '/new'
  const createLabel = ai.data === false ? t('workbench.fromBlank') : t('workbench.aiCreate')
  const [params, setParams] = useSearchParams()
  const category = params.get('category') ?? undefined
  const [q, setQ] = useState('')
  const [industry, setIndustry] = useState<string>()
  const all = templates.data ?? []
  const items = filterTemplates(all, { category, q, industry })
  const cats = [
    ...templateCategoryOrder,
    ...new Set(all.map((x) => x.category).filter((c) => !(templateCategoryOrder as readonly string[]).includes(c))),
  ]
  const count = (c?: string) => all.filter((x) => !c || x.category === c).length
  return (
    <div className="zk-container-wide" data-page="templates">
      <PageHeader
        title={t('shell.templates')}
        description={t('builder.templates.hint')}
        actions={<LinkButton to={createHref}>{createLabel}</LinkButton>}
      />
      <div className="zk-templates-layout">
        <nav className="zk-templates-nav">
          <Menu
            aria-label={t('builder.templates.categories')}
            mode="inline"
            style={{ borderInlineEnd: 0, background: 'transparent' }}
            selectedKeys={[category ?? '']}
            onClick={(e) => setParams(e.key ? { category: e.key } : {})}
            items={[
              { key: '', label: `${t('builder.templates.all')}（${count()}）` },
              ...cats.map((c) => ({
                key: c,
                label: `${t(`zk.template.category.${c}`, { defaultValue: c })}（${count(c)}）`,
              })),
            ]}
          />
        </nav>
        <div className="zk-templates-content">
          <div className="zk-templates-filters">
            <div className="zk-templates-search">
              <Input.Search
                allowClear
                aria-label={t('builder.templates.search')}
                placeholder={t('builder.templates.search')}
                style={{ width: '100%' }}
                value={q}
                onChange={(e) => setQ(e.target.value)}
              />
            </div>
            <div className="zk-templates-industry">
              <Select
                allowClear
                aria-label={t('builder.templates.industry')}
                placeholder={t('builder.templates.industry')}
                style={{ width: '100%' }}
                value={industry}
                onChange={setIndustry}
                options={templateIndustries(all).map((i) => ({ value: i, label: i }))}
              />
            </div>
          </div>
          {templates.isPending ? (
            <Skeleton active />
          ) : items.length === 0 ? (
            <EmptyState
              illustration="search"
              title={all.length === 0 ? t('builder.templates.none') : t('builder.templates.noMatch')}
              action={
                <LinkButton to={createHref} type="primary">
                  {createLabel}
                </LinkButton>
              }
            />
          ) : (
            <div className="zk-grid zk-grid-templates zk-templates-grid">
              {items.map((tp) => (
                <TemplateCard key={tp.name} template={tp} href={`/templates/${enc(tp.name)}`} />
              ))}
            </div>
          )}
        </div>
      </div>
    </div>
  )
}

function Named({ title, items }: { title: string; items: Array<{ name: string; title: string; extra?: string }> }) {
  if (items.length === 0) return null
  return (
    <div>
      <Typography.Text strong>
        {title}（{items.length}）
      </Typography.Text>
      <div style={{ display: 'flex', flexWrap: 'wrap', gap: tokens.space[2], marginTop: tokens.space[2] }}>
        {items.map((x) => (
          <Tag key={x.name} title={x.extra}>
            {x.title || x.name}
          </Tag>
        ))}
      </div>
    </div>
  )
}

/** /templates/:name：模板详情（说明、包含什么、对象关系图预览、"使用此模板"）。 */
export function TemplateDetailPage() {
  const { t } = useTranslation()
  const { name = '' } = useParams()
  const client = useApiClient()
  const q = useQuery({
    queryKey: ['platform.template.get', name],
    queryFn: () => client.call<TemplateDetail>('platform.template.get', { name }),
  })
  const resources = useMemo(() => listResources(q.data?.sources ?? ''), [q.data?.sources])
  // 截图轮播：加载失败的截图不显示，全部失败时不占位（第 14.8.1 节）
  const [failed, setFailed] = useState<ReadonlySet<string>>(new Set())
  const [active, setActive] = useState(0)
  if (q.error) return <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  if (!q.data) return <Skeleton active />
  const tp = q.data
  const d = tp.scopeDetail
  const shots = shownShots(tp.screenshots, failed)
  const shot = shots[Math.min(active, shots.length - 1)]
  return (
    <div className="zk-container" data-page="template-detail">
      <PageHeader
        breadcrumb={[
          { key: 'templates', title: <Link to="/templates">{t('shell.templates')}</Link> },
          { key: 'this', title: tp.title },
        ]}
        icon={<AppIcon name={tp.title} icon={tp.icon ?? null} color={tp.color ?? null} size={40} />}
        title={tp.title}
        description={tp.summary}
        tags={<Tag>{t(`zk.template.category.${tp.category}`, { defaultValue: tp.category })}</Tag>}
        actions={
          <LinkButton to={`/new?template=${enc(tp.name)}`} type="primary" size="large" data-action="use-template">
            {t('builder.templates.use')}
          </LinkButton>
        }
      />
      <div style={{ display: 'grid', gap: tokens.layout.cardGap }}>
        {shot && (
          <div data-zk="template-shots" style={{ display: 'grid', gap: tokens.space[3], justifyItems: 'center' }}>
            <img
              key={shot.file}
              src={`/template-shots/${enc(tp.name)}/${enc(shot.file)}`}
              onError={() => setFailed((f) => new Set([...f, shot.file]))}
              alt={shot.caption ?? tp.title}
              style={{
                width: '100%',
                aspectRatio: '16 / 10',
                objectFit: 'cover',
                borderRadius: tokens.radius.card,
                border: hairline(cssVar('color.split')),
              }}
            />
            {shots.length > 1 && (
              <Segmented
                value={shot.file}
                onChange={(v) => setActive(shots.findIndex((s) => s.file === v))}
                options={shots.map((s) => ({ value: s.file, label: s.caption ?? s.file }))}
              />
            )}
          </div>
        )}
        {tp.description && (
          <Section title={t('builder.templates.description')}>
            <Typography.Paragraph style={{ whiteSpace: 'pre-wrap', margin: 0 }}>{tp.description}</Typography.Paragraph>
          </Section>
        )}
        <Section title={t('builder.templates.includes')}>
          <div style={{ display: 'grid', gap: tokens.space[4] }}>
            <Named
              title={t('builder.templates.objects')}
              items={d.objects.map((o) => ({ ...o, extra: t('builder.templates.fields', { count: o.fields }) }))}
            />
            <Named title={t('builder.templates.roles')} items={d.roles.map((r) => ({ ...r, extra: r.summary }))} />
            <Named title={t('builder.templates.approvals')} items={d.approvals} />
            <Named title={t('builder.templates.workflows')} items={d.workflows} />
            <Named title={t('builder.templates.forms')} items={d.forms} />
            <Named title={t('builder.templates.views')} items={d.views} />
            {tp.hasSamples && <Typography.Text type="secondary">{t('builder.templates.hasSamples')}</Typography.Text>}
          </div>
        </Section>
        {resources.some((r) => r.kind === 'Object') && (
          <Section title={t('builder.preview.relations')}>
            <RelationGraphView resources={resources} />
          </Section>
        )}
      </div>
    </div>
  )
}
