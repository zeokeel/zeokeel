// /me/connectors：我的连接器（第 23.5.7.2 节，ADR-386）。三组：在哪里找助理（微信）、助理能去办事的地方（连接器）、
// 自定义连接（复用"我的 MCP 连接"）。卡片五种状态文案固定；详情在右侧抽屉；断开要二次确认并说明后果。

import { WechatOutlined } from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { getWechat, WECHAT_KEY, wechatStatus } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, EmptyState, ErrorState, PageHeader, px, tokens } from '@zeokeel/ui'
import { App, Drawer, Grid, Skeleton, Typography } from 'antd'
import { type ReactNode, useEffect, useState } from 'react'
import { useLocation } from 'react-router'
import { idem, useAction } from '../../shared/useAction.ts'
import { WechatSection } from '../assistant/WechatSection.tsx'
import { MyMcpPage } from '../federation/MyMcpPage.tsx'
import { useCapabilities } from '../useNav.ts'
import { ConnectorAuthModal } from './ConnectorAuthModal.tsx'
import { CardFrame, ConnectorCardView, ConnectorDetailBody, StatusDot } from './ConnectorViews.tsx'
import {
  CONNECTORS_KEY,
  type ConnectorAction,
  type ConnectorCard,
  type ConnectorDetail,
  type ConnectorMine,
  CUSTOM_ANCHOR,
  replaceCard,
  WECHAT_ANCHOR,
} from './connectors.ts'

const P = 'connectorsPage'

function Group({ id, title, hint, children }: { id: string; title: string; hint: string; children: ReactNode }) {
  return (
    <section
      data-zk={`connectors-group-${id}`}
      aria-labelledby={`connectors-${id}-title`}
      style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}
    >
      <div>
        <h2
          id={`connectors-${id}-title`}
          style={{ margin: 0, fontSize: tokens.font.size.md, fontWeight: tokens.font.weight.semibold }}
        >
          {title}
        </h2>
        <div style={{ color: cssVar('color.textSecondary'), fontSize: tokens.font.size.xs }}>{hint}</div>
      </div>
      {children}
    </section>
  )
}

/** 微信卡片：管理员未开通且没有绑定时是灰色卡片（与连接器"管理员未开通"一致），否则复用助理设置里的微信绑定。 */
function WechatCard({ highlight }: { highlight: boolean }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const q = useQuery({
    queryKey: WECHAT_KEY,
    queryFn: ({ signal }) => getWechat(client, { signal }),
    staleTime: 30_000,
    retry: false,
  })
  if (q.isPending) return <Skeleton active paragraph={{ rows: 2 }} />
  const off = !q.data || (wechatStatus(q.data) === 'off' && !q.data.binding)
  return (
    <CardFrame zk="connectors-wechat" id={WECHAT_ANCHOR} mutedCard={off} highlight={highlight}>
      {off ? (
        <div style={{ display: 'flex', gap: tokens.space[3], alignItems: 'flex-start' }}>
          <WechatOutlined style={{ fontSize: 28, color: cssVar('color.textDisabled') }} aria-hidden="true" />
          <div>
            <div style={{ display: 'flex', gap: tokens.space[2], alignItems: 'center', flexWrap: 'wrap' }}>
              <Typography.Text strong>{t('states.wechat.label')}</Typography.Text>
              <StatusDot status="not_enabled" text={t(`${P}.wechatOff`)} />
            </div>
            <div style={{ color: cssVar('color.textSecondary'), fontSize: tokens.font.size.xs }}>
              {t(`${P}.wechatOffDesc`)}
            </div>
          </div>
        </div>
      ) : (
        <WechatSection />
      )}
    </CardFrame>
  )
}

