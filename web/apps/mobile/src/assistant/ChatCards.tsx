// 手机端对话卡片（第 21.3.4 节，ADR-275～278，简化布局）：记录卡片 "对象 · 标题 + 2 个字段 + 打开"、列表卡片前 3 条、
// 图表卡片（懒加载，高 200）、表单卡片（单列，与手机端应用表单同一组件）。内容以员工本人身份读取，不显示 ID。
import { ApiError, answerAgentTask, assistantThread } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { createAjv } from '@zeokeel/jsonforms-antd'
import {
  type CardNames,
  defaultUiSchema,
  listCardHref,
  type ObjectSchema,
  useApiClient,
  useCardNames,
  useListCard,
  useRecordCard,
} from '@zeokeel/renderer'
import { errorText, StatusTag } from '@zeokeel/ui'
import { Button } from 'antd-mobile'
import { lazy, Suspense, useMemo, useState } from 'react'
import { useNavigate } from 'react-router'
import { idem } from '../client.ts'
import { formErrors, MobileForm } from '../form/MobileForm.tsx'

type ThreadCard = assistantThread.ThreadCard
type ThreadForm = assistantThread.ThreadForm
type ChatEntry = assistantThread.ChatEntry
const { toolTargetHref, FORM_DECLINED, formAnswerSummary } = assistantThread

const MobileChartCard = lazy(() => import('./MobileChartCard.tsx'))
const ajv = createAjv()

function eyebrow(n: CardNames): string {
  return [n.app, n.object].filter((x) => x !== '').join(' · ')
}

function RecordCard({ card }: { card: ThreadCard }) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const app = card.app ?? ''
  const object = card.object ?? ''
  const recordId = card.recordId ?? ''
  const { status, names, row } = useRecordCard(app, object, recordId, 2)
  return (
    <div className="m-assistant-card" data-zk="m-record-card" data-status={status}>
      <span className="m-assistant-note">{eyebrow(names)}</span>
      {status === 'loading' ? (
        <span className="m-assistant-note">{t('chatCards.loading')}</span>
      ) : status === 'missing' || !row ? (
        <span className="m-assistant-note">{t('chatCards.unavailable')}</span>
      ) : (
        <>
          <strong>
            {row.title || names.object} {row.state && <StatusTag value={row.state.value}>{row.state.text}</StatusTag>}
          </strong>
          {row.fields.length > 0 && (
            <span className="m-assistant-note">{row.fields.map((f) => `${f.title}：${f.text}`).join(' · ')}</span>
          )}
          <Button
            size="small"
            data-action="m-card-open"
            onClick={() => navigate(toolTargetHref({ app, object, recordId }))}
          >
            {t('chatCards.open')}
          </Button>
        </>
      )}
    </div>
  )
}

function ListCard({ card }: { card: ThreadCard }) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const app = card.app ?? ''
  const object = card.object ?? ''
  const ids = (card.recordIds ?? []).slice(0, 3)
  const { status, names, rows } = useListCard(app, object, ids, 1)
  const count = card.count ?? ids.length
  return (
    <div className="m-assistant-card" data-zk="m-list-card" data-status={status}>
      <span className="m-assistant-note">
        {eyebrow(names)} · {card.hasMore ? t('chatCards.listMore', { count }) : t('chatCards.listTotal', { count })}
      </span>
      {count === 0 ? (
        <span className="m-assistant-note">{t('chatCards.listEmpty')}</span>
      ) : status === 'missing' ? (
        <span className="m-assistant-note">{t('chatCards.listUnavailable')}</span>
      ) : (
        rows.map((r) => (
          <button
            type="button"
            key={r.id}
            className="m-assistant-list-row"
            data-action="m-list-row"
            onClick={() => navigate(toolTargetHref({ app, object, recordId: r.id }))}
          >
            <span>{r.title || names.object}</span>
            {r.state && <StatusTag value={r.state.value}>{r.state.text}</StatusTag>}
          </button>
        ))
      )}
      {count > 0 && (
        <Button size="small" fill="none" color="primary" onClick={() => navigate(listCardHref(app, object))}>
          {t('chatCards.viewAll')}
        </Button>
      )}
    </div>
  )
}

