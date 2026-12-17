// /admin/integrations/bots/:id：企业机器人详情（第 23 章 5.7.5，ADR-394～396）。
// 页签：配置（基本信息、知识库、渠道）/ 试用 / 对话记录 / 没答上来的问题 / 用量。

import { useQuery, useQueryClient } from '@tanstack/react-query'
import { BOT_LIST_KEY, type BotDetail, botKey, deleteBot, getBot, updateBot } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { EmptyState, ErrorState, PageHeader, Section, StatusTag, tokens, ZkLink } from '@zeokeel/ui'
import { App, Button, Form, Skeleton, Space, Tabs } from 'antd'
import { useState } from 'react'
import { useNavigate, useParams, useSearchParams } from 'react-router'
import { idem, useAction } from '../../shared/useAction.ts'
import {
  BotBasicFields,
  ChannelsPanel,
  ConversationsPanel,
  GapsPanel,
  KbNotice,
  KbPicker,
  TrialChat,
  UsagePanel,
} from './BotParts.tsx'
import type { BotDraft } from './botLogic.ts'

const P = 'botsPage'
const D = `${P}.detail`
const TABS = ['config', 'trial', 'conversations', 'gaps', 'usage'] as const
type TabKey = (typeof TABS)[number]

function ConfigTab({ detail }: { detail: BotDetail }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const [form] = Form.useForm<BotDraft>()
  const { bot } = detail
  const [kbIds, setKbIds] = useState(() => detail.kbs.map((k) => k.id))
  const audience = Form.useWatch('audience', form) ?? bot.audience
  const kbDirty = JSON.stringify([...kbIds].sort()) !== JSON.stringify(detail.kbs.map((k) => k.id).sort())
  const refresh = async () => {
    await qc.invalidateQueries({ queryKey: botKey(bot.id) })
    void qc.invalidateQueries({ queryKey: BOT_LIST_KEY })
  }
  const saveBasic = async () => {
    const v = await form.validateFields()
    await run(async () => {
      await updateBot(
        client,
        {
          id: bot.id,
          name: v.name.trim(),
          intro: (v.intro ?? '').trim(),
          greeting: (v.greeting ?? '').trim(),
          persona: (v.persona ?? '').trim(),
          fallbackText: v.fallbackText.trim(),
          audience: v.audience,
          modelKey: v.modelKey ?? '',
          departmentId: v.departmentId ?? null,
        },
        idem(),
      )
      void message.success(t(`${D}.saved`))
      await refresh()
    })
  }
  const saveKbs = () =>
    run(async () => {
      await updateBot(client, { id: bot.id, kbIds }, idem())
      void message.success(t(`${D}.saved`))
      await refresh()
    })
  return (
    <Space direction="vertical" size="large" style={{ width: '100%' }}>
      <Section
        title={t(`${D}.sectionBasic`)}
        extra={
          <Button type="primary" loading={busy} onClick={() => void saveBasic()} data-action="bot-save-basic">
            {t(`${D}.save`)}
          </Button>
        }
      >
        <Form
          form={form}
          layout="vertical"
          style={{ maxWidth: 640 }}
          initialValues={{ ...bot, departmentId: bot.departmentId }}
          data-zk="bot-basic-form"
        >
          <BotBasicFields models={detail.models} />
        </Form>
      </Section>
      <Section
        title={t(`${D}.sectionKbs`)}
        extra={
          <Button
            type="primary"
            disabled={!kbDirty}
            loading={busy}
            onClick={() => void saveKbs()}
            data-action="bot-save-kbs"
          >
            {t(`${D}.save`)}
          </Button>
        }
      >
        <Space direction="vertical" size="middle" style={{ width: '100%' }}>
          <KbNotice audience={audience} count={kbIds.length} />
          <KbPicker value={kbIds} onChange={setKbIds} />
        </Space>
      </Section>
      <Section title={t(`${D}.sectionChannels`)}>
        <ChannelsPanel detail={detail} />
      </Section>
    </Space>
  )
}

