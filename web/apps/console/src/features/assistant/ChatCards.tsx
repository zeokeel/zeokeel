// 对话卡片（第 21.3.4 节，ADR-275～277）：记录卡片、列表卡片、图表卡片（步骤摘要之后依次出现）与嵌入表单。
// 卡片内容以员工本人身份实时读取（@zeokeel/renderer 的 useRecordCard / useListCard），界面不出现记录 ID 与内部键。

import { RightOutlined } from '@ant-design/icons'
import { ApiError, answerAgentTask, assistantThread } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { SchemaForm } from '@zeokeel/jsonforms-antd'
import {
  AssistantChartCard,
  type CardNames,
  listCardHref,
  type RecordCardRow,
  useApiClient,
  useCardNames,
  useListCard,
  useRecordCard,
} from '@zeokeel/renderer'
import { cssVar, errorText, LinkButton, px, type StatusColor, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, Button, Skeleton } from 'antd'
import { type ReactNode, useState } from 'react'
import { Link } from 'react-router'
import { idem } from '../../shared/useAction.ts'
import { stepCards } from './chatCards.ts'
import type { ChatEntry } from './personalAssistant.ts'

type ThreadCard = assistantThread.ThreadCard
type ThreadForm = assistantThread.ThreadForm
const { toolTargetHref, FORM_DECLINED } = assistantThread

const STATUS_NAMES = new Set(['default', 'blue', 'green', 'orange', 'red', 'purple'])

function Shell({ zk, children, ...data }: { zk: string; children: ReactNode; [k: `data-${string}`]: string }) {
  return (
    <div
      data-zk={zk}
      {...data}
      style={{
        display: 'flex',
        flexDirection: 'column',
        gap: tokens.space[2],
        padding: `${px(tokens.space[3])} ${px(tokens.space[4])}`,
        borderRadius: tokens.radius.card,
        border: `solid ${cssVar('color.border')}`,
        borderWidth: 1,
        background: cssVar('color.bgContainer'),
        maxWidth: 640,
        minWidth: 0,
      }}
    >
      {children}
    </div>
  )
}

/** 卡片头："应用名 · 对象名"（+ 附加）。 */
function Eyebrow({ names, extra }: { names: CardNames; extra?: ReactNode }) {
  const label = [names.app, names.object].filter((x) => x !== '').join(' · ')
  return (
    <div
      data-zk="chat-card-eyebrow"
      style={{
        display: 'flex',
        alignItems: 'center',
        gap: tokens.space[2],
        fontSize: tokens.font.size.xs,
        color: cssVar('color.textTertiary'),
        minHeight: 22,
      }}
    >
      <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{label}</span>
      {extra}
    </div>
  )
}

function StateTag({ state }: { state: NonNullable<RecordCardRow['state']> }) {
  return state.color && STATUS_NAMES.has(state.color) ? (
    <StatusTag color={state.color as StatusColor}>{state.text}</StatusTag>
  ) : (
    <StatusTag value={state.value}>{state.text}</StatusTag>
  )
}

/** 记录卡片：应用 · 对象、标题、状态、3–5 个关键字段，"打开" 到记录详情（权限由目标页再校验）。 */
export function RecordChatCard({ card, onNavigate }: { card: ThreadCard; onNavigate?: () => void }) {
  const { t } = useTranslation()
  const app = card.app ?? ''
  const object = card.object ?? ''
  const recordId = card.recordId ?? ''
  const { status, names, row } = useRecordCard(app, object, recordId, 5)
  const verb = card.verb === 'create' || card.verb === 'update' || card.verb === 'transition' ? card.verb : undefined
  const href = toolTargetHref({ app, object, recordId })
  return (
    <Shell zk="chat-record-card" data-status={status}>
      <Eyebrow
        names={names}
        extra={
          verb && (
            <StatusTag tone={verb === 'create' ? 'success' : 'processing'}>{t(`chatCards.verb.${verb}`)}</StatusTag>
          )
        }
      />
      {status === 'loading' ? (
        <Skeleton active title={{ width: '40%' }} paragraph={{ rows: 1 }} />
      ) : status === 'missing' || !row ? (
        <span data-zk="chat-card-unavailable" style={{ color: cssVar('color.textSecondary') }}>
          {t('chatCards.unavailable')}
        </span>
      ) : (
        <>
          <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2], minWidth: 0 }}>
            <span
              data-zk="chat-record-title"
              style={{
                fontWeight: tokens.font.weight.semibold,
                fontSize: tokens.font.size.md,
                color: cssVar('color.text'),
                overflow: 'hidden',
                textOverflow: 'ellipsis',
                whiteSpace: 'nowrap',
              }}
            >
              {row.title || names.object}
            </span>
            {row.state && <StateTag state={row.state} />}
          </div>
          {row.fields.length > 0 && (
            <dl
              data-zk="chat-record-fields"
              style={{
                margin: 0,
                display: 'grid',
                gridTemplateColumns: `repeat(auto-fill, minmax(${px(160)}, 1fr))`,
                gap: `${px(tokens.space[1])} ${px(tokens.space[4])}`,
              }}
            >
              {row.fields.map((f) => (
                <div key={f.name} style={{ minWidth: 0 }}>
                  <dt style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textTertiary') }}>{f.title}</dt>
                  <dd
                    className="zk-tabular"
                    style={{
                      margin: 0,
                      color: cssVar('color.text'),
                      overflow: 'hidden',
                      textOverflow: 'ellipsis',
                      whiteSpace: 'nowrap',
                    }}
                    title={f.text}
                  >
                    {f.text}
                  </dd>
                </div>
              ))}
            </dl>
          )}
        </>
      )}
      {status !== 'missing' && (
        <div>
          <LinkButton to={href} onClick={onNavigate} data-action="chat-card-open" size="small">
            {t('chatCards.open')}
          </LinkButton>
        </div>
      )}
    </Shell>
  )
}