function ChartCard({ card }: { card: ThreadCard }) {
  const { t } = useTranslation()
  const names = useCardNames(card.app ?? '', card.object ?? '')
  const chart = card.chart
  if (!chart) return null
  const header =
    chart.source === 'model' ? (
      <strong>{chart.title}</strong>
    ) : (
      <span className="m-assistant-note">{eyebrow(names)}</span>
    )
  return (
    <div className="m-assistant-card" data-zk="m-chart-card">
      <Suspense fallback={<span className="m-assistant-note">{t('chatCards.loading')}</span>}>
        <MobileChartCard
          chart={chart}
          {...(card.app ? { app: card.app } : {})}
          {...(card.object ? { object: card.object } : {})}
          header={header}
        />
      </Suspense>
    </div>
  )
}

/** 成功步骤给出的卡片（记录 / 列表 / 图表）。 */
export function MobileStepCard({ entry }: { entry: ChatEntry }) {
  const c = entry.card
  if (entry.toolStatus !== 'ok' || !c) return null
  if (c.type === 'record' && c.app && c.object && c.recordId) return <RecordCard card={c} />
  if (c.type === 'list' && c.app && c.object) return <ListCard card={c} />
  if (c.type === 'chart' && c.chart) return <ChartCard card={c} />
  return null
}

/** 嵌入表单（present_form）：单列表单，"提交" 即回答，"不填了" 回答 {declined: true}。 */
export function MobileFormCard({ entry, onAnswered }: { entry: ChatEntry; onAnswered: (summary: string) => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const form = entry.form as ThreadForm
  const schema = form.schema as unknown as ObjectSchema
  const ui = useMemo(() => defaultUiSchema(schema), [schema])
  const [values, setValues] = useState<Record<string, unknown>>(() => ({ ...(form.values ?? {}) }))
  const [submitted, setSubmitted] = useState(false)
  const [busy, setBusy] = useState<'submit' | 'decline' | null>(null)
  const [error, setError] = useState<string | null>(null)
  if (entry.answered) {
    return (
      <div className="m-assistant-card" data-zk="m-form-card" data-answered="true">
        <span>
          <StatusTag tone="success">{t('chatCards.form.submitted')}</StatusTag> {form.title}
        </span>
        {entry.answerSummary && <span className="m-assistant-note">{entry.answerSummary}</span>}
      </div>
    )
  }
  const send = async (kind: 'submit' | 'decline') => {
    if (kind === 'submit') {
      setSubmitted(true)
      if (formErrors(ajv, schema, values).length > 0) return
    }
    setBusy(kind)
    setError(null)
    try {
      await answerAgentTask(client, entry.taskId, { [form.id]: kind === 'decline' ? FORM_DECLINED : values }, idem())
      const summary = kind === 'decline' ? t('chatCards.form.declined') : formAnswerSummary(form, values)
      onAnswered(summary)
    } catch (e) {
      setError(
        e instanceof ApiError && e.code === 'conflict'
          ? t('chatCards.form.expired')
          : t('chatCards.form.failed', { reason: errorText(t, e) }),
      )
    } finally {
      setBusy(null)
    }
  }
  return (
    <div className="m-assistant-card" data-zk="m-form-card" data-form={form.id}>
      <strong>{form.title}</strong>
      {form.description && <span className="m-assistant-note">{form.description}</span>}
      <MobileForm
        schema={schema}
        uischema={ui}
        data={values}
        onChange={setValues}
        ajv={ajv}
        object=""
        showErrors={submitted}
      />
      {error && (
        <div role="alert" className="m-assistant-error">
          {error}
        </div>
      )}
      <Button
        color="primary"
        data-action="m-form-submit"
        loading={busy === 'submit'}
        disabled={busy === 'decline'}
        onClick={() => void send('submit')}
      >
        {form.submitLabel ?? t('chatCards.form.submit')}
      </Button>
      <Button
        data-action="m-form-decline"
        loading={busy === 'decline'}
        disabled={busy === 'submit'}
        onClick={() => void send('decline')}
      >
        {t('chatCards.form.decline')}
      </Button>
    </div>
  )
}