export function BotDetailPage() {
  const { t } = useTranslation()
  const { id = '' } = useParams()
  const client = useApiClient()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const { modal } = App.useApp()
  const { busy, run, message } = useAction()
  const [params, setParams] = useSearchParams()
  const tab: TabKey = (TABS as readonly string[]).includes(params.get('tab') ?? '')
    ? (params.get('tab') as TabKey)
    : 'config'
  const q = useQuery({ queryKey: botKey(id), queryFn: ({ signal }) => getBot(client, id, { signal }) })
  const back = (
    <ZkLink to="/admin/integrations/bots">
      <Button>{t(`${D}.back`)}</Button>
    </ZkLink>
  )
  if (q.isPending) return <Skeleton active paragraph={{ rows: 8 }} />
  if (q.isError) {
    const notFound = (q.error as { code?: string }).code === 'not_found'
    return notFound ? (
      <EmptyState illustration="search" title={t(`${D}.notFound`)} action={back} />
    ) : (
      <ErrorState error={q.error} onRetry={() => void q.refetch()} />
    )
  }
  const detail = q.data
  const { bot } = detail
  const toggle = () =>
    run(async () => {
      await updateBot(client, { id: bot.id, enabled: !bot.enabled }, idem())
      void message.success(t(bot.enabled ? `${D}.disabledOk` : `${D}.enabledOk`))
      await qc.invalidateQueries({ queryKey: botKey(bot.id) })
      void qc.invalidateQueries({ queryKey: BOT_LIST_KEY })
    })
  const remove = () =>
    modal.confirm({
      title: t(`${D}.deleteConfirm`, { name: bot.name }),
      content: t(`${D}.deleteDesc`),
      okButtonProps: { danger: true },
      okText: t(`${D}.delete`),
      onOk: () =>
        run(async () => {
          await deleteBot(client, bot.id, idem())
          void message.success(t(`${D}.deleted`))
          void qc.invalidateQueries({ queryKey: BOT_LIST_KEY })
          navigate('/admin/integrations/bots')
        }),
    })
  const label = (k: TabKey) => t(`${D}.tabs.${k}`)
  return (
    <div data-zk="bot-detail">
      <PageHeader
        title={bot.name}
        description={bot.intro || undefined}
        breadcrumb={[
          { key: 'bots', title: <ZkLink to="/admin/integrations/bots">{t('bots.title')}</ZkLink> },
          { key: 'bot', title: bot.name },
        ]}
        tags={
          <Space size={tokens.space[2]}>
            <StatusTag
              tone={bot.enabled ? 'success' : 'neutral'}
              dot
              label={t(bot.enabled ? `${P}.enabled` : `${P}.disabled`)}
            />
            {bot.audience === 'external' && <StatusTag tone="accent" label={t(`${P}.audienceShort.external`)} />}
          </Space>
        }
        actions={
          <Space wrap>
            <Button
              type={bot.enabled ? 'default' : 'primary'}
              loading={busy}
              onClick={() => void toggle()}
              data-action="bot-toggle"
            >
              {t(bot.enabled ? `${D}.disable` : `${D}.enable`)}
            </Button>
            <Button danger onClick={remove} data-action="bot-delete">
              {t(`${D}.delete`)}
            </Button>
          </Space>
        }
      />
      <Tabs
        activeKey={tab}
        onChange={(k) => setParams(k === 'config' ? {} : { tab: k }, { replace: true })}
        destroyOnHidden
        items={[
          { key: 'config', label: label('config'), children: <ConfigTab key={bot.updatedAt} detail={detail} /> },
          { key: 'trial', label: label('trial'), children: <TrialChat detail={detail} /> },
          { key: 'conversations', label: label('conversations'), children: <ConversationsPanel detail={detail} /> },
          {
            key: 'gaps',
            label: label('gaps'),
            children: <GapsPanel scope={{ botId: bot.id }} kbs={detail.kbs} />,
          },
          { key: 'usage', label: label('usage'), children: <UsagePanel botId={bot.id} /> },
        ]}
      />
    </div>
  )
}
