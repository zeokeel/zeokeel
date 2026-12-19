import { useTranslation } from '@zeokeel/i18n'
import { Button } from 'antd'
import type { ReactNode } from 'react'
import { cssVar, px, tokens } from '../theme/index.ts'
import { AppIcon } from './AppIcon.tsx'
import { type AppStage, appStage } from './appStage.ts'
import { spaClick, useZkNavigate } from './nav.tsx'
import { StatusTag } from './StatusTag.tsx'

export interface AppCardApp {
  key: string
  name: string
  status: string
  description?: string | null
  launchedAt?: string | null
  hasDraft?: boolean
  myAccess?: { prod?: boolean; test?: boolean; admin?: boolean }
  branding?: { title?: string; icon?: string | null; logo?: string | null; primaryColor?: string | null }
}

export interface AppCardProps {
  app: AppCardApp
  /** "打开" 的地址（应用站点）；省略、创建中或已停用时不显示。 */
  openHref?: string
  /** "构建" 的地址（构建工作室，负责人 / 开发者）；省略时不显示（终端用户）。 */
  buildHref?: string
  /** "应用设置" 的地址（只有业务管理员时，第 12.11.2 节）；省略时不显示。 */
  settingsHref?: string
  /** 覆盖自动推导的阶段。 */
  stage?: AppStage
  /** 卡片右上角的附加内容（如更多菜单）。 */
  extra?: ReactNode
}

const STAGE_COLOR = {
  provisioning: 'default',
  building: 'blue',
  pending: 'orange',
  live: 'green',
  disabled: 'default',
} as const

/** 应用卡片：图标块、名称、一行描述、阶段，以及 "打开" / "构建"（或 "应用设置"）入口（第 12.10.4、12.11.2 节）。 */
export function AppCard({ app, openHref, buildHref, settingsHref, stage, extra }: AppCardProps) {
  const { t } = useTranslation()
  const navigate = useZkNavigate()
  const s = stage ?? appStage(app)
  const f = tokens.font
  // 显示名：品牌标题优先（与最近访问、站点页头一致）
  const name = app.name
  // "构建" 与 "打开" 同一种样式（对称），不再一个文字按钮一个描边按钮
  const btn = (kind: 'open' | 'build' | 'settings', href: string) => (
    <Button
      key={kind}
      size="small"
      href={href}
      onClick={spaClick(navigate, href)}
      aria-label={`${t(`zk.app.${kind}`)} ${name}`}
    >
      {t(`zk.app.${kind}`)}
    </Button>
  )
  return (
    <article
      className="zk-card zk-card-interactive"
      data-zk="app-card"
      data-stage={s}
      aria-label={name}
      style={{ display: 'flex', flexDirection: 'column' }}
    >
      <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[3] }}>
        <AppIcon
          name={name}
          icon={app.branding?.icon}
          logo={app.branding?.logo}
          color={app.branding?.primaryColor}
          size={40}
        />
        <div style={{ minWidth: 0, flex: 1 }}>
          {/* 应用标识不常驻显示（对业务用户是噪音），悬停名称时显示 */}
          <div
            title={`${name}（${app.key}）`}
            style={{
              fontSize: f.size.md,
              lineHeight: px(f.lineHeight.md),
              fontWeight: f.weight.semibold,
              color: cssVar('color.text'),
              overflow: 'hidden',
              textOverflow: 'ellipsis',
              whiteSpace: 'nowrap',
            }}
          >
            {name}
          </div>
        </div>
        {extra}
      </div>
      {app.description && (
        <p
          data-zk="app-card-desc"
          title={app.description}
          style={{
            margin: 0,
            marginTop: tokens.space[3],
            color: cssVar('color.textSecondary'),
            overflow: 'hidden',
            textOverflow: 'ellipsis',
            whiteSpace: 'nowrap',
          }}
        >
          {app.description}
        </p>
      )}
      <div
        style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: tokens.space[2],
          marginTop: 'auto',
          paddingTop: tokens.space[4],
        }}
      >
        <StatusTag value={s} color={STAGE_COLOR[s]} label={t(`zk.app.${s}`)} dot />
        <span style={{ display: 'flex', gap: tokens.space[1] }}>
          {buildHref && btn('build', buildHref)}
          {!buildHref && settingsHref && btn('settings', settingsHref)}
          {openHref && s !== 'provisioning' && s !== 'disabled' && btn('open', openHref)}
        </span>
      </div>
    </article>
  )
}
