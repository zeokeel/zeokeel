import { RobotOutlined } from '@ant-design/icons'
import { AssistantPanel } from '@zeokeel/assistant'
import { useTranslation } from '@zeokeel/i18n'
import { cssVar, hairline, tokens, useMediaQuery } from '@zeokeel/ui'
import { Button, Drawer, FloatButton } from 'antd'
import { type ReactNode, useEffect, useState } from 'react'
import { useStore } from 'zustand'
import { useCapabilities } from '../useNav.ts'
import { useAssistantPanel } from './useAssistantPanel.tsx'

export interface AssistantDrawerProps {
  open: boolean
  onClose: () => void
  children: ReactNode
  /** 抽屉标题（默认 "AI 构建助手"；应用站点的数据问答为 "问数据"）。 */
  title?: string
}

/** 停靠时 <html> 上的标记：内容区让出抽屉宽度（componentCss 的 [data-zk-assistant="docked"]）。 */
const DOCK_ATTR = 'zkAssistant'

/**
 * 侧边对话面板的外壳（右侧抽屉，位于顶栏之下）。
 * 宽屏（≥ 1440px，让出面板宽度后内容区仍有约 700px）：非模态停靠，内容区让出抽屉宽度，页面上的按钮（如 "发布"）不被遮挡，可以边看边改；
 * 较窄时没有空间并排，按模态抽屉显示（带遮罩、焦点留在抽屉内）。
 */
export function AssistantDrawer({ open, onClose, children, title }: AssistantDrawerProps) {
  const { t } = useTranslation()
  const wide = useMediaQuery(`(min-width: ${tokens.breakpoint.assistantDock}px)`)
  const docked = open && wide
  useEffect(() => {
    if (!docked) return
    const root = document.documentElement
    root.dataset[DOCK_ATTR] = 'docked'
    return () => {
      delete root.dataset[DOCK_ATTR]
    }
  }, [docked])
  return (
    <Drawer
      open={open}
      onClose={onClose}
      title={title ?? t('assistant.title')}
      placement="right"
      size={tokens.layout.assistantPanelWidth}
      mask={!wide}
      rootStyle={{ top: tokens.layout.headerHeight }}
      rootClassName="zk-assistant-drawer"
      styles={{
        body: { display: 'flex', flexDirection: 'column', paddingTop: tokens.space[3] },
        wrapper: wide ? { boxShadow: 'none', borderInlineStart: hairline(cssVar('color.split')) } : {},
      }}
    >
      {children}
    </Drawer>
  )
}

const EXAMPLES = ['field', 'approval', 'status', 'report'] as const

/** 空对话时的示例提问：点击填入输入框（可以再改），不直接发送。 */
export function AssistantExamples({ onPick }: { onPick: (text: string) => void }) {
  const { t } = useTranslation()
  return (
    <section
      aria-labelledby="assistant-examples-title"
      data-zk="assistant-examples"
      style={{ marginBottom: tokens.space[3] }}
    >
      <div
        id="assistant-examples-title"
        style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textTertiary'), marginBottom: tokens.space[2] }}
      >
        {t('assistantLauncher.examplesTitle')}
      </div>
      <div style={{ display: 'flex', flexWrap: 'wrap', gap: tokens.space[2] }}>
        {EXAMPLES.map((k) => {
          const text = t(`assistantLauncher.examples.${k}`)
          return (
            <button key={k} type="button" className="zk-chip" onClick={() => onPick(text)}>
              {text}
            </button>
          )
        })}
      </div>
    </section>
  )
}

function Panel({ app }: { app: string }) {
  const b = useAssistantPanel(app)
  const empty = useStore(b.store, (s) => s.status === 'ready' && s.messages.length === 0 && !s.running)
  const pick = (text: string) => {
    b.store.getState().setInputContext(text)
    // 输入框挂载后由面板填入文字；随后把焦点交给输入框，用户可以直接修改或按回车发送
    requestAnimationFrame(() => document.querySelector<HTMLElement>('.zk-assistant-drawer textarea')?.focus())
  }
  return (
    <>
      {empty && <AssistantExamples onPick={pick} />}
      <div style={{ flex: 1, minHeight: 0 }}>
        <AssistantPanel store={b.store} actions={b.actions} settingsHref={b.settingsHref} onError={b.onError} />
      </div>
    </>
  )
}

export interface AssistantLauncherProps {
  app: string
  /**
   * float：右下角悬浮按钮（应用框架）；header：页面操作栏中的普通按钮（构建工作室），
   * 不悬浮在内容上，不会遮挡页面底部右侧的按钮。
   */
  placement?: 'float' | 'header'
}

/**
 * 应用框架内的助手入口：打开侧边对话面板。只在 <app>.assistant.chat 可调用时显示
 * （assistant.enabled = false 时能力不生成，第 14.2 节）。
 */
export function AssistantLauncher({ app, placement = 'float' }: AssistantLauncherProps) {
  const { t } = useTranslation()
  const caps = useCapabilities(app)
  const [open, setOpen] = useState(false)
  if (!caps?.has(`${app}.assistant.chat`)) return null
  return (
    <>
      {placement === 'header' ? (
        <Button
          icon={<RobotOutlined />}
          onClick={() => setOpen((v) => !v)}
          aria-expanded={open}
          data-action="open-assistant"
        >
          {t('assistant.open')}
        </Button>
      ) : (
        !open && (
          <FloatButton
            type="primary"
            icon={<RobotOutlined />}
            tooltip={t('assistant.open')}
            aria-label={t('assistant.open')}
            onClick={() => setOpen(true)}
          />
        )
      )}
      <AssistantDrawer open={open} onClose={() => setOpen(false)}>
        {open && <Panel app={app} />}
      </AssistantDrawer>
    </>
  )
}
