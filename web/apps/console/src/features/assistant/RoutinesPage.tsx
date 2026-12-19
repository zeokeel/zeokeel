// /assistant/routines「定时任务」（第 21.13.4 节，ADR-252～255；事件触发 21.13.2，ADR-284～286）：员工的定时任务列表、
// 新建 / 编辑抽屉（触发方式 "按时间 / 当发生某事时"；按时间为业务化频率 + 实时预览下次运行）、
// 立即运行、暂停 / 恢复、删除、运行记录（结果摘要、失败原因、打开对话）。

import { ClockCircleOutlined, PlusOutlined } from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  ApiError,
  createRoutine,
  deleteRoutine,
  getRoutine,
  listRoutines,
  previewRoutine,
  type Routine,
  type RoutineLimits,
  type RoutineRun,
  type RoutineSchedule,
  runRoutineNow,
  setRoutineEnabled,
  updateRoutine,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import {
  browserTimeZone,
  cssVar,
  EmptyState,
  ErrorState,
  errorText,
  markdownPlainText,
  PageHeader,
  px,
  RowActions,
  StatusTag,
  tokens,
} from '@zeokeel/ui'
import {
  Alert,
  App,
  Button,
  Card,
  Checkbox,
  Drawer,
  Form,
  Input,
  Radio,
  Select,
  Skeleton,
  Switch,
  Table,
  Typography,
} from 'antd'
import { useDeferredValue, useState } from 'react'
import { Link } from 'react-router'
import { useDateTime } from '../../shared/datetime.ts'
import { idem } from '../../shared/useAction.ts'
import { RoutineTriggerFields, useTriggerMeta } from './RoutineTriggerFields.tsx'
import {
  formFromSchedule,
  intervalOptions,
  ROUTINE_PRESETS,
  ROUTINES_KEY,
  type RoutinePreset,
  routineKey,
  routineState,
  runStatusTone,
  SCHEDULE_KINDS,
  type ScheduleForm,
  scheduleFromForm,
  validateRoutineForm,
} from './routines.ts'
import { type TriggerForm, triggerFormFrom, triggerFromForm, validateTriggerForm } from './routineTrigger.ts'

const WEEKDAYS = [1, 2, 3, 4, 5, 6, 7]
const MONTH_DAYS = Array.from({ length: 31 }, (_, i) => i + 1)

/** 定时任务状态标签。 */
export function RoutineStateTag({ routine }: { routine: Pick<Routine, 'enabled' | 'adminPaused'> }) {
  const { t } = useTranslation()
  const s = routineState(routine)
  const tone = s === 'active' ? 'success' : s === 'adminPaused' ? 'error' : 'neutral'
  return <StatusTag tone={tone} dot label={t(`assistantRoutines.state.${s}`)} data-zk="routine-state" data-state={s} />
}

/** 一次运行的结果标签。 */
export function RoutineRunTag({ run }: { run: Pick<RoutineRun, 'status'> }) {
  const { t } = useTranslation()
  return (
    <StatusTag
      tone={runStatusTone(run.status)}
      label={t(`assistantRoutines.runs.status.${run.status}`)}
      data-run={run.status}
    />
  )
}

/** 记录 / 待办触发（没有计划时间，不能手动运行）。 */
function isEventRoutine(r: Pick<Routine, 'trigger'>): boolean {
  return r.trigger?.kind === 'record' || r.trigger?.kind === 'todo'
}

/** 间隔显示：整小时按小时，否则按分钟。 */
function intervalUnit(m: number): { key: 'hours' | 'minutes'; count: number } {
  return m >= 60 && m % 60 === 0 ? { key: 'hours', count: m / 60 } : { key: 'minutes', count: m }
}

export interface RoutineEditorProps {
  open: boolean
  routine?: Routine
  preset?: RoutinePreset
  limits?: RoutineLimits
  defaultTimezone?: string
  onClose: () => void
  onSaved: (r: Routine, created: boolean) => void
}

