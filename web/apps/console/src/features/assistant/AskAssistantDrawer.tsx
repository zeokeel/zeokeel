import { CloseOutlined, PlusOutlined } from '@ant-design/icons'
import type { AppItemV2 } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useManifest, usePageContext } from '@zeokeel/renderer'
import { cssVar, px, tokens, useMediaQuery } from '@zeokeel/ui'
import { Button, Drawer, Space } from 'antd'
import { useState } from 'react'
import { Link, useLocation } from 'react-router'
import { useApps } from '../../shared/apps.ts'
import { Composer } from './Composer.tsx'
import { MessageActionsHost } from './MessageActions.tsx'
import { StreamBanner, useWorkspaceAvailable } from './PersonalAssistantPage.tsx'
import { JumpToBottom, useChatScroll } from './StreamParts.tsx'
import { ThinkingRow, ThreadEntries } from './ThreadView.tsx'
import { useAssistantThread } from './useAssistantThread.ts'
import { useStopGeneration } from './useStopGeneration.ts'
import {
  type ContextChip,
  compactContext,
  contextChips,
  contextFromPath,
  excludeContext,
  type PageContext,
  siteExamplesKind,
} from './workbench.ts'

const storageKey = (app: string) => `zk.ask-assistant.${app}`

function readConversation(app: string): string | undefined {
  try {
    return sessionStorage.getItem(storageKey(app)) || undefined
  } catch {
    return undefined
  }
}

function writeConversation(app: string, id: string | undefined) {
  try {
    if (id) sessionStorage.setItem(storageKey(app), id)
    else sessionStorage.removeItem(storageKey(app))
  } catch {
    // 存储不可用：只在本次打开期间保留
  }
}

/** 应用、对象、视图的显示名（经清单本地化；没有时退回键名）。 */
function useContextNames(ctx: PageContext | undefined) {
  const apps = useApps()
  const manifest = useManifest(ctx?.app ?? '')
  const app = ((apps.data ?? []) as AppItemV2[]).find((a) => a.key === ctx?.app)
  const obj = ctx?.object ? manifest.data?.objects?.[ctx.object] : undefined
  const views = (manifest.data as { views?: Record<string, { title?: unknown }> } | undefined)?.views
  const view = ctx?.view ? views?.[ctx.view] : undefined
  return {
    appTitle: app?.name,
    objectTitle: typeof obj?.title === 'string' ? obj.title : undefined,
    viewTitle: typeof view?.title === 'string' ? view.title : undefined,
  }
}

/** 抽屉顶部 "正在看：…"：每段可点 × 不带上（ADR-207）。 */
function ContextBar({
  chips,
  onRemove,
  removedAll,
}: {
  chips: ContextChip[]
  onRemove: (k: ContextChip['key']) => void
  removedAll: boolean
}) {
  const { t } = useTranslation()
  return (
    <div
      data-zk="ask-assistant-context"
      style={{
        display: 'flex',
        flexWrap: 'wrap',
        alignItems: 'center',
        gap: tokens.space[1],
        fontSize: tokens.font.size.xs,
        color: cssVar('color.textSecondary'),
      }}
    >
      <span>{t('assistantWorkbench.context.label')}：</span>
      {removedAll ? (
        <span data-zk="ask-assistant-context-none">{t('assistantWorkbench.context.removed')}</span>
      ) : (
        chips.map((c) => (
          <span
            key={c.key}
            data-zk="ask-assistant-chip"
            data-key={c.key}
            style={{
              display: 'inline-flex',
              alignItems: 'center',
              gap: tokens.space[1],
              padding: `0 ${px(tokens.space[1])}`,
              borderRadius: tokens.radius.control,
              background: cssVar('color.bgLayout'),
              color: cssVar('color.text'),
            }}
          >
            {t(`assistantWorkbench.context.${c.key}`, c.params)}
            <button
              type="button"
              data-action="ask-assistant-chip-remove"
              aria-label={`${t('assistantWorkbench.context.remove')} · ${t(`assistantWorkbench.context.${c.key}`, c.params)}`}
              title={t('assistantWorkbench.context.remove')}
              onClick={() => onRemove(c.key)}
              style={{
                border: 0,
                background: 'transparent',
                padding: 0,
                cursor: 'pointer',
                color: cssVar('color.textTertiary'),
                display: 'inline-flex',
              }}
            >
              <CloseOutlined style={{ fontSize: 10 }} />
            </button>
          </span>
        ))
      )}
    </div>
  )
}

/**
 * 应用站点里的 "问助理"（ADR-207，第 21.3.5 节）：个人助理的抽屉，自动带上当前页面（应用、对象、视图、筛选、
 * 选中行、记录），每段可去掉；对话与工作台同一会话（可在工作台打开），按应用记住本次浏览器会话里的对话。
 */
