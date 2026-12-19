// 企业机器人管理界面的组成部分（第 23 章 5.7.5，ADR-394～396）：基本信息、知识库绑定、渠道、试用、对话记录、没答上来的问题、用量。

import { DislikeOutlined, LikeOutlined } from '@ant-design/icons'
import { useInfiniteQuery, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  type BotChannel,
  type BotChannelKindDef,
  type BotCitation,
  type BotDetail,
  type BotEnterpriseApp,
  type BotGap,
  type BotGapStatus,
  type BotModelChoice,
  type BotTrialResult,
  botFeedback,
  botGapDraft,
  botGapsKey,
  botKey,
  botTrial,
  convertBotGap,
  getBotConversation,
  getBotStats,
  ignoreBotGap,
  KB_LIST_KEY,
  type KnowledgeBase,
  listBotConversations,
  listBotGaps,
  listKnowledgeBases,
  saveBotChannel,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import {
  cssVar,
  EmptyState,
  ErrorState,
  errorText,
  formatCount,
  formatMoney,
  hairline,
  KpiCard,
  Markdown,
  px,
  StatusTag,
  TimeText,
  tokens,
  ZkLink,
} from '@zeokeel/ui'
import {
  Alert,
  Button,
  Card,
  Checkbox,
  Drawer,
  Form,
  Input,
  Modal,
  Radio,
  Segmented,
  Select,
  Skeleton,
  Space,
  Switch,
  Table,
  Typography,
} from 'antd'
import { type ReactNode, useEffect, useMemo, useRef, useState } from 'react'
import { DepartmentSelect } from '../../shared/pickers.tsx'
import { idem, useAction } from '../../shared/useAction.ts'
import { BotChannelConnection, BotChannelGuide, isLongConnectionKind } from '../bot-channel/index.ts'
import type { LongConnectionKind } from '../bot-channel/logic.ts'
import { BotEmbedPanel, BotMpPanel } from '../bot-embed/index.ts'
import { BotAppCredential, BotLoginCredentialNote } from './BotAppCredential.tsx'
import {
  answerRate,
  type BotDraft,
  botKbNotice,
  channelAppChoices,
  channelReadiness,
  channelStatusTone,
  citationHref,
} from './botLogic.ts'

const P = 'botsPage'

// ---- 基本信息 ----

/** 基本信息表单项（向导第一步与详情页「配置」共用）；外层 Form 的字段名与 BotDraft 相同。只有一个可选模型时不显示模型选择。 */
export function BotBasicFields({ models }: { models: readonly BotModelChoice[] }) {
  const { t } = useTranslation()
  return (
    <>
      <Form.Item
        name="name"
        label={t(`${P}.form.name`)}
        rules={[{ required: true, whitespace: true, message: t(`${P}.form.nameRequired`) }]}
      >
        <Input maxLength={40} placeholder={t(`${P}.form.namePh`)} data-field="name" />
      </Form.Item>
      <Form.Item name="intro" label={t(`${P}.form.intro`)}>
        <Input maxLength={200} placeholder={t(`${P}.form.introPh`)} data-field="intro" />
      </Form.Item>
      <Form.Item name="greeting" label={t(`${P}.form.greeting`)}>
        <Input.TextArea maxLength={500} autoSize={{ minRows: 2, maxRows: 4 }} placeholder={t(`${P}.form.greetingPh`)} />
      </Form.Item>
      <Form.Item name="audience" label={t(`${P}.form.audience`)} extra={t(`${P}.form.audienceHelp`)}>
        <Radio.Group
          data-field="audience"
          options={(['internal', 'external'] as const).map((v) => ({ value: v, label: t(`${P}.audience.${v}`) }))}
        />
      </Form.Item>
      <Form.Item
        name="fallbackText"
        label={t(`${P}.form.fallback`)}
        extra={t(`${P}.form.fallbackHelp`)}
        rules={[{ required: true, whitespace: true, message: t(`${P}.form.fallbackRequired`) }]}
      >
        <Input.TextArea maxLength={500} autoSize={{ minRows: 2, maxRows: 4 }} data-field="fallbackText" />
      </Form.Item>
      <Form.Item name="departmentId" label={t(`${P}.form.department`)} extra={t(`${P}.form.departmentHelp`)}>
        <DepartmentSelect allowClear placeholder={t(`${P}.form.departmentPh`)} aria-label={t(`${P}.form.department`)} />
      </Form.Item>
      {models.length > 1 && (
        <Form.Item name="modelKey" label={t(`${P}.form.model`)}>
          <Select
            data-field="modelKey"
            options={models.map((m) => ({
              value: m.key,
              label: m.key === '' ? `${t(`${P}.form.modelDefault`)}${m.model ? `（${m.model}）` : ''}` : m.title,
            }))}
          />
        </Form.Item>
      )}
      <Form.Item name="persona" label={t(`${P}.form.persona`)}>
        <Input.TextArea maxLength={2000} autoSize={{ minRows: 2, maxRows: 6 }} placeholder={t(`${P}.form.personaPh`)} />
      </Form.Item>
    </>
  )
}

// ---- 知识库绑定 ----

/** 绑定知识库时的提示（ADR-393）：内容对能找到机器人的人可见；面向外部时再提醒一次。 */
export function KbNotice({ audience, count }: { audience: BotDraft['audience']; count: number }) {
  const { t } = useTranslation()
  const notice = botKbNotice(audience, count)
  if (notice === 'none') return <Alert type="info" showIcon title={t(`${P}.kb.noneBound`)} data-zk="bot-kb-none" />
  return (
    <Space direction="vertical" style={{ width: '100%' }}>
      <Alert
        type="info"
        showIcon
        title={t(`${P}.kb.visible`)}
        description={t(`${P}.kb.visibleDesc`)}
        data-zk="bot-kb-visible"
      />
      {notice === 'external' && (
        <Alert
          type="warning"
          showIcon
          title={t(`${P}.kb.external`)}
          description={t(`${P}.kb.externalDesc`)}
          data-zk="bot-kb-external"
        />
      )}
    </Space>
  )
}

/** 知识库多选（带搜索）；最多 20 个。 */
export function KbPicker({ value, onChange }: { value: string[]; onChange: (ids: string[]) => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const q = useQuery({ queryKey: KB_LIST_KEY, queryFn: ({ signal }) => listKnowledgeBases(client, { signal }) })
  const [search, setSearch] = useState('')
  if (q.isPending) return <Skeleton active paragraph={{ rows: 3 }} />
  if (q.isError) return <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  const items = q.data.items
  if (items.length === 0) {
    return (
      <EmptyState
        size="inline"
        illustration="inbox"
        title={t(`${P}.kb.none`)}
        description={t(`${P}.kb.noneDesc`)}
        action={
          <ZkLink to="/assistant/knowledge">
            <Button>{t(`${P}.kb.goKb`)}</Button>
          </ZkLink>
        }
      />
    )
  }
  const kw = search.trim().toLowerCase()
  const shown = kw ? items.filter((k) => `${k.name} ${k.description}`.toLowerCase().includes(kw)) : items
  const selected = new Set(value)
  const toggle = (kb: KnowledgeBase, on: boolean) =>
    onChange(on ? [...value, kb.id].slice(0, 20) : value.filter((id) => id !== kb.id))
  return (
    <div data-zk="bot-kb-picker">
      {items.length > 6 && (
        <Input.Search
          allowClear
          placeholder={t(`${P}.kb.pickPh`)}
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          style={{ marginBottom: tokens.space[3] }}
        />
      )}
      <div
        style={{
          display: 'grid',
          gap: tokens.space[2],
          gridTemplateColumns: `repeat(auto-fill, minmax(${px(240)}, 1fr))`,
        }}
      >
        {shown.map((kb) => {
          const on = selected.has(kb.id)
          return (
            <div
              key={kb.id}
              data-kb={kb.name}
              style={{
                padding: px(tokens.space[3]),
                borderRadius: tokens.radius.card,
                border: hairline(on ? cssVar('color.primary') : cssVar('color.border')),
                minWidth: 0,
              }}
            >
              <Checkbox
                checked={on}
                disabled={!on && value.length >= 20}
                onChange={(e) => toggle(kb, e.target.checked)}
                style={{ width: '100%', minWidth: 0 }}
              >
                <span style={{ display: 'block', minWidth: 0 }}>
                  <Typography.Text strong ellipsis style={{ display: 'block' }}>
                    {kb.name}
                  </Typography.Text>
                  <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
                    {t(`${P}.kb.pages`, { count: kb.pages })}
                    {kb.description ? ` · ${kb.description}` : ''}
                  </Typography.Text>
                </span>
              </Checkbox>
            </div>
          )
        })}
      </div>
      {value.length >= 20 && (
        <Typography.Text type="secondary" style={{ display: 'block', marginTop: tokens.space[2] }}>
          {t(`${P}.kb.max`)}
        </Typography.Text>
      )}
    </div>
  )
}

// ---- 渠道 ----

function ChannelCard({
  botId,
  botName,
  def,
  saved,
  apps,
}: {
  botId: string
  botName: string
  def: BotChannelKindDef
  saved: BotChannel | undefined
  apps: readonly BotEnterpriseApp[]
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const [enabled, setEnabled] = useState(saved?.enabled ?? false)
  const [appId, setAppId] = useState<string | undefined>(saved?.enterpriseAppId)
  const [config, setConfig] = useState<Record<string, string>>(saved?.config ?? {})
  const [secrets, setSecrets] = useState<Record<string, string>>({})
  const choices = channelAppChoices(def, apps)
  const ready = channelReadiness(def, saved, apps, config, secrets, appId)
  const appName = def.appKind ? t(`${P}.channel.appNames.${def.appKind}`) : ''
  const dirty =
    enabled !== (saved?.enabled ?? false) ||
    appId !== saved?.enterpriseAppId ||
    JSON.stringify(config) !== JSON.stringify(saved?.config ?? {}) ||
    Object.values(secrets).some((v) => v.trim() !== '')
  const save = () =>
    run(async () => {
      await saveBotChannel(
        client,
        { botId, kind: def.kind, enabled, enterpriseAppId: appId ?? null, config, secrets },
        idem(),
      )
      setSecrets({})
      void message.success(t(`${P}.channel.saved`))
      await qc.invalidateQueries({ queryKey: botKey(botId) })
    })
  const status = saved?.status ?? 'off'
  const longConn = isLongConnectionKind(def.kind)
  const blockReason = ready.ok
    ? undefined
    : ready.reason === 'fieldMissing'
      ? t(`${P}.channel.fieldMissing`, { field: ready.field })
      : ready.reason === 'chooseApp'
        ? t(`${P}.channel.chooseApp`)
        : t(`${P}.channel.appMissing`, { app: appName })
  return (
    <Card
      size="small"
      data-zk="bot-channel"
      data-kind={def.kind}
      title={
        <Space wrap>
          <span>{def.title}</span>
          {!longConn && def.kind !== 'mp' && (
            <StatusTag tone={channelStatusTone(status)} dot label={t(`${P}.channel.status.${status}`)} />
          )}
        </Space>
      }
      extra={
        <Switch
          checked={enabled}
          onChange={setEnabled}
          aria-label={`${def.title} ${t(`${P}.channel.enable`)}`}
          data-action="bot-channel-toggle"
        />
      }
    >
      <Typography.Paragraph type="secondary" style={{ marginBottom: tokens.space[3] }}>
        {def.summary}
      </Typography.Paragraph>
      {/* 钉钉 / 飞书 / 企业微信的连接状态与「测试连接」由渠道层组件提供（r7channel，第 23.6.3.1 节） */}
      {longConn && saved?.enabled && (
        <div style={{ marginBottom: tokens.space[3] }}>
          <BotChannelConnection botId={botId} channelId={saved.id} kind={def.kind as LongConnectionKind} />
        </div>
      )}
      {/* 网页嵌入与服务号的链接、回调地址与连通状态由 bot-embed 面板提供（r7embed，第 23.6.3.2 节） */}
      {def.kind === 'web' && <BotEmbedPanel botId={botId} botName={botName} channelUpdatedAt={saved?.updatedAt} />}
      {def.kind === 'mp' && <BotMpPanel botId={botId} channel={saved} />}
      {!longConn && def.kind !== 'mp' && saved?.status === 'error' && saved.lastError && (
        <Alert
          type="error"
          showIcon
          style={{ marginBottom: tokens.space[3] }}
          title={t(`${P}.channel.lastError`, { error: saved.lastError })}
        />
      )}
      {/* 飞书 / 钉钉用登录方式里的应用凭据；智能机器人、服务号的凭据在本渠道填写（用户追加 3，ADR-421） */}
      {(def.appKind === 'feishu' || def.appKind === 'dingtalk') && (
        <BotLoginCredentialNote app={appName} missing={choices.length === 0} />
      )}
      {(def.appKind === 'feishu' || def.appKind === 'dingtalk') && choices.length > 0 && (
        <Form.Item label={t(`${P}.channel.app`)} style={{ marginBottom: tokens.space[3] }}>
          <Select
            value={appId}
            onChange={setAppId}
            placeholder={t(`${P}.channel.appPh`)}
            aria-label={t(`${P}.channel.app`)}
            options={choices.map((a) => ({
              value: a.id,
              label: `${a.name}${a.enabled ? '' : t(`${P}.channel.appDisabled`)}`,
            }))}
          />
        </Form.Item>
      )}
      {(def.appKind === 'wecom_bot' || def.appKind === 'wechat_mp') && (
        <BotAppCredential
          appKind={def.appKind}
          app={apps.find((a) => a.kind === def.appKind)}
          onSaved={() => void qc.invalidateQueries({ queryKey: botKey(botId) })}
        />
      )}
      {def.fields.map((f) => (
        <Form.Item
          key={f.key}
          label={f.label}
          required={f.required}
          style={{ marginBottom: tokens.space[3] }}
          extra={f.secret && saved?.secretsSet.includes(f.key) ? t(`${P}.channel.secretKeep`) : undefined}
        >
          {f.secret ? (
            <Input.Password
              autoComplete="new-password"
              data-field={f.key}
              value={secrets[f.key] ?? ''}
              placeholder={f.placeholder}
              onChange={(e) => setSecrets({ ...secrets, [f.key]: e.target.value })}
            />
          ) : (
            <Input
              data-field={f.key}
              value={config[f.key] ?? ''}
              placeholder={f.placeholder}
              onChange={(e) => setConfig({ ...config, [f.key]: e.target.value })}
            />
          )}
        </Form.Item>
      ))}
      {def.publicUrl && def.kind !== 'mp' && (
        <Typography.Paragraph type="secondary" style={{ fontSize: tokens.font.size.xs }}>
          {t(`${P}.channel.publicUrl`)}
        </Typography.Paragraph>
      )}
      {(def.steps.length > 0 || longConn) && (
        <details style={{ marginBottom: tokens.space[3] }}>
          <summary style={{ cursor: 'pointer', color: cssVar('color.textSecondary') }}>
            {t(def.kind === 'web' ? `${P}.channel.stepsWeb` : `${P}.channel.steps`)}
          </summary>
          <div style={{ marginTop: tokens.space[2] }}>
            {longConn ? (
              <BotChannelGuide kind={def.kind as LongConnectionKind} steps={def.steps} />
            ) : (
              <ol style={{ margin: 0, paddingInlineStart: px(tokens.space[6]) }}>
                {def.steps.map((s) => (
                  <li key={s}>
                    <Typography.Text type="secondary">{s}</Typography.Text>
                  </li>
                ))}
              </ol>
            )}
          </div>
        </details>
      )}
      <Space wrap>
        <Button
          type="primary"
          disabled={!dirty || (enabled && !ready.ok)}
          loading={busy}
          onClick={() => void save()}
          data-action="bot-channel-save"
        >
          {t(`${P}.channel.save`)}
        </Button>
        {enabled && blockReason && <Typography.Text type="warning">{blockReason}</Typography.Text>}
      </Space>
    </Card>
  )
}

/** 渠道配置（本包只做配置表单与状态展示，连接逻辑在渠道适配器）。 */
export function ChannelsPanel({ detail }: { detail: BotDetail }) {
  const { t } = useTranslation()
  const byKind = new Map(detail.channels.map((c) => [c.kind, c]))
  return (
    <div data-zk="bot-channels">
      <Typography.Paragraph type="secondary">{t(`${P}.channel.intro`)}</Typography.Paragraph>
      <div
        style={{
          display: 'grid',
          gap: tokens.space[4],
          gridTemplateColumns: `repeat(auto-fill, minmax(min(100%, ${px(340)}), 1fr))`,
        }}
      >
        {detail.channelKinds.map((def) => (
          <ChannelCard
            key={`${def.kind}:${byKind.get(def.kind)?.updatedAt ?? ''}`}
            botId={detail.bot.id}
            botName={detail.bot.name}
            def={def}
            saved={byKind.get(def.kind)}
            apps={detail.enterpriseApps}
          />
        ))}
      </div>
    </div>
  )
}

// ---- 试用 ----

interface ChatTurn {
  key: string
  role: 'user' | 'assistant'
  text: string
  pending?: boolean
  result?: BotTrialResult
  feedback?: -1 | 1
}

export function CitationList({ citations }: { citations: readonly BotCitation[] }) {
  const { t } = useTranslation()
  if (citations.length === 0) return null
  return (
    <div data-zk="bot-citations" style={{ marginTop: tokens.space[2], fontSize: tokens.font.size.xs }}>
      <Typography.Text type="secondary">{t(`${P}.trial.sources`)}：</Typography.Text>
      {citations.map((c, i) => (
        <span key={`${c.kbId}:${c.path}`}>
          {i > 0 && <Typography.Text type="secondary"> · </Typography.Text>}
          <a href={citationHref(c)} target="_blank" rel="noreferrer">
            {c.title || c.path}
          </a>
          {c.kbName && <Typography.Text type="secondary">（{c.kbName}）</Typography.Text>}
        </span>
      ))}
    </div>
  )
}

/** 网页试用：流式输出，回答带引用链接，可点「有用 / 没用」。 */
export function TrialChat({ detail }: { detail: BotDetail }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { run } = useAction()
  const [session, setSession] = useState(() => crypto.randomUUID())
  const [turns, setTurns] = useState<ChatTurn[]>([])
  const [text, setText] = useState('')
  const [busy, setBusy] = useState(false)
  const abort = useRef<AbortController | null>(null)
  const end = useRef<HTMLDivElement | null>(null)
  const { bot } = detail
  useEffect(() => () => abort.current?.abort(), [])
  // 有新内容时滚到底部（turns 变化即触发）
  useEffect(() => {
    if (turns.length > 0) end.current?.scrollIntoView?.({ block: 'nearest' })
  }, [turns])
  const update = (key: string, fn: (t: ChatTurn) => ChatTurn) =>
    setTurns((all) => all.map((x) => (x.key === key ? fn(x) : x)))
  const send = async () => {
    const q = text.trim()
    if (!q || busy) return
    const key = crypto.randomUUID()
    setText('')
    setBusy(true)
    setTurns((all) => [
      ...all,
      { key: `${key}:q`, role: 'user', text: q },
      { key, role: 'assistant', text: '', pending: true },
    ])
    const ctrl = new AbortController()
    abort.current = ctrl
    try {
      for await (const ev of botTrial({ botId: bot.id, sessionId: session, text: q }, { signal: ctrl.signal })) {
        if (ev.type === 'delta') update(key, (x) => ({ ...x, text: x.text + ev.text }))
        else update(key, (x) => ({ ...x, text: ev.result.text, pending: false, result: ev.result }))
      }
    } catch (e) {
      if (!(e instanceof DOMException && e.name === 'AbortError')) {
        const msg = errorText(t, e)
        update(key, (x) => ({
          ...x,
          pending: false,
          result: { text: x.text, citations: [], answered: false, error: msg },
        }))
      }
    } finally {
      setBusy(false)
      void qc.invalidateQueries({ queryKey: ['platform.bot.conversation.list', bot.id] })
    }
  }
  const feedback = (turn: ChatTurn, value: -1 | 1) =>
    run(async () => {
      const messageId = turn.result?.messageId
      if (!messageId) return
      const next = turn.feedback === value ? 0 : value
      await botFeedback(client, { botId: bot.id, messageId, value: next }, idem())
      update(turn.key, (x) => {
        const { feedback: _old, ...rest } = x
        return next === 0 ? rest : { ...rest, feedback: next }
      })
      void qc.invalidateQueries({ queryKey: botGapsKey({ botId: bot.id }) })
    })
  const restart = () => {
    abort.current?.abort()
    setTurns([])
    setSession(crypto.randomUUID())
  }
  return (
    <div data-zk="bot-trial" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3], maxWidth: 760 }}>
      {!bot.enabled && <Alert type="info" showIcon title={t(`${P}.trial.disabledHint`)} />}
      {detail.kbs.length === 0 && <Alert type="warning" showIcon title={t(`${P}.trial.noKbHint`)} />}
      <div
        role="log"
        aria-live="polite"
        style={{
          minHeight: 240,
          maxHeight: 480,
          overflowY: 'auto',
          padding: px(tokens.space[4]),
          borderRadius: tokens.radius.panel,
          border: hairline(),
          background: cssVar('color.bgLayout'),
          display: 'flex',
          flexDirection: 'column',
          gap: tokens.space[3],
        }}
      >
        {bot.greeting && <Bubble who="assistant">{bot.greeting}</Bubble>}
        {turns.length === 0 && !bot.greeting && (
          <Typography.Text type="secondary" style={{ margin: 'auto' }}>
            {t(`${P}.trial.empty`)}
          </Typography.Text>
        )}
        {turns.map((turn) =>
          turn.role === 'user' ? (
            <Bubble key={turn.key} who="user">
              {turn.text}
            </Bubble>
          ) : (
            <Bubble key={turn.key} who="assistant" data-answer>
              {turn.text ? (
                <Markdown text={turn.text} zk="bot-answer" />
              ) : (
                <Typography.Text type="secondary">{t(`${P}.trial.thinking`)}</Typography.Text>
              )}
              {turn.result && (
                <>
                  <CitationList citations={turn.result.citations} />
                  <Space size={tokens.space[2]} wrap style={{ marginTop: tokens.space[2] }}>
                    {!turn.result.answered && !turn.result.error && (
                      <StatusTag tone="warning" label={t(`${P}.trial.notFound`)} />
                    )}
                    {turn.result.error && (
                      <Typography.Text type="danger" style={{ fontSize: tokens.font.size.xs }}>
                        {t(`${P}.trial.failed`, { error: turn.result.error })}
                      </Typography.Text>
                    )}
                    {turn.result.messageId && (
                      <>
                        <Button
                          size="small"
                          type={turn.feedback === 1 ? 'primary' : 'text'}
                          onClick={() => void feedback(turn, 1)}
                          data-action="bot-feedback-up"
                          icon={<LikeOutlined />}
                        >
                          {t(`${P}.trial.up`)}
                        </Button>
                        <Button
                          size="small"
                          type={turn.feedback === -1 ? 'primary' : 'text'}
                          danger={turn.feedback === -1}
                          onClick={() => void feedback(turn, -1)}
                          data-action="bot-feedback-down"
                          icon={<DislikeOutlined />}
                        >
                          {t(`${P}.trial.down`)}
                        </Button>
                      </>
                    )}
                  </Space>
                </>
              )}
            </Bubble>
          ),
        )}
        <div ref={end} />
      </div>
      <Space.Compact style={{ width: '100%' }}>
        <Input.TextArea
          value={text}
          onChange={(e) => setText(e.target.value)}
          placeholder={t(`${P}.trial.placeholder`)}
          autoSize={{ minRows: 1, maxRows: 4 }}
          maxLength={2000}
          aria-label={t(`${P}.trial.placeholder`)}
          data-field="bot-trial-input"
          onPressEnter={(e) => {
            if (!e.shiftKey && !e.nativeEvent.isComposing) {
              e.preventDefault()
              void send()
            }
          }}
        />
        <Button
          type="primary"
          loading={busy}
          disabled={!text.trim()}
          onClick={() => void send()}
          data-action="bot-trial-send"
        >
          {t(`${P}.trial.send`)}
        </Button>
      </Space.Compact>
      {turns.length > 0 && (
        <div>
          <Button size="small" onClick={restart} disabled={busy}>
            {t(`${P}.trial.restart`)}
          </Button>
        </div>
      )}
    </div>
  )
}

