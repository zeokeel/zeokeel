// 定时任务新建 / 编辑抽屉的 "触发方式"（第 21.13.2 节，ADR-286）：按时间 / 当发生某事时（记录新建或变化、日期快到时、收到新待办）。
// 应用、数据（对象）、字段与可选值都来自应用清单（只列本人可读的），条件行复用视图高级筛选的操作符；不出现应用 key、字段名等内部表示。

import { DeleteOutlined, PlusOutlined } from '@ant-design/icons'
import { useQuery } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import {
  type FieldMeta,
  type FilterOp,
  type FilterRow,
  fieldsOf,
  loadManifest,
  localizeManifest,
  opsFor,
  pickTitle,
  type UiManifest,
  useApiClient,
} from '@zeokeel/renderer'
import { tokens } from '@zeokeel/ui'
import { Alert, Button, Checkbox, Form, Input, InputNumber, Radio, Select } from 'antd'
import { useWorkApps } from './aiworkHooks.ts'
import {
  DAYS_BEFORE,
  dateFields,
  EVENT_KINDS,
  MAX_CONDITIONS,
  PER_RECORD_DAILY,
  RECORD_EVENTS,
  TODO_SOURCES,
  type TriggerContext,
  type TriggerForm,
} from './routineTrigger.ts'

export interface TriggerMeta extends Omit<TriggerContext, 'opLabel'> {
  apps: { value: string; label: string }[]
  objects: { value: string; label: string }[]
  appsPending: boolean
  manifestPending: boolean
}

/** 触发方式需要的应用、数据与字段（应用清单按当前语言本地化）。 */
export function useTriggerMeta(form: TriggerForm): TriggerMeta {
  const client = useApiClient()
  const { i18n } = useTranslation()
  const { apps, pending } = useWorkApps()
  const needData = form.mode === 'event' && form.eventKind !== 'todo' && form.app !== ''
  const m = useQuery({
    queryKey: ['manifest', form.app],
    queryFn: ({ signal }) => loadManifest(client, form.app, signal),
    enabled: needData,
    select: (x: UiManifest) => localizeManifest(x, i18n.language),
  })
  const objects = Object.entries(m.data?.objects ?? {}).map(([name, o]) => ({
    value: name,
    label: pickTitle(o.title, o.titles, i18n.language) || name,
  }))
  const obj = form.object ? m.data?.objects[form.object] : undefined
  const fields: FieldMeta[] = obj ? fieldsOf(obj.schema) : []
  const appOptions = apps.map((a) => ({ value: a.key, label: a.name || a.key }))
  return {
    apps: appOptions,
    objects,
    fields,
    appTitle: appOptions.find((a) => a.value === form.app)?.label,
    objectTitle: objects.find((o) => o.value === form.object)?.label,
    appsPending: pending,
    manifestPending: needData && m.isPending,
  }
}

function defaultOp(f: FieldMeta): FilterOp {
  const ops = opsFor(f)
  return ops.includes('eq') ? 'eq' : (ops[0] ?? 'eq')
}

