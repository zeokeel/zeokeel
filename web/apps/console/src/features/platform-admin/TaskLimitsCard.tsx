// "AI 模型" 页 "单个任务的上限（高级）"（第 20.3.7 节，ADR-307～310）：只有平台管理员可见，员工侧不出现。

import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { ErrorState, tokens } from '@zeokeel/ui'
import { Button, Card, InputNumber, Skeleton, Typography } from 'antd'
import { useEffect, useState } from 'react'
import { idem, useAction } from '../../shared/useAction.ts'
import {
  getTaskLimits,
  saveTaskLimits,
  TASK_LIMIT_KEYS,
  TASK_LIMIT_RANGES,
  TASK_LIMITS_QUERY_KEY,
  type TaskLimitField,
  type TaskLimitsForm,
  taskLimitsErrors,
  taskLimitsFrom,
} from './taskLimits.ts'

const FIELDS: readonly TaskLimitField[] = ['maxCost', 'maxMinutes', 'loopRepeat', 'errorRepeat']

export interface TaskLimitsViewProps {
  form: TaskLimitsForm
  errors: readonly TaskLimitField[]
  dirty: boolean
  busy: boolean
  onChange: (field: TaskLimitField, value: number) => void
  onSave: () => void
}

export function TaskLimitsView({ form, errors, dirty, busy, onChange, onSave }: TaskLimitsViewProps) {
  const { t } = useTranslation()
  return (
    <div data-zk="task-limits" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}>
      <Typography.Paragraph type="secondary" style={{ margin: 0 }}>
        {t('taskLimits.intro')}
      </Typography.Paragraph>
      {FIELDS.map((f) => (
        <div key={f} style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[1] }}>
          <span>{t(`taskLimits.${f}`)}</span>
          <InputNumber
            data-field={TASK_LIMIT_KEYS[f]}
            aria-label={t(`taskLimits.${f}`)}
            min={TASK_LIMIT_RANGES[f].min}
            max={TASK_LIMIT_RANGES[f].max}
            precision={f === 'maxCost' ? 2 : 0}
            status={errors.includes(f) ? 'error' : undefined}
            style={{ width: tokens.control.width.lg, maxWidth: '100%' }}
            value={form[f]}
            onChange={(n) => onChange(f, typeof n === 'number' ? n : Number.NaN)}
          />
          <Typography.Text type={errors.includes(f) ? 'danger' : 'secondary'} style={{ fontSize: tokens.font.size.xs }}>
            {errors.includes(f) ? t('taskLimits.invalid') : t(`taskLimits.${f}Hint`)}
          </Typography.Text>
        </div>
      ))}
      <div>
        <Button
          type="primary"
          data-action="task-limits-save"
          disabled={!dirty || errors.length > 0}
          loading={busy}
          onClick={onSave}
        >
          {t('taskLimits.save')}
        </Button>
      </div>
    </div>
  )
}

export function TaskLimitsCard() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { run, busy, message } = useAction()
  const q = useQuery({ queryKey: TASK_LIMITS_QUERY_KEY, queryFn: ({ signal }) => getTaskLimits(client, { signal }) })
  const saved = taskLimitsFrom(q.data?.settings)
  const [form, setForm] = useState<TaskLimitsForm>(saved)
  const savedKey = JSON.stringify(saved)
  // 只在已保存的值变化时重置表单
  useEffect(() => setForm(JSON.parse(savedKey) as TaskLimitsForm), [savedKey])
  const dirty = JSON.stringify(form) !== savedKey
  const save = () =>
    void run(async () => {
      await saveTaskLimits(client, form, idem())
      void message.success(t('taskLimits.saved'))
      void qc.invalidateQueries({ queryKey: TASK_LIMITS_QUERY_KEY })
    })
  return (
    <Card data-zk="task-limits-card" title={t('taskLimits.title')}>
      {q.isPending ? (
        <Skeleton active title={false} paragraph={{ rows: 3 }} />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <TaskLimitsView
          form={form}
          errors={taskLimitsErrors(form)}
          dirty={dirty}
          busy={busy}
          onChange={(f, v) => setForm((cur) => ({ ...cur, [f]: v }))}
          onSave={save}
        />
      )}
    </Card>
  )
}
