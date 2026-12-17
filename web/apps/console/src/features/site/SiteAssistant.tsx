import { MessageOutlined } from '@ant-design/icons'
import { useTranslation } from '@zeokeel/i18n'
import { tokens, useMediaQuery } from '@zeokeel/ui'
import { Button } from 'antd'
import { lazy, Suspense, useEffect, useState } from 'react'
import { withPageMessages } from '../lazy.tsx'
import { useCapabilities } from '../useNav.ts'
import type { SiteEnv } from './logic.ts'

// 对话面板（assistant-ui 等较重的依赖）在打开时才加载。
const SiteAssistantPanel = lazy(() => withPageMessages(import('./SiteAssistantPanel.tsx')))
const AskAssistantDrawer = lazy(() => withPageMessages(import('../assistant/AskAssistantDrawer.tsx')))

export interface SiteAssistantButtonProps {
  app: string
  env: SiteEnv
  /** 侧栏应用标识行空间有限（260px）：只显示图标，文字进 aria-label（第八轮审计：应用名被挤成 "客…"）。 */
  compact?: boolean
}

/**
 * 应用站点顶栏的助理入口（ADR-207）：
 * - 能用个人助理（platform.assistant.personal.chat）时显示 "问助理"：带当前页面上下文的个人助理抽屉，可读可写（写操作在对话里确认），
 *   取代 "问数据"；快捷键 Ctrl/⌘ + J。
 * - 否则保留 "问数据"（AI 数据问答，第 12.3.5 节、第 14.10 节）：只在正式版站点、且可调用 <app>.assistant.chat 时显示。
 * 测试版站点都不提供（助理与数据问答只面向正式版数据）。
 */
export function SiteAssistantButton({ app, env, compact = false }: SiteAssistantButtonProps) {
  const { t } = useTranslation()
  const caps = useCapabilities(app)
  const global = useCapabilities()
  const wide = useMediaQuery(`(min-width: ${tokens.breakpoint.narrow}px)`) && !compact
  const [open, setOpen] = useState(false)
  const personal = env === 'prod' && (global?.has('platform.assistant.personal.chat') ?? false)
  useEffect(() => {
    if (!personal) return
    const onKey = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && !e.altKey && e.key.toLowerCase() === 'j') {
        e.preventDefault()
        setOpen((v) => !v)
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [personal])
  if (personal) {
    return (
      <>
        <Button
          type="text"
          icon={<MessageOutlined />}
          data-action="ask-assistant"
          aria-expanded={open}
          aria-label={wide ? undefined : t('assistantWorkbench.site.open')}
          title={t('assistantWorkbench.site.hint')}
          onClick={() => setOpen((v) => !v)}
        >
          {wide ? t('assistantWorkbench.site.open') : null}
        </Button>
        {open && (
          <Suspense fallback={null}>
            <AskAssistantDrawer app={app} open={open} onClose={() => setOpen(false)} />
          </Suspense>
        )}
      </>
    )
  }
  if (env !== 'prod' || !caps?.has(`${app}.assistant.chat`)) return null
  return (
    <>
      <Button
        type="text"
        icon={<MessageOutlined />}
        data-action="ask-data"
        aria-expanded={open}
        aria-label={wide ? undefined : t('site.ask.open')}
        title={t('site.ask.hint')}
        onClick={() => setOpen((v) => !v)}
      >
        {wide ? t('site.ask.open') : null}
      </Button>
      {open && (
        <Suspense fallback={null}>
          <SiteAssistantPanel app={app} open={open} onClose={() => setOpen(false)} />
        </Suspense>
      )}
    </>
  )
}