function Bubble({
  who,
  children,
  ...rest
}: {
  who: 'user' | 'assistant'
  children: ReactNode
  'data-answer'?: boolean
}) {
  const user = who === 'user'
  return (
    <div
      data-role={who}
      {...rest}
      style={{
        alignSelf: user ? 'flex-end' : 'flex-start',
        maxWidth: '88%',
        padding: `${px(tokens.space[2])} ${px(tokens.space[3])}`,
        borderRadius: tokens.radius.panel,
        background: user ? cssVar('color.primaryBgSubtle') : cssVar('color.bgContainer'),
        border: user ? 'none' : hairline(),
        whiteSpace: user ? 'pre-wrap' : undefined,
        overflowWrap: 'anywhere',
      }}
    >
      {children}
    </div>
  )
}

// ---- 对话记录 ----

export function ConversationsPanel({ detail }: { detail: BotDetail }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const botId = detail.bot.id
  const [channel, setChannel] = useState('')
  const [q, setQ] = useState('')
  const [open, setOpen] = useState<string | undefined>()
  const list = useInfiniteQuery({
    queryKey: ['platform.bot.conversation.list', botId, channel, q],
    queryFn: ({ pageParam, signal }) =>
      listBotConversations(
        client,
        { botId, channel, q, ...(pageParam ? { before: pageParam } : {}), limit: 30 },
        { signal },
      ),
    initialPageParam: '',
    getNextPageParam: (last) => last.nextBefore ?? undefined,
  })
  const items = useMemo(() => list.data?.pages.flatMap((p) => p.items) ?? [], [list.data])
  const channelLabel = (c: string) => t(`${P}.channelKind.${c}`)
  return (
    <div data-zk="bot-conversations">
      <Space wrap style={{ marginBottom: tokens.space[3] }}>
        <Select
          value={channel}
          onChange={setChannel}
          style={{ minWidth: 140 }}
          aria-label={t(`${P}.conv.allChannels`)}
          options={[
            { value: '', label: t(`${P}.conv.allChannels`) },
            ...(['trial', ...detail.channelKinds.map((k) => k.kind)] as string[]).map((k) => ({
              value: k,
              label: channelLabel(k),
            })),
          ]}
        />
        <Input.Search
          allowClear
          placeholder={t(`${P}.conv.search`)}
          onSearch={(v) => setQ(v)}
          style={{ width: tokens.control.width.lg }}
        />
      </Space>
      {list.isPending ? (
        <Skeleton active paragraph={{ rows: 4 }} />
      ) : list.isError ? (
        <ErrorState error={list.error} onRetry={() => void list.refetch()} />
      ) : items.length === 0 ? (
        <EmptyState
          size="inline"
          illustration="inbox"
          title={t(`${P}.conv.empty`)}
          description={t(`${P}.conv.emptyDesc`)}
        />
      ) : (
        <>
          <Table
            size="small"
            rowKey="id"
            pagination={false}
            dataSource={items}
            scroll={{ x: 'max-content' }}
            onRow={(r) => ({ onClick: () => setOpen(r.id), style: { cursor: 'pointer' } })}
            columns={[
              {
                title: t(`${P}.conv.col.lastQuestion`),
                key: 'q',
                render: (_: unknown, r) => (
                  <Typography.Text ellipsis style={{ maxWidth: 320, display: 'inline-block' }}>
                    {r.lastQuestion}
                  </Typography.Text>
                ),
              },
              {
                title: t(`${P}.conv.col.peer`),
                key: 'peer',
                render: (_: unknown, r) => (
                  <span>
                    {r.peer}
                    {r.isGroup && <Typography.Text type="secondary">（{t(`${P}.conv.group`)}）</Typography.Text>}
                  </span>
                ),
              },
              { title: t(`${P}.conv.col.channel`), key: 'ch', render: (_: unknown, r) => channelLabel(r.channel) },
              {
                title: t(`${P}.conv.col.questions`),
                key: 'n',
                align: 'right',
                render: (_: unknown, r) => (
                  <span className="zk-tabular">
                    {r.questions}
                    {r.unanswered > 0 && <Typography.Text type="warning"> / {r.unanswered}</Typography.Text>}
                  </span>
                ),
              },
              {
                title: t(`${P}.conv.col.feedback`),
                key: 'fb',
                render: (_: unknown, r) =>
                  r.up || r.down ? (
                    <Space size={tokens.space[2]}>
                      <span title={t(`${P}.conv.liked`)}>
                        <LikeOutlined aria-label={t(`${P}.conv.liked`)} /> {r.up}
                      </span>
                      <span title={t(`${P}.conv.disliked`)}>
                        <DislikeOutlined aria-label={t(`${P}.conv.disliked`)} /> {r.down}
                      </span>
                    </Space>
                  ) : (
                    '—'
                  ),
              },
              {
                title: t(`${P}.conv.col.last`),
                key: 'last',
                render: (_: unknown, r) => <TimeText value={r.lastAt} relative />,
              },
            ]}
          />
          {list.hasNextPage && (
            <Button
              style={{ marginTop: tokens.space[3] }}
              loading={list.isFetchingNextPage}
              onClick={() => void list.fetchNextPage()}
            >
              {t(`${P}.conv.more`)}
            </Button>
          )}
        </>
      )}
      {open && <ConversationDrawer id={open} onClose={() => setOpen(undefined)} />}
    </div>
  )
}