export function ConnectorsPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { modal } = App.useApp()
  const { busy, run, message } = useAction()
  const { hash } = useLocation()
  const screens = Grid.useBreakpoint()
  const [authFor, setAuthFor] = useState<ConnectorCard | undefined>()
  const [detailOf, setDetailOf] = useState<string | undefined>()
  const anchor = hash.replace(/^#/, '')
  // 按能力显示分组（能力未加载时先都显示）：只开了自定义连接或只开了连接器的部署各看到自己的那组
  const caps = useCapabilities()
  const showWork = caps?.has('platform.connector.mine') ?? true
  const showCustom = caps?.has('platform.federation.mine.list') ?? true
  const q = useQuery({
    queryKey: CONNECTORS_KEY,
    enabled: showWork,
    queryFn: ({ signal }) => client.call<ConnectorMine>('platform.connector.mine', {}, { signal }),
  })
  const detail = useQuery({
    queryKey: ['platform.connector.get', detailOf ?? ''],
    enabled: !!detailOf,
    queryFn: ({ signal }) => client.call<ConnectorDetail>('platform.connector.get', { name: detailOf }, { signal }),
  })

  // 从侧栏微信状态或"自定义连接"链接进入：滚到对应卡片
  useEffect(() => {
    if (!anchor) return
    const h = setTimeout(
      () => document.getElementById(anchor)?.scrollIntoView({ block: 'start', behavior: 'smooth' }),
      150,
    )
    return () => clearTimeout(h)
  }, [anchor])

  const refresh = async () => {
    await qc.invalidateQueries({ queryKey: CONNECTORS_KEY })
    await qc.invalidateQueries({ queryKey: ['platform.connector.get'] })
  }
  const putCard = (c: ConnectorCard | undefined) => {
    if (c) qc.setQueryData<ConnectorMine>(CONNECTORS_KEY, (old) => replaceCard(old, c))
    void refresh()
  }

  const onAction = (c: ConnectorCard, a: ConnectorAction) => {
    if (a === 'detail') setDetailOf(c.name)
    else if (a === 'authorize' || a === 'reauthorize' || a === 'retry') setAuthFor(c)
  }
  const toggle = (c: ConnectorCard, on: boolean) =>
    void run(async () => {
      const r = await client.call<ConnectorCard>(
        'platform.connector.set_enabled',
        { name: c.name, enabled: on },
        idem(),
      )
      putCard(r)
      void message.success(t(on ? `${P}.enabledOn` : `${P}.enabledOff`, { title: c.title }))
    })
  const disconnect = (d: ConnectorDetail) =>
    modal.confirm({
      title: t(`${P}.detail.disconnectTitle`, { title: d.title }),
      content: t(`${P}.detail.disconnectDesc`, { title: d.title }),
      okText: t(`${P}.detail.disconnectOk`),
      okButtonProps: { danger: true, 'data-action': 'connector-disconnect-confirm' } as never,
      cancelText: t(`${P}.auth.cancel`),
      onOk: () =>
        run(async () => {
          const r = await client.call<ConnectorCard>('platform.connector.disconnect', { name: d.name }, idem())
          putCard(r)
          void message.success(t(`${P}.detail.disconnected`, { title: d.title }))
        }),
    })

  const items = q.data?.items ?? []
  return (
    <div data-zk="connectors-page" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[6] }}>
      <PageHeader title={t('connectors.title')} description={t(`${P}.intro`)} />

      <Group id="find" title={t(`${P}.groups.find`)} hint={t(`${P}.groups.findHint`)}>
        <WechatCard highlight={anchor === WECHAT_ANCHOR} />
      </Group>

      {showWork && (
        <Group id="work" title={t(`${P}.groups.work`)} hint={t(`${P}.groups.workHint`)}>
          {q.isPending ? (
            <Skeleton active />
          ) : q.error && !q.data ? (
            <ErrorState error={q.error} onRetry={() => void q.refetch()} />
          ) : items.length === 0 ? (
            <CardFrame zk="connectors-work-empty">
              <EmptyState size="inline" title={t(`${P}.workEmpty`)} description={t(`${P}.workEmptyDesc`)} />
            </CardFrame>
          ) : (
            <div
              data-zk="connectors-grid"
              style={{
                display: 'grid',
                gridTemplateColumns: `repeat(auto-fill, minmax(min(100%, ${px(280)}), 1fr))`,
                gap: tokens.space[3],
              }}
            >
              {items.map((c) => (
                <ConnectorCardView
                  key={c.name}
                  card={c}
                  busy={busy}
                  onAction={(a) => onAction(c, a)}
                  onToggle={(on) => toggle(c, on)}
                />
              ))}
            </div>
          )}
        </Group>
      )}

      {showCustom && (
        <Group id="custom" title={t(`${P}.groups.custom`)} hint={t(`${P}.groups.customHint`)}>
          <div id={CUSTOM_ANCHOR}>
            <MyMcpPage embedded />
          </div>
        </Group>
      )}

      <Drawer
        open={!!detailOf}
        onClose={() => setDetailOf(undefined)}
        title={detail.data?.title ?? items.find((c) => c.name === detailOf)?.title ?? ''}
        size={screens.sm ? 440 : '100%'}
        destroyOnHidden
      >
        {detail.isPending ? (
          <Skeleton active />
        ) : detail.error && !detail.data ? (
          <ErrorState error={detail.error} onRetry={() => void detail.refetch()} />
        ) : detail.data ? (
          <ConnectorDetailBody detail={detail.data} onDisconnect={() => detail.data && disconnect(detail.data)} />
        ) : null}
      </Drawer>

      {authFor && (
        <ConnectorAuthModal
          card={authFor}
          onClose={() => setAuthFor(undefined)}
          onConnected={(c) => {
            putCard(c)
          }}
        />
      )}
    </div>
  )
}