/** 新建 / 编辑抽屉：名称、要做的事、频率（每天 / 每个工作日 / 每周 / 每月 / 每隔一段时间）+ 时间、时区；实时显示接下来 3 次运行时间。 */
export function RoutineEditor({
  open,
  routine,
  preset,
  limits,
  defaultTimezone,
  onClose,
  onSaved,
}: RoutineEditorProps) {
  const { t } = useTranslation()
  const client = useApiClient()
  const { message } = App.useApp()
  const dt = useDateTime()
  const presetName = preset ? t(`assistantRoutines.presets.${preset.key}.name`) : ''
  const presetInstruction = preset ? t(`assistantRoutines.presets.${preset.key}.instruction`) : ''
  const [name, setName] = useState(routine?.name ?? presetName)
  const [instruction, setInstruction] = useState(routine?.instruction ?? presetInstruction)
  const [form, setForm] = useState<ScheduleForm>(formFromSchedule(routine?.schedule ?? preset?.schedule))
  const [tz, setTz] = useState(routine?.timezone ?? defaultTimezone ?? '')
  const [trig, setTrig] = useState<TriggerForm>(() => triggerFormFrom(routine))
  const meta = useTriggerMeta(trig)
  const filterUnsupported = !!routine?.trigger?.filter && triggerFormFrom(routine).conditions.length === 0
  const isEvent = trig.mode === 'event'

  const [touched, setTouched] = useState(false)
  const [saving, setSaving] = useState(false)
  const minInterval = limits?.minIntervalMinutes ?? 15
  const errors = [
    ...validateRoutineForm(name, instruction, isEvent ? { ...form, kind: 'daily' } : form).filter(
      (k) => !isEvent || trig.eventKind === 'date' || k !== 'time',
    ),
    ...validateTriggerForm(trig),
  ]
  const schedule: RoutineSchedule = scheduleFromForm(form)
  const scheduleKey = useDeferredValue(JSON.stringify(schedule))
  const scheduleOk = !errors.includes('weekdays') && !errors.includes('time')
  const preview = useQuery({
    queryKey: ['platform.agent.routine.preview', scheduleKey, tz],
    queryFn: ({ signal }) =>
      previewRoutine(client, JSON.parse(scheduleKey) as RoutineSchedule, tz || undefined, { signal }),
    enabled: open && scheduleOk && !isEvent,
    retry: false,
    staleTime: 30_000,
  })
  const set = (patch: Partial<ScheduleForm>) => setForm((f) => ({ ...f, ...patch }))
  const tzOptions = Array.from(
    new Set([tz, defaultTimezone, browserTimeZone(), 'Asia/Shanghai', 'UTC'].filter(Boolean) as string[]),
  )

  const save = async () => {
    setTouched(true)
    if (errors.length > 0) return
    setSaving(true)
    try {
      const base = { name: name.trim(), instruction: instruction.trim(), ...(tz ? { timezone: tz } : {}) }
      const trigger = triggerFromForm(trig, { ...meta, opLabel: (op) => t(`view.op.${op}`) })
      // 原条件无法还原为条件行且员工没有重新设置时，保留原条件（ADR-286）
      if (trigger && filterUnsupported && trig.conditions.length === 0 && routine?.trigger?.filter) {
        trigger.filter = routine.trigger.filter
      }
      const input = trigger
        ? {
            ...base,
            trigger,
            perRecordDaily: trig.perRecordDaily,
            ...(trigger.kind === 'date' ? { schedule: { kind: 'daily' as const, time: form.time } } : {}),
          }
        : {
            ...base,
            schedule,
            // 从 "当发生某事时" 改回按时间
            ...(routine?.trigger && routine.trigger.kind !== 'schedule'
              ? { trigger: { kind: 'schedule' as const } }
              : {}),
          }
      const saved = routine
        ? await updateRoutine(client, routine.id, input, idem())
        : await createRoutine(client, input, idem())
      onSaved(saved, !routine)
    } catch (e) {
      void message.error(errorText(t, e))
    } finally {
      setSaving(false)
    }
  }

  const fieldErr = (k: string, label: string) =>
    touched && errors.includes(k)
      ? { validateStatus: 'error' as const, help: t('assistantRoutines.editor.required', { field: label }) }
      : {}

  return (
    <Drawer
      open={open}
      onClose={onClose}
      title={t(routine ? 'assistantRoutines.editor.editTitle' : 'assistantRoutines.editor.createTitle')}
      size={520}
      destroyOnHidden
      data-zk="routine-editor"
      footer={
        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: tokens.space[2] }}>
          <Button onClick={onClose}>{t('assistantRoutines.editor.cancel')}</Button>
          <Button type="primary" loading={saving} onClick={() => void save()} data-action="routine-save">
            {t(routine ? 'assistantRoutines.editor.save' : 'assistantRoutines.editor.create')}
          </Button>
        </div>
      }
    >
      <Form layout="vertical" requiredMark={false}>
        <Form.Item label={t('assistantRoutines.editor.name')} {...fieldErr('name', t('assistantRoutines.editor.name'))}>
          <Input
            value={name}
            maxLength={60}
            placeholder={t('assistantRoutines.editor.namePlaceholder')}
            onChange={(e) => setName(e.target.value)}
            data-field="routine-name"
          />
        </Form.Item>
        <Form.Item
          label={t('assistantRoutines.editor.instruction')}
          extra={t('assistantRoutines.editor.instructionHint')}
          {...fieldErr('instruction', t('assistantRoutines.editor.instruction'))}
        >
          <Input.TextArea
            value={instruction}
            maxLength={2000}
            autoSize={{ minRows: 3, maxRows: 8 }}
            placeholder={t('assistantRoutines.editor.instructionPlaceholder')}
            onChange={(e) => setInstruction(e.target.value)}
            data-field="routine-instruction"
          />
        </Form.Item>
        <Form.Item label={t('assistantRoutines.trigger.label')}>
          <Radio.Group
            value={trig.mode}
            optionType="button"
            buttonStyle="solid"
            onChange={(e) => setTrig((f) => ({ ...f, mode: e.target.value }))}
            data-field="routine-trigger-mode"
          >
            <Radio.Button value="schedule" data-mode="schedule">
              {t('assistantRoutines.trigger.mode.schedule')}
            </Radio.Button>
            <Radio.Button value="event" data-mode="event">
              {t('assistantRoutines.trigger.mode.event')}
            </Radio.Button>
          </Radio.Group>
        </Form.Item>
        {isEvent ? (
          <RoutineTriggerFields
            form={trig}
            meta={meta}
            errors={errors}
            touched={touched}
            time={form.time}
            onTime={(time) => set({ time })}
            filterUnsupported={filterUnsupported}
            onChange={(p) => setTrig((f) => ({ ...f, ...p }))}
          />
        ) : (
          <>
            <Form.Item
              label={t('assistantRoutines.editor.frequency')}
              extra={form.kind === 'workdays' ? t('assistantRoutines.editor.workdaysHint') : undefined}
            >
              <Radio.Group
                value={form.kind}
                optionType="button"
                onChange={(e) => set({ kind: e.target.value })}
                data-field="routine-kind"
                style={{ display: 'flex', flexWrap: 'wrap', gap: tokens.space[1] }}
              >
                {SCHEDULE_KINDS.map((k) => (
                  <Radio.Button key={k} value={k} data-kind={k}>
                    {t(`assistantRoutines.editor.kind.${k}`)}
                  </Radio.Button>
                ))}
              </Radio.Group>
            </Form.Item>
            {form.kind === 'weekly' && (
              <Form.Item
                label={t('assistantRoutines.editor.weekdays')}
                {...(touched && errors.includes('weekdays')
                  ? { validateStatus: 'error' as const, help: t('assistantRoutines.editor.weekdaysRequired') }
                  : {})}
              >
                <Checkbox.Group
                  value={form.weekdays}
                  onChange={(v) => set({ weekdays: v as number[] })}
                  options={WEEKDAYS.map((d) => ({ value: d, label: t(`assistantRoutines.weekday.${d}`) }))}
                  data-field="routine-weekdays"
                />
              </Form.Item>
            )}
            {form.kind === 'monthly' && (
              <Form.Item
                label={t('assistantRoutines.editor.monthDay')}
                extra={form.monthDay > 28 ? t('assistantRoutines.editor.monthDayHint') : undefined}
              >
                <Select
                  value={form.monthDay}
                  onChange={(v) => set({ monthDay: v })}
                  style={{ width: tokens.control.width.sm }}
                  options={MONTH_DAYS.map((d) => ({
                    value: d,
                    label: t('assistantRoutines.editor.monthDayValue', { day: d }),
                  }))}
                  data-field="routine-monthday"
                />
              </Form.Item>
            )}
            {form.kind === 'interval' ? (
              <Form.Item
                label={t('assistantRoutines.editor.every')}
                extra={t('assistantRoutines.editor.minIntervalHint', { count: minInterval })}
              >
                <Select
                  value={form.everyMinutes}
                  onChange={(v) => set({ everyMinutes: v })}
                  style={{ width: tokens.control.width.sm }}
                  options={intervalOptions(minInterval).map((m) => ({
                    value: m,
                    label: t(`assistantRoutines.editor.${intervalUnit(m).key}`, { count: intervalUnit(m).count }),
                  }))}
                  data-field="routine-every"
                />
              </Form.Item>
            ) : (
              <Form.Item
                label={t('assistantRoutines.editor.time')}
                {...fieldErr('time', t('assistantRoutines.editor.time'))}
              >
                <Input
                  type="time"
                  value={form.time}
                  onChange={(e) => set({ time: e.target.value })}
                  style={{ width: tokens.control.width.sm }}
                  data-field="routine-time"
                />
              </Form.Item>
            )}
          </>
        )}
        <Form.Item label={t('assistantRoutines.editor.timezone')}>
          <Select
            value={tz || undefined}
            onChange={(v) => setTz(v)}
            style={{ width: tokens.control.width.md }}
            options={tzOptions.map((z) => ({ value: z, label: z }))}
            data-field="routine-timezone"
          />
        </Form.Item>
      </Form>
      {!isEvent && (
        <div
          data-zk="routine-preview"
          style={{
            padding: tokens.space[3],
            borderRadius: tokens.radius.card,
            background: cssVar('color.bgLayout'),
          }}
        >
          <Typography.Text strong>
            <ClockCircleOutlined aria-hidden="true" /> {preview.data?.description ?? ''}
          </Typography.Text>
          <div style={{ color: cssVar('color.textSecondary'), marginTop: tokens.space[1] }}>
            {t('assistantRoutines.editor.preview')}
          </div>
          {preview.isError ? (
            <Typography.Text type="danger">{errorText(t, preview.error)}</Typography.Text>
          ) : preview.data ? (
            <ul style={{ margin: `${tokens.space[1]}px 0 0`, paddingInlineStart: tokens.space[4] }}>
              {preview.data.nextRuns.map((r) => (
                <li key={r}>{dt(r)}</li>
              ))}
            </ul>
          ) : (
            <span>{t('assistantRoutines.editor.previewLoading')}</span>
          )}
        </div>
      )}
    </Drawer>
  )
}

