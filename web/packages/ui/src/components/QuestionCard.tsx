import { CheckCircleFilled, QuestionCircleOutlined } from '@ant-design/icons'
import { useTranslation } from '@zeokeel/i18n'
import { Button, Input } from 'antd'
import { useState } from 'react'
import { cssVar, hairline, px, tokens } from '../theme/index.ts'

/** AI 追问（ask_user，第 14.3.1 节）。 */
export interface Question {
  id: string
  text: string
  options?: readonly string[]
  multiple?: boolean
  allowOther?: boolean
}

/** 回答：问题 id → 选中的选项与自填文字。 */
export type Answers = Record<string, string[]>

export interface QuestionCardProps {
  questions: readonly Question[]
  onSubmit?: (answers: Answers) => void
  /** 已提交的回答：给出时折叠为摘要。 */
  answered?: Answers
  submitting?: boolean
  /** 只读（不是最新一轮）。 */
  disabled?: boolean
}

const OTHER = '\u0000other'

/** 答案是否完整：每题至少一个选项或非空的自填。 */
export function answersComplete(qs: readonly Question[], a: Answers): boolean {
  return qs.every((q) => (a[q.id] ?? []).some((v) => v.trim() !== ''))
}

/** AI 追问卡片：问题 + 选项芯片（单选 / 多选）+ "其他（自填）"；提交后折叠为摘要（第 12.10.4 节）。 */
export function QuestionCard({ questions, onSubmit, answered, submitting, disabled }: QuestionCardProps) {
  const { t } = useTranslation()
  const [picked, setPicked] = useState<Record<string, string[]>>({})
  const [other, setOther] = useState<Record<string, string>>({})
  const [editing, setEditing] = useState(false)
  const f = tokens.font

  const answers: Answers = Object.fromEntries(
    questions.map((q) => {
      const sel = (picked[q.id] ?? []).filter((v) => v !== OTHER)
      const o = (picked[q.id] ?? []).includes(OTHER) ? (other[q.id] ?? '').trim() : ''
      return [q.id, o ? [...sel, o] : sel]
    }),
  )

  const frame = {
    border: hairline(),
    borderRadius: tokens.radius.card,
    background: cssVar('color.bgContainer'),
    padding: tokens.space[4],
  }

  if (answered && !editing) {
    return (
      <div data-zk="question" data-state="answered" style={frame}>
        <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2], marginBottom: tokens.space[2] }}>
          <CheckCircleFilled style={{ color: cssVar('color.success') }} aria-hidden="true" />
          <span style={{ fontWeight: f.weight.medium }}>{t('zk.question.answered')}</span>
          {onSubmit && !disabled && (
            <Button size="small" type="link" style={{ marginLeft: 'auto' }} onClick={() => setEditing(true)}>
              {t('zk.question.edit')}
            </Button>
          )}
        </div>
        <dl style={{ margin: 0, display: 'grid', gap: tokens.space[1] }}>
          {questions.map((q) => (
            <div key={q.id} style={{ display: 'flex', gap: tokens.space[2], fontSize: f.size.base }}>
              <dt style={{ color: cssVar('color.textTertiary'), flex: 'none', maxWidth: '50%' }}>{q.text}</dt>
              <dd style={{ margin: 0, color: cssVar('color.text') }}>{(answered[q.id] ?? []).join('、') || '—'}</dd>
            </div>
          ))}
        </dl>
      </div>
    )
  }

  const choose = (q: Question, v: string) => {
    setPicked((p) => {
      const cur = p[q.id] ?? []
      const has = cur.includes(v)
      const next = q.multiple ? (has ? cur.filter((x) => x !== v) : [...cur, v]) : has ? [] : [v]
      return { ...p, [q.id]: next }
    })
  }

  return (
    <div data-zk="question" data-state="open" style={frame}>
      <div style={{ display: 'grid', gap: tokens.space[5] }}>
        {questions.map((q) => {
          const cur = picked[q.id] ?? []
          return (
            <fieldset key={q.id} style={{ border: 0, margin: 0, padding: 0, minWidth: 0 }} disabled={disabled}>
              <legend
                style={{
                  display: 'flex',
                  gap: tokens.space[2],
                  padding: 0,
                  marginBottom: tokens.space[3],
                  fontWeight: f.weight.medium,
                  lineHeight: px(f.lineHeight.base),
                  color: cssVar('color.text'),
                }}
              >
                <QuestionCircleOutlined style={{ color: cssVar('color.primary'), marginTop: 3 }} aria-hidden="true" />
                {q.text}
              </legend>
              <div
                role={q.multiple ? 'group' : 'radiogroup'}
                style={{ display: 'flex', flexWrap: 'wrap', gap: tokens.space[2] }}
              >
                {(q.options ?? []).map((o) => (
                  <button
                    key={o}
                    type="button"
                    className="zk-chip"
                    aria-pressed={cur.includes(o)}
                    onClick={() => choose(q, o)}
                  >
                    {o}
                  </button>
                ))}
                {(q.allowOther || !q.options?.length) && (
                  <button
                    type="button"
                    className="zk-chip"
                    aria-pressed={cur.includes(OTHER)}
                    onClick={() => choose(q, OTHER)}
                  >
                    {t('zk.question.other')}
                  </button>
                )}
              </div>
              {cur.includes(OTHER) && (
                <Input
                  autoFocus
                  style={{ marginTop: tokens.space[2], maxWidth: 480 }}
                  placeholder={t('zk.question.otherPlaceholder')}
                  value={other[q.id] ?? ''}
                  onChange={(e) => setOther((m) => ({ ...m, [q.id]: e.target.value }))}
                  aria-label={`${q.text} ${t('zk.question.other')}`}
                />
              )}
            </fieldset>
          )
        })}
      </div>
      {onSubmit && (
        <div style={{ display: 'flex', justifyContent: 'flex-end', marginTop: tokens.space[5] }}>
          <Button
            type="primary"
            disabled={disabled || !answersComplete(questions, answers)}
            loading={submitting}
            onClick={() => {
              onSubmit(answers)
              setEditing(false)
            }}
          >
            {t('zk.question.submit')}
          </Button>
        </div>
      )}
    </div>
  )
}
