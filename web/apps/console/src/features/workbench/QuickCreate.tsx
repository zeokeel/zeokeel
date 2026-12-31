import { ArrowRightOutlined } from '@ant-design/icons'
import type { TemplateItem } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { cssVar, px, ring, tokens } from '@zeokeel/ui'
import { Button, Input } from 'antd'
import { useId, useState } from 'react'
import { Link, useNavigate } from 'react-router'
import './home.css'

const EXAMPLES = ['workbench.example1', 'workbench.example2', 'workbench.example3'] as const

/** 新建向导的地址（第 14.6 节）：描述 → 第 ② 步；模板 → ?template=；分步 → ?mode=steps。 */
export const newAppHref = {
  describe: (text: string) => `/new?description=${encodeURIComponent(text)}`,
  template: (name: string) => `/new?template=${encodeURIComponent(name)}`,
  steps: '/new?mode=steps',
}

const small = { margin: 0, fontSize: tokens.font.size.xs, color: cssVar('color.textSecondary') } as const

/**
 * 热门模板芯片 + "浏览模板库"、"从空白分步搭建"。芯片只有文字（ADR-441）：模板图标有字块、线条图标、Logo 三种来源，
 * 尺寸与风格无法统一，一律不显示。
 */
function TemplateLinks({ templates, ai }: { templates: readonly TemplateItem[]; ai: boolean }) {
  const { t } = useTranslation()
  return (
    <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2], flexWrap: 'wrap' }}>
      {templates.length > 0 && <span style={{ color: cssVar('color.textTertiary') }}>{t('workbench.orTemplate')}</span>}
      {templates.slice(0, 6).map((tp) => (
        <Link key={tp.name} to={newAppHref.template(tp.name)} className="zk-chip">
          {tp.title}
        </Link>
      ))}
      <span style={{ flex: 1 }} />
      <Link to="/templates" className="zk-tap zk-home-link">
        {t('workbench.browseTemplates')}
      </Link>
      {!ai && (
        <Link to={newAppHref.steps} className="zk-tap zk-home-link">
          {t('workbench.fromBlank')}
        </Link>
      )}
    </div>
  )
}

/** 配置 AI 时：许愿式大输入框（最少 5 行）+ 示例 + "开始构建"（第 21.3.3.1 节）。 */
function Describe({ autoFocus }: { autoFocus?: boolean | undefined }) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const [text, setText] = useState('')
  const helperId = useId()
  const whyId = useId()
  const ready = !!text.trim()
  const start = () => ready && navigate(newAppHref.describe(text.trim()))
  return (
    <div
      data-zk="build-composer"
      className="zk-composer zk-home-build"
      style={{
        background: cssVar('color.bgContainer'),
        borderRadius: tokens.radius.card,
        boxShadow: ring(cssVar('color.border')),
        padding: tokens.space[4],
      }}
    >
      <Input.TextArea
        value={text}
        onChange={(e) => setText(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) start()
        }}
        aria-label={t('workbench.describeLabel')}
        aria-describedby={helperId}
        placeholder={t('workbench.describe')}
        rows={5}
        autoSize={{ minRows: 5, maxRows: 12 }}
        autoFocus={autoFocus}
        variant="borderless"
        style={{ fontSize: tokens.font.size.md, lineHeight: px(tokens.font.lineHeight.md), padding: 0 }}
      />
      {/* 许愿式描述（ADR-047）：说明 AI 会把哪些部分搭好，用户只需逐项确认 */}
      <p id={helperId} style={{ ...small, marginTop: tokens.space[2] }}>
        {t('workbench.describeHelper')}
      </p>
      <div
        className="zk-composer-foot"
        style={{
          display: 'flex',
          alignItems: 'flex-end',
          gap: tokens.space[3],
          marginTop: tokens.space[3],
          flexWrap: 'wrap',
        }}
      >
        <div style={{ flex: 1, minWidth: 0, display: 'flex', gap: tokens.space[2], flexWrap: 'wrap' }}>
          <span style={{ ...small, color: cssVar('color.textTertiary'), width: '100%' }}>
            {t('workbench.examples')}
          </span>
          {EXAMPLES.map((k) => (
            <button
              key={k}
              type="button"
              className="zk-chip"
              title={t(k)}
              onClick={() => setText(t(k))}
              style={{ maxWidth: 260 }}
            >
              <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', minWidth: 0 }}>
                {t(k)}
              </span>
            </button>
          ))}
        </div>
        <div
          className="zk-composer-start"
          style={{ display: 'flex', flexDirection: 'column', alignItems: 'flex-end', gap: tokens.space[1] }}
        >
          <Button
            type="primary"
            size="large"
            disabled={!ready}
            onClick={start}
            icon={<ArrowRightOutlined />}
            iconPlacement="end"
            {...(ready ? {} : { 'aria-describedby': whyId })}
          >
            {t('workbench.start')}
          </Button>
          {/* 不可用时说明原因，而不是只把按钮置灰 */}
          {!ready && (
            <span id={whyId} data-zk="start-why" style={small}>
              {t('workbench.startDisabledHint')}
            </span>
          )}
        </div>
      </div>
    </div>
  )
}

/** "构建应用" 模式（有 platform.app.create 时）：AI 已配置为大输入框，未配置为模板芯片 + 去配置 AI 的说明。 */
export function QuickCreate({
  ai,
  templates,
  configureHref,
  autoFocus,
}: {
  ai: boolean
  templates: readonly TemplateItem[]
  loading?: boolean
  /** 未配置 AI 时给平台管理员的 "去配置 AI 模型" 入口（AI 模型设置页）。 */
  configureHref?: string | undefined
  autoFocus?: boolean | undefined
}) {
  const { t } = useTranslation()
  return (
    <section
      aria-label={t('workbench.describeLabel')}
      style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}
    >
      {ai ? (
        <Describe autoFocus={autoFocus} />
      ) : (
        <p style={{ ...small, fontSize: tokens.font.size.base }}>
          {t('workbench.noAiHint')}
          {configureHref && (
            <>
              {' '}
              <Link to={configureHref} data-action="configure-ai">
                {t('workbench.configureAi')}
              </Link>
            </>
          )}
        </p>
      )}
      <TemplateLinks templates={templates} ai={ai} />
    </section>
  )
}