/** 运行记录抽屉。 */
export function RoutineRunsDrawer({ routineId, onClose }: { routineId?: string; onClose: () => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const dt = useDateTime()
  const q = useQuery({
    queryKey: routineKey(routineId ?? ''),
    queryFn: ({ signal }) => getRoutine(client, routineId ?? '', { signal }),
    enabled: !!routineId,
  })
  return (
    <Drawer
      open={!!routineId}
      onClose={onClose}
      title={q.data ? `${t('assistantRoutines.runs.title')} · ${q.data.name}` : t('assistantRoutines.runs.title')}
      size={520}
      destroyOnHidden
      data-zk="routine-runs"
    >
      {q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : !q.data ? (
        <Skeleton active />
      ) : (q.data.runs ?? []).length === 0 ? (
        <EmptyState illustration="inbox" title={t('assistantRoutines.runs.empty')} />
      ) : (
        <ol
          style={{
            listStyle: 'none',
            margin: 0,
            padding: 0,
            display: 'flex',
            flexDirection: 'column',
            gap: tokens.space[3],
          }}
        >
          {(q.data.runs ?? []).map((run) => (
            <li
              key={run.id}
              data-zk="routine-run"
              style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[1] }}
            >
              <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2], flexWrap: 'wrap' }}>
                <RoutineRunTag run={run} />
                <span>{dt(run.at)}</span>
                <span style={{ color: cssVar('color.textSecondary') }}>
                  {run.trigger === 'event'
                    ? run.subjectTitle
                      ? t('assistantRoutines.runs.event', { subject: run.subjectTitle })
                      : t('assistantRoutines.runs.eventPlain')
                    : t(run.trigger === 'manual' ? 'assistantRoutines.runs.manual' : 'assistantRoutines.runs.schedule')}
                </span>
                {run.conversationId && (
                  <Link to={`/assistant/c/${encodeURIComponent(run.conversationId)}`} data-action="routine-run-open">
                    {t('assistantRoutines.actions.openConversation')}
                  </Link>
                )}
              </div>
              {(run.summary || run.error) && (
                <Typography.Paragraph
                  type={run.error ? 'danger' : undefined}
                  ellipsis={{ rows: 3, expandable: true }}
                  style={{ margin: 0 }}
                >
                  {/* 结果预览按纯文本显示（去掉 Markdown 标记，ADR-267）；全文在对话中渲染 */}
                  {run.summary ? markdownPlainText(run.summary) : run.error}
                </Typography.Paragraph>
              )}
            </li>
          ))}
        </ol>
      )}
    </Drawer>
  )
}

