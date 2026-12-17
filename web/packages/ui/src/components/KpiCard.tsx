import { ArrowDownOutlined, ArrowUpOutlined } from '@ant-design/icons'
import { useTranslation } from '@zeokeel/i18n'
import { Skeleton } from 'antd'
import type { ReactNode } from 'react'
import { cssVar, px, tokens } from '../theme/index.ts'

export interface KpiCardProps {
  title: ReactNode
  value: ReactNode
  /** 数值后的单位或补充（如 "个"、"/ 12"）。 */
  suffix?: ReactNode
  /** 与上期相比的变化（正数为增加）；配合 deltaText 显示。 */
  delta?: number
  deltaText?: ReactNode
  /** 增加是否为好事（默认 true，决定配色）。 */
  higherIsBetter?: boolean
  /** 值下方的补充说明。 */
  hint?: ReactNode
  loading?: boolean
  extra?: ReactNode
}

/** 仪表盘指标卡：标题 14/500，数值 24/600（第 12.10.4 节）。 */
export function KpiCard({
  title,
  value,
  suffix,
  delta,
  deltaText,
  higherIsBetter = true,
  hint,
  loading,
  extra,
}: KpiCardProps) {
  const { t } = useTranslation()
  const f = tokens.font
  const good = delta === undefined || delta === 0 ? undefined : delta > 0 === higherIsBetter
  return (
    <div className="zk-card" data-zk="kpi">
      <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2] }}>
        <span
          style={{ fontSize: f.size.base, fontWeight: f.weight.medium, color: cssVar('color.textSecondary'), flex: 1 }}
        >
          {title}
        </span>
        {extra}
      </div>
      {loading ? (
        <Skeleton active title={false} paragraph={{ rows: 1, width: '50%' }} style={{ marginTop: tokens.space[3] }} />
      ) : (
        <div style={{ display: 'flex', alignItems: 'baseline', gap: tokens.space[1], marginTop: tokens.space[2] }}>
          <span
            className="zk-tabular"
            style={{
              fontSize: f.size.xl,
              lineHeight: px(f.lineHeight.xl),
              fontWeight: f.weight.semibold,
              color: cssVar('color.text'),
            }}
          >
            {value}
          </span>
          {suffix && <span style={{ color: cssVar('color.textTertiary') }}>{suffix}</span>}
        </div>
      )}
      {(delta !== undefined || hint) && !loading && (
        <div style={{ marginTop: tokens.space[1], fontSize: f.size.xs, color: cssVar('color.textTertiary') }}>
          {delta !== undefined && delta !== 0 && (
            <span
              className="zk-tabular"
              style={{ color: good ? cssVar('color.success') : cssVar('color.error'), marginRight: tokens.space[2] }}
              title={t(delta > 0 ? 'zk.kpi.up' : 'zk.kpi.down', { value: String(deltaText ?? Math.abs(delta)) })}
            >
              {delta > 0 ? <ArrowUpOutlined /> : <ArrowDownOutlined />} {deltaText ?? Math.abs(delta)}
            </span>
          )}
          {hint}
        </div>
      )}
    </div>
  )
}

export interface ChartCardProps {
  title: ReactNode
  extra?: ReactNode
  children: ReactNode
  /** 内容区高度（图表需要确定高度）。 */
  height?: number
}

/** 图表部件外框：标题 14/500 + 右侧操作 + 内容区。 */
export function ChartCard({ title, extra, children, height }: ChartCardProps) {
  const f = tokens.font
  return (
    <div className="zk-card" data-zk="chart">
      <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2], marginBottom: tokens.space[3] }}>
        <span
          style={{ fontSize: f.size.base, fontWeight: f.weight.medium, color: cssVar('color.textSecondary'), flex: 1 }}
        >
          {title}
        </span>
        {extra}
      </div>
      <div style={height ? { height } : undefined}>{children}</div>
    </div>
  )
}
