import { PlusOutlined } from '@ant-design/icons'
import { createAssistantApi, errorFromResponse } from '@zeokeel/api-client'
import { AssistantThread } from '@zeokeel/assistant'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, useManifest, useMe } from '@zeokeel/renderer'
import { cssVar, EmptyState, errorText, tokens } from '@zeokeel/ui'
import { Alert, Button, Skeleton, Typography } from 'antd'
import { useEffect, useMemo } from 'react'
import { useStore } from 'zustand'
import { AssistantDrawer } from '../assistant/AssistantLauncher.tsx'
import { assistantStoreFor } from '../assistant/logic.ts'
import { useCapabilities } from '../useNav.ts'
import { dataExamples } from './askData.ts'

/** 模型未配置（第 14.10 节）：使用者联系平台管理员；平台管理员另有 "前往配置"。 */
export function DataAssistantNotConfigured({ settingsHref }: { settingsHref?: string }) {
  const { t } = useTranslation()
  return (
    <div data-state="not-configured">
      <EmptyState
        illustration="start"
        title={t('site.ask.notConfigured')}
        description={t('site.ask.notConfiguredDesc')}
        {...(settingsHref ? { action: <Button href={settingsHref}>{t('site.ask.goConfigure')}</Button> } : {})}
      />
    </div>
  )
}

export interface SiteAssistantPanelProps {
  app: string
  open: boolean
  onClose: () => void
}

/**
 * 应用站点的数据问答面板（第 14.10 节、ADR-056）：与构建助手同一抽屉组件，以 mode: "data" 对话；
 * 只有 "新对话"，不列历史；空对话时给出按本应用对象生成的示例问题（点击填入输入框）。
 */
export default function SiteAssistantPanel({ app, open, onClose }: SiteAssistantPanelProps) {
  const { t } = useTranslation()
  const client = useApiClient()
  const me = useMe()
  const platformCaps = useCapabilities()
  const manifest = useManifest(app)
  const api = useMemo(() => createAssistantApi({ client }), [client])
  const store = assistantStoreFor(api, app, me.data?.id, 'data')
  const status = useStore(store, (s) => s.status)
  const statusError = useStore(store, (s) => s.statusError)
  const empty = useStore(store, (s) => s.messages.length === 0 && !s.running)
  const current = useStore(store, (s) => s.conversationId)

  useEffect(() => {
    if (store.getState().status === 'idle') void store.getState().init()
  }, [store])

  const titles = useMemo(
    () =>
      Object.values(manifest.data?.objects ?? {})
        .map((o) => o.title)
        .filter((x): x is string => typeof x === 'string' && x !== ''),
    [manifest.data?.objects],
  )
  const pick = (text: string) => {
    store.getState().setInputContext(text)
    requestAnimationFrame(() => document.querySelector<HTMLElement>('.zk-assistant-drawer textarea')?.focus())
  }

  let body: React.ReactNode
  if (status === 'idle' || status === 'loading') body = <Skeleton active />
  else if (status === 'not_configured')
    body = (
      <DataAssistantNotConfigured
        {...(platformCaps?.has('platform.settings.update') ? { settingsHref: '/admin/models' } : {})}
      />
    )
  else if (status === 'unavailable')
    body = (
      <Alert
        type="error"
        showIcon
        title={t('site.ask.unavailable')}
        description={statusError ? errorText(t, errorFromResponse(0, statusError)) : undefined}
        action={
          <Button size="small" onClick={() => void store.getState().init()}>
            {t('common.retry')}
          </Button>
        }
      />
    )
  else
    body = (
      <div data-zk="ask-data" style={{ display: 'flex', flexDirection: 'column', height: '100%', minHeight: 0 }}>
        <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2], marginBottom: tokens.space[2] }}>
          <Button icon={<PlusOutlined />} onClick={() => store.getState().newChat()} disabled={empty}>
            {t('site.ask.newChat')}
          </Button>
          <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
            {t('site.ask.scopeNote')}
          </Typography.Text>
        </div>
        {empty && (
          <section
            aria-labelledby="ask-data-examples"
            data-zk="ask-data-examples"
            style={{ marginBottom: tokens.space[3] }}
          >
            <div
              id="ask-data-examples"
              style={{
                fontSize: tokens.font.size.xs,
                color: cssVar('color.textTertiary'),
                marginBottom: tokens.space[2],
              }}
            >
              {t('site.ask.examplesTitle')}
            </div>
            <div style={{ display: 'flex', flexWrap: 'wrap', gap: tokens.space[2] }}>
              {dataExamples(t, titles).map((text) => (
                <button key={text} type="button" className="zk-chip" onClick={() => pick(text)}>
                  {text}
                </button>
              ))}
            </div>
          </section>
        )}
        <div style={{ flex: 1, minHeight: 0 }}>
          <AssistantThread
            key={current ?? 'new'}
            store={store}
            welcome={t('site.ask.welcome')}
            placeholder={t('site.ask.placeholder')}
          />
        </div>
      </div>
    )

  return (
    <AssistantDrawer open={open} onClose={onClose} title={t('site.ask.title')}>
      {body}
    </AssistantDrawer>
  )
}