export interface RoutineTableProps {
  items: Routine[]
  busyId?: string
  onRunNow: (r: Routine) => void
  onEdit: (r: Routine) => void
  onToggle: (r: Routine, enabled: boolean) => void
  onDelete: (r: Routine) => void
  onHistory: (r: Routine) => void
}

/** 定时任务表格（名称与要做的事、时间、下次运行、最近一次、启用开关、行操作）。 */
export function RoutineTable({ items, busyId, onRunNow, onEdit, onToggle, onDelete, onHistory }: RoutineTableProps) {
  const { t } = useTranslation()
  const dt = useDateTime()
  return (
    <Table<Routine>
      rowKey="id"
      dataSource={items}
      pagination={false}
      scroll={{ x: 900 }}
      data-zk="routine-table"
      columns={[
        {
          title: t('assistantRoutines.col.name'),
          key: 'name',
          render: (_: unknown, r: Routine) => (
            <div
              data-zk="routine-row"
              data-routine={r.name}
              style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[1], minWidth: 0 }}
            >
              <span style={{ fontWeight: tokens.font.weight.medium }}>{r.name}</span>
              <Typography.Text type="secondary" ellipsis={{ tooltip: r.instruction }} style={{ maxWidth: 360 }}>
                {r.instruction}
              </Typography.Text>
              {r.adminPaused && (
                <Typography.Text type="danger" style={{ fontSize: tokens.font.size.xs }}>
                  {r.adminPauseReason
                    ? t('assistantRoutines.adminPausedHint', { reason: r.adminPauseReason })
                    : t('assistantRoutines.adminPausedNoReason')}
                </Typography.Text>
              )}
            </div>
          ),
        },
        {
          title: t('assistantRoutines.col.schedule'),
          key: 'schedule',
          width: 170,
          render: (_: unknown, r: Routine) => <span data-zk="routine-desc">{r.description}</span>,
        },
        {
          title: t('assistantRoutines.col.next'),
          key: 'next',
          width: 170,
          render: (_: unknown, r: Routine) =>
            r.enabled && !r.adminPaused && r.nextRunAt ? (
              dt(r.nextRunAt)
            ) : r.enabled && !r.adminPaused && isEventRoutine(r) ? (
              <span data-zk="routine-on-event">{t('assistantRoutines.trigger.onEvent')}</span>
            ) : (
              <RoutineStateTag routine={r} />
            ),
        },
        {
          title: t('assistantRoutines.col.last'),
          key: 'last',
          width: 200,
          render: (_: unknown, r: Routine) =>
            r.lastRun ? (
              <button
                type="button"
                className="zk-link-button"
                onClick={() => onHistory(r)}
                title={t('assistantRoutines.actions.history')}
                data-action="routine-last-run"
                style={{
                  display: 'flex',
                  flexDirection: 'column',
                  alignItems: 'flex-start',
                  gap: tokens.space[1],
                  padding: 0,
                  border: 'none',
                  background: 'none',
                  cursor: 'pointer',
                  font: 'inherit',
                }}
              >
                <RoutineRunTag run={r.lastRun} />
                <span style={{ color: cssVar('color.textSecondary'), fontSize: tokens.font.size.xs }}>
                  {dt(r.lastRun.at)}
                </span>
              </button>
            ) : (
              <span style={{ color: cssVar('color.textSecondary') }}>{t('assistantRoutines.never')}</span>
            ),
        },
        {
          title: t('assistantRoutines.col.enabled'),
          key: 'enabled',
          width: 80,
          render: (_: unknown, r: Routine) => (
            <Switch
              checked={r.enabled && !r.adminPaused}
              disabled={r.adminPaused || busyId === r.id}
              onChange={(v) => onToggle(r, v)}
              aria-label={t(r.enabled ? 'assistantRoutines.actions.pause' : 'assistantRoutines.actions.resume')}
              data-action="routine-toggle"
            />
          ),
        },
        {
          key: 'actions',
          width: 180,
          render: (_: unknown, r: Routine) => (
            <RowActions
              inline={2}
              actions={[
                {
                  key: 'run',
                  label: t(
                    r.trigger?.kind === 'date' ? 'assistantRoutines.checkNow' : 'assistantRoutines.actions.runNow',
                  ),
                  onClick: () => onRunNow(r),
                  disabled: busyId === r.id,
                  hidden: r.adminPaused || isEventRoutine(r),
                  action: 'routine-run-now',
                },
                {
                  key: 'edit',
                  label: t('assistantRoutines.actions.edit'),
                  onClick: () => onEdit(r),
                  action: 'routine-edit',
                },
                {
                  key: 'history',
                  label: t('assistantRoutines.actions.history'),
                  onClick: () => onHistory(r),
                  action: 'routine-history',
                },
                {
                  key: 'delete',
                  label: t('assistantRoutines.actions.delete'),
                  danger: true,
                  onClick: () => onDelete(r),
                  confirm: {
                    title: t('assistantRoutines.deleteTitle', { name: r.name }),
                    description: t('assistantRoutines.deleteBody'),
                  },
                  action: 'routine-delete',
                },
              ]}
            />
          ),
        },
      ]}
    />
  )
}