function ConversationDrawer({ id, onClose }: { id: string; onClose: () => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const q = useQuery({
    queryKey: ['platform.bot.conversation.get', id],
    queryFn: ({ signal }) => getBotConversation(client, id, { signal }),
  })
  return (
    <Drawer open onClose={onClose} title={t(`${P}.conv.title`)} size="large" data-zk="bot-conversation">
      {q.isPending ? (
        <Skeleton active />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}>
          <Typography.Text type="secondary">
            {q.data.conversation.peer} · {t(`${P}.channelKind.${q.data.conversation.channel}`)}
          </Typography.Text>
          {q.data.messages.map((m) => (
            <Bubble key={m.id} who={m.role}>
              {m.role === 'user' ? m.content : <Markdown text={m.content} />}
              {m.role === 'assistant' && (
                <>
                  <CitationList citations={m.citations ?? []} />
                  <Space
                    size={tokens.space[2]}
                    wrap
                    style={{ marginTop: tokens.space[2], fontSize: tokens.font.size.xs }}
                  >
                    {m.error ? (
                      <StatusTag tone="error" label={t(`${P}.conv.errored`)} />
                    ) : (
                      m.answered === false && <StatusTag tone="warning" label={t(`${P}.conv.notAnswered`)} />
                    )}
                    {m.feedback === 1 && <StatusTag tone="success" label={t(`${P}.conv.liked`)} />}
                    {m.feedback === -1 && <StatusTag tone="warning" label={t(`${P}.conv.disliked`)} />}
                    <Typography.Text type="secondary">
                      <TimeText value={m.createdAt} />
                      {(m.inputTokens ?? 0) + (m.outputTokens ?? 0) > 0 &&
                        ` · ${t(`${P}.conv.usage`, {
                          tokens: formatCount((m.inputTokens ?? 0) + (m.outputTokens ?? 0)),
                          cost: formatMoney(m.cost ?? '0', 'CNY'),
                          ms: formatCount(m.latencyMs ?? 0),
                        })}`}
                    </Typography.Text>
                  </Space>
                </>
              )}
            </Bubble>
          ))}
        </div>
      )}
    </Drawer>
  )
}