/** 列表卡片：共 N 条，前 5 条每行 "标题 · 关键字段 · 状态"，点行到详情；"在应用中查看全部" 带查询条件。 */
export function ListChatCard({ card, onNavigate }: { card: ThreadCard; onNavigate?: () => void }) {
  const { t } = useTranslation()
  const app = card.app ?? ''
  const object = card.object ?? ''
  const ids = card.recordIds ?? []
  const { status, names, rows } = useListCard(app, object, ids, 2)
  const count = card.count ?? ids.length
  const total = card.hasMore ? t('chatCards.listMore', { count }) : t('chatCards.listTotal', { count })
  return (
    <Shell zk="chat-list-card" data-status={status} data-count={String(count)}>
      <Eyebrow names={names} extra={<span data-zk="chat-list-total">· {total}</span>} />
      {count === 0 ? (
        <span style={{ color: cssVar('color.textSecondary') }}>{t('chatCards.listEmpty')}</span>
      ) : status === 'loading' ? (
        <Skeleton active title={false} paragraph={{ rows: Math.min(ids.length, 3) }} />
      ) : status === 'missing' ? (
        <span data-zk="chat-card-unavailable" style={{ color: cssVar('color.textSecondary') }}>
          {t('chatCards.listUnavailable')}
        </span>
      ) : (
        <ul style={{ listStyle: 'none', margin: 0, padding: 0, display: 'flex', flexDirection: 'column' }}>
          {rows.map((r) => (
            <li key={r.id}>
              <Link
                to={toolTargetHref({ app, object, recordId: r.id })}
                onClick={onNavigate}
                data-action="chat-list-row"
                className="zk-ai-row"
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  gap: tokens.space[2],
                  padding: `${px(tokens.space[1])} ${px(tokens.space[2])}`,
                  marginInline: -tokens.space[2],
                  color: cssVar('color.text'),
                  minWidth: 0,
                }}
              >
                <span
                  style={{
                    fontWeight: tokens.font.weight.medium,
                    overflow: 'hidden',
                    textOverflow: 'ellipsis',
                    whiteSpace: 'nowrap',
                    flexShrink: 1,
                  }}
                >
                  {r.title || names.object}
                </span>
                {r.fields.length > 0 && (
                  <span
                    style={{
                      color: cssVar('color.textSecondary'),
                      fontSize: tokens.font.size.xs,
                      overflow: 'hidden',
                      textOverflow: 'ellipsis',
                      whiteSpace: 'nowrap',
                      flex: 1,
                      minWidth: 0,
                    }}
                  >
                    {r.fields.map((f) => f.text).join(' · ')}
                  </span>
                )}
                {r.state && <StateTag state={r.state} />}
                <RightOutlined aria-hidden="true" style={{ color: cssVar('color.textTertiary'), fontSize: 10 }} />
              </Link>
            </li>
          ))}
        </ul>
      )}
      {(count > 0 || card.filter !== undefined) && (
        <div>
          <Link
            to={listCardHref(app, object, card.filter)}
            onClick={onNavigate}
            data-action="chat-list-view-all"
            style={{ color: cssVar('color.primary'), fontSize: tokens.font.size.base }}
          >
            {t('chatCards.viewAll')}
          </Link>
        </div>
      )}
    </Shell>
  )
}

/** 图表卡片：与站点仪表盘同一组件；头部为 "应用 · 对象"（聚合）或助理给的标题。 */
export function ChartChatCard({ card }: { card: ThreadCard }) {
  const chart = card.chart
  if (!chart) return null
  return (
    <Shell zk="chat-chart-card" data-source={chart.source}>
      <AssistantChartCard
        chart={chart}
        {...(card.app ? { app: card.app } : {})}
        {...(card.object ? { object: card.object } : {})}
        header={chart.source === 'model' ? <ChartTitle title={chart.title ?? ''} /> : <AggregateHeader card={card} />}
      />
    </Shell>
  )
}

function ChartTitle({ title }: { title: string }) {
  return (
    <span data-zk="chat-chart-title" style={{ fontWeight: tokens.font.weight.semibold, color: cssVar('color.text') }}>
      {title}
    </span>
  )
}

function AggregateHeader({ card }: { card: ThreadCard }) {
  const names = useCardNames(card.app ?? '', card.object ?? '')
  return <Eyebrow names={names} />
}

