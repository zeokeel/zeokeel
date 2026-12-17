import { useTranslation } from '@zeokeel/i18n'
import { useState } from 'react'
import { cssVar, px, tokens } from '../theme/index.ts'
import { AppIcon } from './AppIcon.tsx'
import { spaClick, useZkNavigate } from './nav.tsx'
import { TemplateCover } from './TemplateCover.tsx'

export interface TemplateCardTemplate {
  name: string
  title: string
  summary?: string
  category: string
  icon?: string
  color?: string
  screenshots?: ReadonlyArray<{ file: string; caption?: string }>
  scope?: {
    objects?: number
    roles?: number
    approvals?: number
    workflows?: number
    views?: number
    dashboards?: number
  }
}

export interface TemplateCardProps {
  template: TemplateCardTemplate
  /** 点击卡片前往的地址（模板详情）。 */
  href?: string
  /** 截图所在目录（默认 /template-shots）；截图文件缺失时显示分类插图。 */
  screenshotBase?: string
}

/** 模板卡片：16:10 截图位、标题、一句话摘要、范围计数、分类标签（第 12.10.4 节）。 */
export function TemplateCard({ template: tp, href, screenshotBase = '/template-shots' }: TemplateCardProps) {
  const { t } = useTranslation()
  const navigate = useZkNavigate()
  const shot = tp.screenshots?.[0]
  const [shotFailed, setShotFailed] = useState(false)
  const f = tokens.font
  const counts = (['objects', 'roles', 'approvals', 'dashboards'] as const)
    .map((k) => ({ k, n: tp.scope?.[k] ?? 0 }))
    .filter((x) => x.n > 0)
  const inner = (
    <>
      <div
        style={{
          aspectRatio: '16 / 10',
          borderRadius: tokens.radius.control,
          overflow: 'hidden',
          background: cssVar('color.bgLayout'),
        }}
      >
        {shot && !shotFailed ? (
          <img
            src={`${screenshotBase}/${encodeURIComponent(tp.name)}/${encodeURIComponent(shot.file)}`}
            alt={shot.caption ?? tp.title}
            loading="lazy"
            onError={() => setShotFailed(true)}
            style={{ width: '100%', height: '100%', objectFit: 'cover', display: 'block' }}
          />
        ) : (
          <TemplateCover category={tp.category} color={tp.color} />
        )}
      </div>
      <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2], marginTop: tokens.space[4] }}>
        <AppIcon name={tp.title} icon={tp.icon} color={tp.color} size={24} />
        <span
          style={{
            fontSize: f.size.md,
            lineHeight: px(f.lineHeight.md),
            fontWeight: f.weight.semibold,
            color: cssVar('color.text'),
            flex: 1,
            minWidth: 0,
            overflow: 'hidden',
            textOverflow: 'ellipsis',
            whiteSpace: 'nowrap',
          }}
        >
          {tp.title}
        </span>
        <span style={{ fontSize: f.size.xs, color: cssVar('color.textTertiary'), whiteSpace: 'nowrap' }}>
          {t(`zk.template.category.${tp.category}`, { defaultValue: tp.category })}
        </span>
      </div>
      {tp.summary && (
        <p
          style={{
            margin: 0,
            marginTop: tokens.space[2],
            color: cssVar('color.textSecondary'),
            display: '-webkit-box',
            WebkitLineClamp: 2,
            WebkitBoxOrient: 'vertical',
            overflow: 'hidden',
            minHeight: f.lineHeight.base * 2,
          }}
        >
          {tp.summary}
        </p>
      )}
      {counts.length > 0 && (
        <div
          className="zk-tabular"
          style={{
            display: 'flex',
            flexWrap: 'wrap',
            columnGap: tokens.space[3],
            rowGap: tokens.space[1],
            marginTop: tokens.space[3],
            fontSize: f.size.xs,
            color: cssVar('color.textTertiary'),
          }}
        >
          {counts.map(({ k, n }) => (
            <span key={k}>{t(`zk.template.${k}`, { count: n })}</span>
          ))}
        </div>
      )}
    </>
  )
  return href ? (
    <a
      href={href}
      onClick={spaClick(navigate, href)}
      className="zk-card zk-card-interactive zk-card-link"
      data-zk="template-card"
      aria-label={tp.title}
    >
      {inner}
    </a>
  ) : (
    <article className="zk-card" data-zk="template-card" aria-label={tp.title}>
      {inner}
    </article>
  )
}