/** 条件行："字段 · 比较 · 值"。 */
function ConditionRows({
  rows,
  fields,
  onChange,
}: {
  rows: FilterRow[]
  fields: readonly FieldMeta[]
  onChange: (rows: FilterRow[]) => void
}) {
  const { t } = useTranslation()
  const usable = fields.filter((f) => opsFor(f).some((o) => o !== 'is_null'))
  const update = (i: number, r: Partial<FilterRow>) => onChange(rows.map((x, j) => (j === i ? { ...x, ...r } : x)))
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
      {rows.map((r, i) => {
        const f = usable.find((x) => x.name === r.field)
        const ops = f ? opsFor(f) : []
        const multiple = ['in', 'nin', 'has_any', 'has_all'].includes(r.op)
        return (
          // biome-ignore lint/suspicious/noArrayIndexKey: 条件行没有稳定 ID
          <div key={i} data-zk="routine-condition" style={{ display: 'flex', gap: tokens.space[1], flexWrap: 'wrap' }}>
            <Select
              aria-label={t('assistantRoutines.trigger.conditions')}
              style={{ width: tokens.control.width.sm }}
              value={r.field || undefined}
              options={usable.map((x) => ({ value: x.name, label: x.title }))}
              onChange={(field) => {
                const nf = usable.find((x) => x.name === field)
                update(i, { field, op: nf ? defaultOp(nf) : 'eq', value: undefined })
              }}
              data-field="routine-condition-field"
            />
            <Select<FilterOp>
              style={{ width: 110 }}
              value={r.op}
              options={ops.map((o) => ({ value: o, label: t(`view.op.${o}`) }))}
              onChange={(op) => update(i, { op, value: op === 'is_null' ? true : r.value })}
              data-field="routine-condition-op"
            />
            {r.op !== 'is_null' &&
              (f && f.options.length > 0 ? (
                <Select
                  style={{ width: tokens.control.width.sm }}
                  mode={multiple ? 'multiple' : undefined}
                  value={r.value as string | string[] | undefined}
                  placeholder={t('assistantRoutines.trigger.conditionValue')}
                  options={f.options.map((o) => ({ value: o.value, label: o.title }))}
                  onChange={(value) => update(i, { value })}
                  data-field="routine-condition-value"
                />
              ) : f && ['integer', 'decimal', 'money', 'percent'].includes(String(f.type)) ? (
                <InputNumber
                  style={{ width: tokens.control.width.sm }}
                  value={typeof r.value === 'number' ? r.value : r.value === undefined ? undefined : Number(r.value)}
                  placeholder={t('assistantRoutines.trigger.conditionValue')}
                  onChange={(v) => update(i, { value: v ?? undefined })}
                  data-field="routine-condition-value"
                />
              ) : (
                <Input
                  style={{ width: tokens.control.width.sm }}
                  type={f?.type === 'date' ? 'date' : 'text'}
                  value={typeof r.value === 'string' ? r.value : ''}
                  placeholder={t('assistantRoutines.trigger.conditionValue')}
                  onChange={(e) => update(i, { value: e.target.value })}
                  data-field="routine-condition-value"
                />
              ))}
            <Button
              type="text"
              icon={<DeleteOutlined />}
              aria-label={t('assistantRoutines.trigger.removeCondition')}
              onClick={() => onChange(rows.filter((_, j) => j !== i))}
            />
          </div>
        )
      })}
      <div>
        <Button
          type="dashed"
          size="small"
          icon={<PlusOutlined />}
          disabled={usable.length === 0 || rows.length >= MAX_CONDITIONS}
          title={
            rows.length >= MAX_CONDITIONS
              ? t('assistantRoutines.trigger.maxConditions', { count: MAX_CONDITIONS })
              : undefined
          }
          onClick={() => {
            const first = usable[0]
            if (first) onChange([...rows, { field: first.name, op: defaultOp(first), value: undefined }])
          }}
          data-action="routine-add-condition"
        >
          {t('assistantRoutines.trigger.addCondition')}
        </Button>
      </div>
    </div>
  )
}

export interface RoutineTriggerFieldsProps {
  form: TriggerForm
  meta: TriggerMeta
  errors: string[]
  touched: boolean
  /** 日期触发的 "每天几点检查"（与按时间的时间共用一个值）。 */
  time: string
  onTime: (v: string) => void
  /** 编辑时原条件无法还原为条件行。 */
  filterUnsupported?: boolean
  onChange: (patch: Partial<TriggerForm>) => void
}