/** 空状态：三个常用预设。 */
function RoutinePresets({ onPick }: { onPick: (p: RoutinePreset) => void }) {
  const { t } = useTranslation()
  return (
    <div
      data-zk="routine-presets"
      style={{
        display: 'grid',
        gridTemplateColumns: `repeat(auto-fit, minmax(${px(220)}, 1fr))`,
        gap: tokens.space[3],
      }}
    >
      {ROUTINE_PRESETS.map((p) => (
        <Card key={p.key} size="small" data-preset={p.key}>
          <div style={{ fontWeight: tokens.font.weight.medium }}>{t(`assistantRoutines.presets.${p.key}.name`)}</div>
          <Typography.Paragraph
            type="secondary"
            ellipsis={{ rows: 2 }}
            style={{ margin: `${tokens.space[1]}px 0 ${tokens.space[2]}px` }}
          >
            {t(`assistantRoutines.presets.${p.key}.instruction`)}
          </Typography.Paragraph>
          <Button size="small" onClick={() => onPick(p)} data-action="routine-use-preset">
            {t('assistantRoutines.usePreset')}
          </Button>
        </Card>
      ))}
    </div>
  )
}

export function RoutinesPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const dt = useDateTime()
  const { message } = App.useApp()
  const [editing, setEditing] = useState<{ routine?: Routine; preset?: RoutinePreset } | undefined>()
  const [history, setHistory] = useState<string | undefined>()
  const [busyId, setBusyId] = useState<string | undefined>()
  const q = useQuery({ queryKey: ROUTINES_KEY, queryFn: ({ signal }) => listRoutines(client, { signal }) })
  const refresh = () => qc.invalidateQueries({ queryKey: ROUTINES_KEY })
  const items = q.data?.items ?? []
  const limits = q.data?.limits
  const full = !!limits && limits.used >= limits.maxPerUser

  const act = async (r: Routine, fn: () => Promise<void>) => {
    setBusyId(r.id)
    try {
      await fn()
    } catch (e) {
      if (e instanceof ApiError && e.code === 'conflict') void message.warning(e.message)
      else void message.error(errorText(t, e))
    } finally {
      setBusyId(undefined)
      void refresh()
    }
  }
  const runNow = (r: Routine) =>
    act(r, async () => {
      const res = await runRoutineNow(client, r.id, idem())
      if (res.checked) {
        void message.success(
          res.fired ? t('assistantRoutines.checked', { count: res.fired }) : t('assistantRoutines.checkedNone'),
        )
        return
      }
      if (!res.conversationId) return
      const conversationId = res.conversationId
      void message.success({
        content: (
          <span>
            {t('assistantRoutines.runStarted')}{' '}
            <Link to={`/assistant/c/${encodeURIComponent(conversationId)}`} data-action="routine-run-open-conversation">
              {t('assistantRoutines.openNow')}
            </Link>
          </span>
        ),
      })
    })
  const toggle = (r: Routine, enabled: boolean) =>
    act(r, async () => {
      await setRoutineEnabled(client, r.id, enabled, idem())
      void message.success(t(enabled ? 'assistantRoutines.resumed' : 'assistantRoutines.paused'))
    })
  const remove = (r: Routine) =>
    act(r, async () => {
      await deleteRoutine(client, r.id, idem())
      void message.success(t('assistantRoutines.deleted'))
    })

  return (
    <div data-zk="routines-page">
      <PageHeader
        title={t('assistantRoutines.title')}
        description={t('assistantRoutines.subtitle')}
        actions={
          <Button
            type="primary"
            icon={<PlusOutlined />}
            disabled={full}
            title={full ? t('assistantRoutines.quota', { used: limits?.used, max: limits?.maxPerUser }) : undefined}
            onClick={() => setEditing({})}
            data-action="routine-new"
          >
            {t('assistantRoutines.newRoutine')}
          </Button>
        }
      />
      <Card>
        {q.isError && q.data === undefined ? (
          <ErrorState error={q.error} onRetry={() => void q.refetch()} />
        ) : q.isPending ? (
          <Skeleton active paragraph={{ rows: 5 }} />
        ) : items.length === 0 ? (
          <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[4] }}>
            <EmptyState
              illustration="inbox"
              title={t('assistantRoutines.emptyTitle')}
              description={t('assistantRoutines.emptyHint')}
            />
            <RoutinePresets onPick={(p) => setEditing({ preset: p })} />
          </div>
        ) : (
          <>
            <div
              style={{
                display: 'flex',
                gap: tokens.space[3],
                color: cssVar('color.textSecondary'),
                marginBottom: tokens.space[3],
                flexWrap: 'wrap',
              }}
              data-zk="routine-quota"
            >
              {limits && <span>{t('assistantRoutines.quota', { used: limits.used, max: limits.maxPerUser })}</span>}
              {q.data?.timezone && <span>{t('assistantRoutines.timezone', { tz: q.data.timezone })}</span>}
            </div>
            {items.some((r) => r.adminPaused) && (
              <Alert
                type="warning"
                showIcon
                title={t('assistantRoutines.adminPausedNoReason')}
                style={{ marginBottom: tokens.space[3] }}
              />
            )}
            <RoutineTable
              items={items}
              busyId={busyId}
              onRunNow={(r) => void runNow(r)}
              onEdit={(r) => setEditing({ routine: r })}
              onToggle={(r, v) => void toggle(r, v)}
              onDelete={(r) => void remove(r)}
              onHistory={(r) => setHistory(r.id)}
            />
          </>
        )}
      </Card>
      {editing && (
        <RoutineEditor
          open
          routine={editing.routine}
          preset={editing.preset}
          limits={limits}
          defaultTimezone={q.data?.timezone}
          onClose={() => setEditing(undefined)}
          onSaved={(r, created) => {
            setEditing(undefined)
            void refresh()
            void message.success(
              created && r.nextRunAt
                ? t('assistantRoutines.created', { next: dt(r.nextRunAt) })
                : created && isEventRoutine(r)
                  ? t('assistantRoutines.createdEvent')
                  : t('assistantRoutines.saved'),
            )
          }}
        />
      )}
      {/* 运行结果在定时任务的固定对话里：从运行记录 "打开对话" 进入 */}
      <RoutineRunsDrawer routineId={history} onClose={() => setHistory(undefined)} />
    </div>
  )
}