// ---- 没答上来的问题 ----

/** 没答上来的问题（ADR-396）：按机器人（平台管理员）或按知识库（知识库管理员）查看；补进知识库 = 导入一份问答资料。 */
export function GapsPanel({
  scope,
  kbs,
}: {
  scope: { botId: string } | { kbId: string }
  /** 可补进的知识库（按机器人查看时为绑定的库；按知识库查看时为该库）。 */
  kbs: readonly { id: string; name: string }[]
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { run, message } = useAction()
  const [status, setStatus] = useState<BotGapStatus>('open')
  const [converting, setConverting] = useState<BotGap | undefined>()
  const key = botGapsKey(scope, status)
  const q = useQuery({ queryKey: key, queryFn: ({ signal }) => listBotGaps(client, { ...scope, status }, { signal }) })
  const refresh = () => qc.invalidateQueries({ queryKey: ['platform.bot.gap.list'] })
  const ignore = (g: BotGap) =>
    run(async () => {
      await ignoreBotGap(client, g.id, idem())
      void message.success(t(`${P}.gaps.ignored`))
      await refresh()
    })
  const byBot = 'botId' in scope
  return (
    <div data-zk="bot-gaps">
      <Typography.Paragraph type="secondary">{t(byBot ? `${P}.gaps.intro` : `${P}.gaps.introKb`)}</Typography.Paragraph>
      <Segmented
        value={status}
        onChange={(v) => setStatus(v as BotGapStatus)}
        options={(['open', 'converted', 'ignored'] as const).map((s) => ({
          value: s,
          label: t(`${P}.gaps.status.${s}`),
        }))}
        style={{ marginBottom: tokens.space[3] }}
      />
      {byBot && kbs.length === 0 && (
        <Alert type="warning" showIcon title={t(`${P}.gaps.noKb`)} style={{ marginBottom: tokens.space[3] }} />
      )}
      {q.isPending ? (
        <Skeleton active paragraph={{ rows: 4 }} />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : q.data.items.length === 0 ? (
        <EmptyState
          size="inline"
          illustration="inbox"
          title={t(`${P}.gaps.empty`)}
          description={t(`${P}.gaps.emptyDesc`)}
        />
      ) : (
        <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}>
          {q.data.items.map((g) => (
            <Card key={g.id} size="small" data-zk="bot-gap" data-gap={g.question}>
              <div style={{ display: 'flex', gap: tokens.space[3], flexWrap: 'wrap', alignItems: 'flex-start' }}>
                <div style={{ flex: `1 1 ${px(260)}`, minWidth: 0 }}>
                  <Typography.Text strong style={{ display: 'block', overflowWrap: 'anywhere' }}>
                    {g.question}
                  </Typography.Text>
                  <Space
                    size={tokens.space[2]}
                    wrap
                    style={{ marginTop: tokens.space[1], fontSize: tokens.font.size.xs }}
                  >
                    <StatusTag
                      tone={g.reason === 'error' ? 'error' : 'warning'}
                      label={t(`${P}.gaps.reason.${g.reason}`)}
                    />
                    <Typography.Text type="secondary">
                      {t(`${P}.gaps.from`, { bot: g.botName, channel: t(`${P}.channelKind.${g.channel}`) })} ·{' '}
                      <TimeText value={g.createdAt} relative />
                    </Typography.Text>
                    {g.kbName && <Typography.Text type="secondary">→ {g.kbName}</Typography.Text>}
                  </Space>
                  {g.answer && (
                    <Typography.Paragraph
                      type="secondary"
                      ellipsis={{ rows: 2, expandable: true }}
                      style={{ marginTop: tokens.space[2], marginBottom: 0, fontSize: tokens.font.size.xs }}
                    >
                      {t(`${P}.gaps.answer`)}：{g.answer}
                    </Typography.Paragraph>
                  )}
                </div>
                {g.status === 'open' && (
                  <Space wrap>
                    <Button
                      type="primary"
                      disabled={kbs.length === 0}
                      onClick={() => setConverting(g)}
                      data-action="bot-gap-convert"
                    >
                      {t(`${P}.gaps.convert`)}
                    </Button>
                    <Button onClick={() => void ignore(g)} data-action="bot-gap-ignore">
                      {t(`${P}.gaps.ignore`)}
                    </Button>
                  </Space>
                )}
              </div>
            </Card>
          ))}
        </div>
      )}
      {converting && (
        <ConvertGapModal
          gap={converting}
          kbs={kbs}
          onClose={() => setConverting(undefined)}
          onDone={() => {
            setConverting(undefined)
            void refresh()
          }}
        />
      )}
    </div>
  )
}

function ConvertGapModal({
  gap,
  kbs,
  onClose,
  onDone,
}: {
  gap: BotGap
  kbs: readonly { id: string; name: string }[]
  onClose: () => void
  onDone: () => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const { busy, run, message } = useAction()
  const draft = botGapDraft(gap.question)
  const [form] = Form.useForm<{ kbId: string; title: string; text: string }>()
  const submit = async () => {
    const v = await form.validateFields()
    await run(async () => {
      await convertBotGap(client, { id: gap.id, kbId: v.kbId, title: v.title.trim(), text: v.text.trim() }, idem())
      void message.success(t(`${P}.gaps.converted`))
      onDone()
    })
  }
  return (
    <Modal
      open
      title={t(`${P}.gaps.convertTitle`)}
      onCancel={onClose}
      onOk={() => void submit()}
      okText={t(`${P}.gaps.convert`)}
      okButtonProps={{ loading: busy, 'data-action': 'bot-gap-convert-ok' } as never}
      destroyOnHidden
      width={600}
    >
      <Typography.Paragraph type="secondary">{t(`${P}.gaps.convertDesc`)}</Typography.Paragraph>
      <Form form={form} layout="vertical" initialValues={{ kbId: kbs.length === 1 ? kbs[0]?.id : undefined, ...draft }}>
        <Form.Item
          name="kbId"
          label={t(`${P}.gaps.convertKb`)}
          rules={[{ required: true, message: t(`${P}.gaps.convertKbPh`) }]}
        >
          <Select placeholder={t(`${P}.gaps.convertKbPh`)} options={kbs.map((k) => ({ value: k.id, label: k.name }))} />
        </Form.Item>
        <Form.Item name="title" label={t(`${P}.gaps.convertTitleLabel`)} rules={[{ required: true, whitespace: true }]}>
          <Input maxLength={200} />
        </Form.Item>
        <Form.Item
          name="text"
          label={t(`${P}.gaps.convertText`)}
          extra={t(`${P}.gaps.convertTextHelp`)}
          rules={[
            {
              validator: (_, v: string | undefined) =>
                (v ?? '').trim().replace(draft.text.trim(), '').trim() === ''
                  ? Promise.reject(new Error(t(`${P}.gaps.convertNeedAnswer`)))
                  : Promise.resolve(),
            },
          ]}
        >
          <Input.TextArea autoSize={{ minRows: 5, maxRows: 12 }} data-field="gap-text" />
        </Form.Item>
      </Form>
    </Modal>
  )
}

// ---- 用量 ----

export function UsagePanel({ botId }: { botId: string }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const [days, setDays] = useState<7 | 30>(7)
  const q = useQuery({
    queryKey: ['platform.bot.stats', botId, days],
    queryFn: ({ signal }) => getBotStats(client, botId, days, { signal }),
  })
  const rate = q.data ? answerRate(q.data.totals) : undefined
  return (
    <div data-zk="bot-usage">
      <Segmented
        value={days}
        onChange={(v) => setDays(v as 7 | 30)}
        options={[
          { value: 7, label: t(`${P}.usage.days7`) },
          { value: 30, label: t(`${P}.usage.days30`) },
        ]}
        style={{ marginBottom: tokens.space[4] }}
      />
      {q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <>
          <div
            style={{
              display: 'grid',
              gap: tokens.space[4],
              gridTemplateColumns: `repeat(auto-fill, minmax(min(100%, ${px(200)}), 1fr))`,
              marginBottom: tokens.space[4],
            }}
          >
            <KpiCard
              loading={q.isPending}
              title={t(`${P}.usage.questions`)}
              value={formatCount(q.data?.totals.questions ?? 0)}
            />
            <KpiCard
              loading={q.isPending}
              title={t(`${P}.usage.answerRate`)}
              value={rate === undefined ? '—' : `${rate}%`}
            />
            <KpiCard
              loading={q.isPending}
              title={t(`${P}.usage.feedback`)}
              value={`${q.data?.totals.up ?? 0} / ${q.data?.totals.down ?? 0}`}
              hint={t(`${P}.usage.feedbackValue`, { up: q.data?.totals.up ?? 0, down: q.data?.totals.down ?? 0 })}
            />
            <KpiCard
              loading={q.isPending}
              title={t(`${P}.usage.cost`)}
              value={formatMoney(q.data?.totals.cost ?? '0', 'CNY')}
              hint={t(`${P}.usage.calls`, { count: q.data?.totals.modelCalls ?? 0 })}
            />
          </div>
          {q.data && q.data.totals.questions === 0 ? (
            <EmptyState size="inline" illustration="inbox" title={t(`${P}.usage.empty`)} />
          ) : (
            <Card size="small" title={t(`${P}.usage.daily`)}>
              <Table
                size="small"
                rowKey="day"
                loading={q.isPending}
                pagination={false}
                scroll={{ x: 'max-content' }}
                dataSource={[...(q.data?.days ?? [])].reverse()}
                columns={[
                  { title: t(`${P}.usage.col.day`), dataIndex: 'day' },
                  { title: t(`${P}.usage.col.questions`), dataIndex: 'questions', align: 'right' },
                  { title: t(`${P}.usage.col.answered`), dataIndex: 'answered', align: 'right' },
                  { title: t(`${P}.usage.col.unanswered`), dataIndex: 'unanswered', align: 'right' },
                  { title: t(`${P}.usage.col.up`), dataIndex: 'up', align: 'right' },
                  { title: t(`${P}.usage.col.down`), dataIndex: 'down', align: 'right' },
                  {
                    title: t(`${P}.usage.col.cost`),
                    key: 'cost',
                    align: 'right',
                    render: (_: unknown, r: { cost: string }) => (
                      <span className="zk-tabular">{formatMoney(r.cost, 'CNY')}</span>
                    ),
                  },
                ]}
              />
            </Card>
          )}
        </>
      )}
    </div>
  )
}