/** "当发生某事时" 的表单项（"按时间" 时由调用方显示频率与时间）。 */
export function RoutineTriggerFields({
  form,
  meta,
  errors,
  touched,
  time,
  onTime,
  filterUnsupported,
  onChange,
}: RoutineTriggerFieldsProps) {
  const { t } = useTranslation()
  const err = (k: string) =>
    touched && errors.includes(k)
      ? { validateStatus: 'error' as const, help: t(`assistantRoutines.trigger.required.${k}`) }
      : {}
  const dates = dateFields(meta.fields)
  const needData = form.eventKind !== 'todo'
  return (
    <div data-zk="routine-trigger-event">
      <Form.Item extra={t(`assistantRoutines.trigger.kindHint.${form.eventKind}`)}>
        <Radio.Group
          value={form.eventKind}
          onChange={(e) => onChange({ eventKind: e.target.value })}
          data-field="routine-event-kind"
          style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[1] }}
        >
          {EVENT_KINDS.map((k) => (
            <Radio key={k} value={k} data-kind={k}>
              {t(`assistantRoutines.trigger.kind.${k}`)}
            </Radio>
          ))}
        </Radio.Group>
      </Form.Item>
      {needData && (
        <div style={{ display: 'flex', gap: tokens.space[2], flexWrap: 'wrap' }}>
          <Form.Item label={t('assistantRoutines.trigger.app')} style={{ flex: 1, minWidth: 180 }} {...err('app')}>
            <Select
              showSearch={{ optionFilterProp: 'label' }}
              value={form.app || undefined}
              placeholder={t('assistantRoutines.trigger.appPlaceholder')}
              loading={meta.appsPending}
              notFoundContent={t('assistantRoutines.trigger.noApps')}
              options={meta.apps}
              onChange={(app) => onChange({ app, object: '', fields: [], conditions: [], dateField: '' })}
              data-field="routine-trigger-app"
            />
          </Form.Item>
          <Form.Item
            label={t('assistantRoutines.trigger.object')}
            style={{ flex: 1, minWidth: 180 }}
            {...err('object')}
          >
            <Select
              showSearch={{ optionFilterProp: 'label' }}
              value={form.object || undefined}
              placeholder={t('assistantRoutines.trigger.objectPlaceholder')}
              disabled={!form.app}
              loading={meta.manifestPending}
              options={meta.objects}
              onChange={(object) => onChange({ object, fields: [], conditions: [], dateField: '' })}
              data-field="routine-trigger-object"
            />
          </Form.Item>
        </div>
      )}
      {form.eventKind === 'record' && (
        <>
          <Form.Item label={t('assistantRoutines.trigger.events')} {...err('events')}>
            <Checkbox.Group
              value={[...form.events]}
              onChange={(v) => onChange({ events: v as TriggerForm['events'] })}
              options={RECORD_EVENTS.map((e) => ({ value: e, label: t(`assistantRoutines.trigger.event.${e}`) }))}
              data-field="routine-trigger-events"
            />
          </Form.Item>
          {form.events.includes('updated') && (
            <Form.Item label={t('assistantRoutines.trigger.fields')}>
              <Select
                mode="multiple"
                value={form.fields}
                disabled={!form.object}
                placeholder={t('assistantRoutines.trigger.fieldsPlaceholder')}
                options={meta.fields.map((f) => ({ value: f.name, label: f.title }))}
                onChange={(fields) => onChange({ fields })}
                maxCount={10}
                data-field="routine-trigger-fields"
              />
            </Form.Item>
          )}
        </>
      )}
      {form.eventKind === 'date' && (
        <div style={{ display: 'flex', gap: tokens.space[2], flexWrap: 'wrap' }}>
          <Form.Item
            label={t('assistantRoutines.trigger.dateField')}
            style={{ flex: 1, minWidth: 160 }}
            {...err('dateField')}
          >
            <Select
              value={form.dateField || undefined}
              disabled={!form.object}
              placeholder={t('assistantRoutines.trigger.dateFieldPlaceholder')}
              notFoundContent={t('assistantRoutines.trigger.noDateFields')}
              options={dates.map((f) => ({ value: f.name, label: f.title }))}
              onChange={(dateField) => onChange({ dateField })}
              data-field="routine-trigger-datefield"
            />
          </Form.Item>
          <Form.Item label={t('assistantRoutines.trigger.daysBefore')}>
            <Select
              style={{ width: tokens.control.width.sm }}
              value={form.daysBefore}
              options={DAYS_BEFORE.map((d) => ({
                value: d,
                label:
                  d === 0
                    ? t('assistantRoutines.trigger.sameDay')
                    : t('assistantRoutines.trigger.daysValue', { count: d }),
              }))}
              onChange={(daysBefore) => onChange({ daysBefore })}
              data-field="routine-trigger-days"
            />
          </Form.Item>
          <Form.Item label={t('assistantRoutines.trigger.checkTime')}>
            <Input
              type="time"
              value={time}
              onChange={(e) => onTime(e.target.value)}
              style={{ width: tokens.control.width.sm }}
              data-field="routine-time"
            />
          </Form.Item>
        </div>
      )}
      {needData && (
        <Form.Item label={t('assistantRoutines.trigger.conditions')}>
          {filterUnsupported && form.conditions.length === 0 && (
            <Alert
              type="info"
              showIcon
              title={t('assistantRoutines.trigger.filterUnsupported')}
              style={{ marginBottom: tokens.space[2] }}
            />
          )}
          <ConditionRows
            rows={form.conditions}
            fields={meta.fields}
            onChange={(conditions) => onChange({ conditions })}
          />
        </Form.Item>
      )}
      {form.eventKind === 'todo' && (
        <Form.Item label={t('assistantRoutines.trigger.todoSource')}>
          <Radio.Group
            value={form.todoSource}
            optionType="button"
            onChange={(e) => onChange({ todoSource: e.target.value })}
            options={TODO_SOURCES.map((s) => ({
              value: s,
              label: t(`assistantRoutines.trigger.source.${s || 'all'}`),
            }))}
            data-field="routine-trigger-source"
          />
        </Form.Item>
      )}
      {needData && (
        <Form.Item label={t('assistantRoutines.trigger.perRecordDaily')}>
          <Select
            style={{ width: tokens.control.width.sm }}
            value={form.perRecordDaily}
            options={PER_RECORD_DAILY.map((n) => ({
              value: n,
              label: t('assistantRoutines.trigger.times', { count: n }),
            }))}
            onChange={(perRecordDaily) => onChange({ perRecordDaily })}
            data-field="routine-trigger-per-record"
          />
        </Form.Item>
      )}
      <Alert
        type="info"
        showIcon
        title={t('assistantRoutines.trigger.hint')}
        style={{ marginBottom: tokens.space[4] }}
        data-zk="routine-trigger-hint"
      />
    </div>
  )
}