export function AskAssistantDrawer({ app, open, onClose }: { app: string; open: boolean; onClose: () => void }) {
  const { t } = useTranslation()
  const location = useLocation()
  const wide = useMediaQuery(`(min-width: ${tokens.breakpoint.narrow}px)`)
  const published = usePageContext()
  const fromPath = contextFromPath(location.pathname)
  // 页面发布的上下文优先（含筛选与选中）；只在同一应用时采用
  const ctx: PageContext | undefined =
    published && published.app === app ? published : fromPath && fromPath.app === app ? fromPath : { app }
  const ctxKey = JSON.stringify(ctx)
  const [excluded, setExcluded] = useState<{ key: string; set: Set<ContextChip['key']> }>({
    key: ctxKey,
    set: new Set(),
  })
  const ex = excluded.key === ctxKey ? excluded.set : new Set<ContextChip['key']>()
  const effective = ctx ? excludeContext(ctx, ex) : undefined
  const names = useContextNames(ctx)
  const chips = ctx ? contextChips(ctx, names).filter((c) => !ex.has(c.key)) : []
  const label = effective
    ? contextChips(effective, names)
        .map((c) => t(`assistantWorkbench.context.${c.key}`, c.params))
        .join(' · ')
    : undefined
  const [conversationId, setConversationId] = useState<string | undefined>(() => readConversation(app))
  const canUpload = useWorkspaceAvailable()
  const thread = useAssistantThread(conversationId, {
    onCreated: (id) => {
      setConversationId(id)
      writeConversation(app, id)
    },
    onStale: () => {
      setConversationId(undefined)
      writeConversation(app, undefined)
    },
  })
  // 智能滚动与 "回到底部"、停止生成（ADR-323、324）
  const scroll = useChatScroll(thread.chat)
  const stop = useStopGeneration(thread.chat)
  const [preset, setPreset] = useState<{ text: string; nonce: number } | undefined>()
  const examples = t(`assistantWorkbench.site.examples.${siteExamplesKind(effective)}`, {
    returnObjects: true,
  }) as unknown
  const empty = thread.load.status === 'ready' && thread.chat.entries.length === 0
  return (
    <Drawer
      open={open}
      onClose={onClose}
      placement={wide ? 'right' : 'bottom'}
      size={wide ? 440 : '88%'}
      mask={!wide}
      title={t('assistantWorkbench.site.title')}
      extra={
        <Space size={tokens.space[1]}>
          {conversationId && (
            <Link
              to={`/assistant/c/${encodeURIComponent(conversationId)}`}
              data-action="ask-assistant-open-workbench"
              onClick={onClose}
            >
              {t('assistantWorkbench.site.openInWorkbench')}
            </Link>
          )}
          <Button
            type="text"
            size="small"
            icon={<PlusOutlined />}
            data-action="ask-assistant-new"
            aria-label={t('assistantWorkbench.newChat')}
            title={t('assistantWorkbench.newChat')}
            onClick={() => {
              setConversationId(undefined)
              writeConversation(app, undefined)
            }}
          />
        </Space>
      }
      styles={{ body: { display: 'flex', flexDirection: 'column', gap: tokens.space[3], padding: tokens.space[4] } }}
      data-zk="ask-assistant-drawer"
    >
      <StreamBanner thread={thread} />
      <div
        ref={scroll.ref}
        aria-live="polite"
        style={{
          flex: 1,
          minHeight: 0,
          overflowY: 'auto',
          display: 'flex',
          flexDirection: 'column',
          gap: tokens.space[3],
        }}
      >
        {empty ? (
          <div data-zk="ask-assistant-empty" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
            <span style={{ color: cssVar('color.textSecondary') }}>{t('assistantWorkbench.site.hint')}</span>
            <div style={{ display: 'flex', flexWrap: 'wrap', gap: tokens.space[2] }}>
              {(Array.isArray(examples) ? (examples as string[]) : []).map((text) => (
                <button
                  key={text}
                  type="button"
                  className="zk-chip"
                  data-action="ask-assistant-example"
                  onClick={() => setPreset((p) => ({ text, nonce: (p?.nonce ?? 0) + 1 }))}
                >
                  {text}
                </button>
              ))}
            </div>
          </div>
        ) : (
          <>
            <MessageActionsHost
              conversationId={conversationId}
              chat={thread.chat}
              resend={thread.resend}
              send={(text) => void thread.send(text)}
            >
              {(messageActions) => (
                <ThreadEntries
                  chat={thread.chat}
                  onAnswered={thread.answered}
                  onRetry={(goal) => void thread.send(goal)}
                  onNavigate={wide ? undefined : onClose}
                  messageActions={messageActions}
                />
              )}
            </MessageActionsHost>
            <ThinkingRow chat={thread.chat} />
          </>
        )}
        <JumpToBottom scroll={scroll} />
      </div>
      <Composer
        stop={stop}
        composer={thread.composer}
        onSend={thread.send}
        onEdit={thread.edit}
        preset={preset}
        canUpload={canUpload}
        context={effective ? compactContext(effective) : undefined}
        contextLabel={label}
        header={
          ctx ? (
            <ContextBar
              chips={chips}
              removedAll={effective === undefined}
              onRemove={(k) => setExcluded({ key: ctxKey, set: new Set([...ex, k]) })}
            />
          ) : undefined
        }
      />
    </Drawer>
  )
}

export default AskAssistantDrawer