/** 一组步骤之后的卡片。 */
export function StepCards({ steps, onNavigate }: { steps: ChatEntry[]; onNavigate?: () => void }) {
  const cards = stepCards(steps)
  if (cards.length === 0) return null
  const nav = onNavigate ? { onNavigate } : {}
  return (
    <div data-zk="chat-cards" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
      {cards.map(({ key, card }) =>
        card.type === 'record' ? (
          <RecordChatCard key={key} card={card} {...nav} />
        ) : card.type === 'list' ? (
          <ListChatCard key={key} card={card} {...nav} />
        ) : (
          <ChartChatCard key={key} card={card} />
        ),
      )}
    </div>
  )
}

// ---------- 嵌入表单（present_form，ADR-277） ----------

/** 表单卡：与应用表单同一组件；"提交" 即回答（任务继续），"不填了" 回答 {declined: true}。 */
export function FormChatCard({
  entry,
  onAnswered,
}: {
  entry: ChatEntry
  onAnswered?: (entryId: string | undefined, summary: string) => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const form = entry.form as ThreadForm
  const [data, setData] = useState<Record<string, unknown>>(() => ({ ...(form.values ?? {}) }))
  const [errors, setErrors] = useState<unknown[]>([])
  const [touched, setTouched] = useState(false)
  const [busy, setBusy] = useState<'submit' | 'decline' | null>(null)
  const [failure, setFailure] = useState<{ conflict: boolean; error?: unknown } | null>(null)
  const [done, setDone] = useState<string | undefined>(undefined)
  const summary = entry.answerSummary ?? done
  if (entry.answered || summary !== undefined) {
    return (
      <div
        data-zk="chat-form-card"
        data-answered="true"
        style={{
          display: 'flex',
          flexWrap: 'wrap',
          alignItems: 'center',
          gap: tokens.space[2],
          padding: `${px(tokens.space[2])} ${px(tokens.space[3])}`,
          borderRadius: tokens.radius.control,
          border: `solid ${cssVar('color.border')}`,
          borderWidth: 1,
          background: cssVar('color.bgLayout'),
          maxWidth: 640,
        }}
      >
        <StatusTag tone="success">{t('chatCards.form.submitted')}</StatusTag>
        <span style={{ fontWeight: tokens.font.weight.medium }}>{form.title}</span>
        {summary && <span style={{ color: cssVar('color.textSecondary') }}>{summary}</span>}
      </div>
    )
  }
  const send = async (kind: 'submit' | 'decline') => {
    setTouched(true)
    if (kind === 'submit' && errors.length > 0) return
    setBusy(kind)
    setFailure(null)
    try {
      const value = kind === 'decline' ? FORM_DECLINED : data
      await answerAgentTask(client, entry.taskId, { [form.id]: value }, idem())
      const text = kind === 'decline' ? t('chatCards.form.declined') : assistantThread.formAnswerSummary(form, data)
      setDone(text)
      onAnswered?.(entry.id, text)
    } catch (e) {
      setFailure({ conflict: e instanceof ApiError && e.code === 'conflict', error: e })
    } finally {
      setBusy(null)
    }
  }
  return (
    <Shell zk="chat-form-card" data-form={form.id}>
      <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[1] }}>
        <span
          data-zk="chat-form-title"
          style={{
            fontWeight: tokens.font.weight.semibold,
            fontSize: tokens.font.size.md,
            color: cssVar('color.text'),
          }}
        >
          {form.title}
        </span>
        {form.description && <span style={{ color: cssVar('color.textSecondary') }}>{form.description}</span>}
        {form.capabilityTitle && (
          <span style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textTertiary') }}>
            {t('chatCards.form.forAction', { title: form.capabilityTitle })}
          </span>
        )}
      </div>
      <SchemaForm
        schema={form.schema}
        data={data}
        config={{ object: '', mode: 'create' }}
        validationMode={touched ? 'ValidateAndShow' : 'ValidateAndHide'}
        onChange={(d, errs) => {
          setData(d)
          setErrors(errs)
        }}
      />
      {touched && errors.length > 0 && (
        <Alert type="warning" showIcon data-zk="chat-form-required" title={t('chatCards.form.required')} />
      )}
      {failure && (
        <Alert
          type="error"
          showIcon
          data-zk="chat-form-error"
          title={
            failure.conflict
              ? t('chatCards.form.expired')
              : t('chatCards.form.failed', { reason: errorText(t, failure.error) })
          }
        />
      )}
      <div style={{ display: 'flex', gap: tokens.space[2], flexWrap: 'wrap' }}>
        <Button
          type="primary"
          data-action="chat-form-submit"
          loading={busy === 'submit'}
          disabled={busy !== null && busy !== 'submit'}
          onClick={() => void send('submit')}
        >
          {form.submitLabel ?? t('chatCards.form.submit')}
        </Button>
        <Button
          data-action="chat-form-decline"
          loading={busy === 'decline'}
          disabled={busy !== null && busy !== 'decline'}
          onClick={() => void send('decline')}
        >
          {t('chatCards.form.decline')}
        </Button>
      </div>
    </Shell>
  )
}
