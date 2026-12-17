import { ExperimentOutlined, UpOutlined } from '@ant-design/icons'
import { useTranslation } from '@zeokeel/i18n'
import { Button } from 'antd'
import { type ReactNode, useState } from 'react'
import { cssVar, hairline, px, ring, tint, tokens } from '../theme/index.ts'

export interface EnvBadgeProps {
  /** 自定义文字（默认 "测试版"）。 */
  label?: ReactNode
  size?: 'default' | 'small'
}

/** 测试版徽标（colorEnvTest，只用于测试版标识，第 12.10.1 节）。 */
export function EnvBadge({ label, size = 'default' }: EnvBadgeProps) {
  const { t } = useTranslation()
  const f = tokens.font
  const small = size === 'small'
  return (
    <span
      data-zk="env-badge"
      style={{
        display: 'inline-flex',
        alignItems: 'center',
        gap: tokens.space[1],
        height: small ? 20 : 22,
        paddingInline: small ? 6 : tokens.space[2],
        borderRadius: tokens.radius.tag,
        background: cssVar('color.envTestBg'),
        color: cssVar('color.envTestText'),
        boxShadow: ring(tint(cssVar('color.envTest'), 45)),
        fontSize: f.size.xs,
        lineHeight: px(f.lineHeight.xs),
        fontWeight: f.weight.medium,
        whiteSpace: 'nowrap',
        verticalAlign: 'middle',
      }}
    >
      <ExperimentOutlined aria-hidden="true" />
      {label ?? t('zk.env.test')}
    </span>
  )
}

/** 测试版色带：站点顶部 4px colorEnvTest。 */
export function EnvBand() {
  return (
    <div
      data-zk="env-band"
      aria-hidden="true"
      style={{ height: tokens.layout.envBandHeight, background: cssVar('color.envTest'), flex: 'none' }}
    />
  )
}

export interface EnvBannerProps {
  /** 应用名（用于提示文字）。 */
  appName: string
  /** 提示条中的操作（角色视角切换、生成示例数据、回到构建工作室；仅应用管理员可见，由调用方决定）。 */
  actions?: ReactNode
  /** 初始是否折叠。 */
  defaultCollapsed?: boolean
  /** 折叠状态变化（调用方可记入个人偏好）。 */
  onCollapsedChange?: (collapsed: boolean) => void
  /** 是否同时渲染顶部色带（默认 true）。 */
  band?: boolean
}

/** 测试版站点标识：顶部 4px 色带 + 可折叠提示条（第 12.12.3 节）。 */
export function EnvBanner({
  appName,
  actions,
  defaultCollapsed = false,
  onCollapsedChange,
  band = true,
}: EnvBannerProps) {
  const { t } = useTranslation()
  const [collapsed, setCollapsed] = useState(defaultCollapsed)
  const toggle = (v: boolean) => {
    setCollapsed(v)
    onCollapsedChange?.(v)
  }
  return (
    <div data-zk="env-banner">
      {band && <EnvBand />}
      {collapsed ? null : (
        <div
          role="note"
          style={{
            display: 'flex',
            alignItems: 'center',
            gap: tokens.space[3],
            flexWrap: 'wrap',
            paddingBlock: tokens.space[2],
            paddingInline: tokens.layout.pagePadding,
            background: cssVar('color.envTestBg'),
            color: cssVar('color.envTestText'),
            borderBottom: hairline(tint(cssVar('color.envTest'), 30)),
            fontSize: tokens.font.size.base,
          }}
        >
          <EnvBadge size="small" />
          <span style={{ flexGrow: 1, flexShrink: 1, flexBasis: 360, minWidth: 0 }}>
            {t('zk.env.bannerText', { name: appName })}
          </span>
          {actions && (
            <span style={{ display: 'flex', gap: tokens.space[2], alignItems: 'center', flexWrap: 'wrap' }}>
              {actions}
            </span>
          )}
          <Button
            type="text"
            size="small"
            aria-label={t('zk.env.collapse')}
            title={t('zk.env.collapse')}
            icon={<UpOutlined />}
            onClick={() => toggle(true)}
            style={{ color: cssVar('color.envTestText') }}
          />
        </div>
      )}
      {collapsed && (
        <button
          type="button"
          onClick={() => toggle(false)}
          aria-label={t('zk.env.expand')}
          title={t('zk.env.expand')}
          className="zk-env-expand"
        >
          <EnvBadge size="small" />
        </button>
      )}
    </div>
  )
}
