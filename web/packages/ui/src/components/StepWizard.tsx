import { useTranslation } from '@zeokeel/i18n'
import { Button, Steps } from 'antd'
import type { ReactNode } from 'react'
import { cssVar, hairline, px, tokens } from '../theme/index.ts'
import { useMediaQuery } from './useMedia.ts'

export interface WizardStep {
  key: string
  title: ReactNode
  description?: ReactNode
}

export interface StepWizardProps {
  steps: readonly WizardStep[]
  /** 当前步骤（0 起）。 */
  current: number
  /** 点击已完成的步骤回看；省略时步骤条不可点击。 */
  onStepClick?: (index: number) => void
  /** 本步标题（24/32）；省略时用步骤名。 */
  heading?: ReactNode
  /** 本步说明。 */
  subheading?: ReactNode
  children: ReactNode
  /** 主操作 "下一步"（大号，主色）。省略时不显示。 */
  onNext?: () => void
  nextLabel?: ReactNode
  nextDisabled?: boolean
  nextLoading?: boolean
  /** 次要操作 "上一步"；省略时不显示。 */
  onPrev?: () => void
  prevLabel?: ReactNode
  /** 页脚左侧的附加操作（如 "跳过"）。 */
  footerExtra?: ReactNode
  /** 步骤条右侧的附加操作（如 "稍后继续"、"放弃此应用"）。 */
  toolbar?: ReactNode
}

/** 分步向导：横向步骤条（≥ 1024）/ 纵向（窄屏）；每步一个主操作 "下一步"，"上一步" 为次要按钮（第 12.10.4 节）。 */
export function StepWizard(p: StepWizardProps) {
  const { t } = useTranslation()
  const wide = useMediaQuery(`(min-width: ${tokens.breakpoint.wizard}px)`)
  const f = tokens.font
  const steps = (
    <Steps
      size="small"
      current={p.current}
      orientation={wide ? 'horizontal' : 'vertical'}
      onChange={p.onStepClick ? (i) => i < p.current && p.onStepClick?.(i) : undefined}
      items={p.steps.map((s, i) => ({
        key: s.key,
        title: s.title,
        description: wide ? undefined : s.description,
        disabled: !p.onStepClick || i > p.current,
      }))}
    />
  )
  const step = p.steps[p.current]
  return (
    <section data-zk="wizard" aria-label={t('zk.wizard.stepOf', { current: p.current + 1, total: p.steps.length })}>
      <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[6], marginBottom: tokens.space[8] }}>
        <div style={{ flex: 1, minWidth: 0 }}>{steps}</div>
        {p.toolbar && <div style={{ display: 'flex', gap: tokens.space[2], flex: 'none' }}>{p.toolbar}</div>}
      </div>
      <div
        style={{
          background: cssVar('color.bgContainer'),
          border: hairline(),
          borderRadius: tokens.radius.panel,
          padding: wide ? tokens.space[10] : tokens.space[6],
        }}
      >
        <div style={{ marginBottom: tokens.space[6] }}>
          <div style={{ fontSize: f.size.xs, color: cssVar('color.textTertiary'), marginBottom: tokens.space[1] }}>
            {t('zk.wizard.stepOf', { current: p.current + 1, total: p.steps.length })}
          </div>
          <h2
            style={{
              margin: 0,
              fontSize: f.size.xl,
              lineHeight: px(f.lineHeight.xl),
              fontWeight: f.weight.semibold,
              color: cssVar('color.text'),
            }}
          >
            {p.heading ?? step?.title}
          </h2>
          {(p.subheading ?? step?.description) && (
            <p style={{ margin: 0, marginTop: tokens.space[2], color: cssVar('color.textSecondary') }}>
              {p.subheading ?? step?.description}
            </p>
          )}
        </div>
        {p.children}
        {(p.onNext || p.onPrev || p.footerExtra) && (
          <div
            style={{
              display: 'flex',
              alignItems: 'center',
              gap: tokens.space[2],
              marginTop: tokens.space[8],
              paddingTop: tokens.space[6],
              borderTop: hairline(cssVar('color.split')),
            }}
          >
            <div style={{ flex: 1 }}>{p.footerExtra}</div>
            {p.onPrev && (
              <Button size="large" onClick={p.onPrev}>
                {p.prevLabel ?? t('zk.wizard.prev')}
              </Button>
            )}
            {p.onNext && (
              <Button size="large" type="primary" onClick={p.onNext} disabled={p.nextDisabled} loading={p.nextLoading}>
                {p.nextLabel ?? t('zk.wizard.next')}
              </Button>
            )}
          </div>
        )}
      </div>
    </section>
  )
}
