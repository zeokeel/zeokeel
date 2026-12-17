// 控件渲染器：每个是一个 tester + 组件（规格第 12.3.3 节）。

import {
  and,
  type ControlProps,
  isControl,
  type JsonFormsRendererRegistryEntry,
  type JsonSchema,
  rankWith,
  schemaMatches,
} from '@jsonforms/core'
import { useJsonForms, withJsonFormsControlProps } from '@jsonforms/react'
import { useTranslation } from '@zeokeel/i18n'
import {
  EntitySelect,
  FileUpload,
  fromPercentInput,
  RichTextEditor,
  toPercentInput,
  useCascadeClear,
  useCascadeTarget,
  usePickerSource,
} from '@zeokeel/ui'
import { DatePicker, Form, Input, InputNumber, Select, Switch, TimePicker, Typography } from 'antd'
import { type ReactNode, useState } from 'react'
import { deviceOf, labelsFor, objectOf } from './config.ts'
import { CameraInput, LocationInput } from './device/DeviceInputs.tsx'
import { type DateKind, formatJson, fromDateInput, fromIntegerInput, parseJsonInput, toDateInput } from './values.ts'
import { type FieldSchema, type Widget, widgetOf } from './widgets.ts'

type Props = ControlProps & { schema: JsonSchema & FieldSchema }

const fs = (s: JsonSchema): FieldSchema => s as unknown as FieldSchema
const ui = (s: FieldSchema) => s['x-zeokeel-ui'] ?? {}

/** 控件外壳：标签、必填、帮助、错误（第 12.3.3 节 "状态"）。 */
function Shell({ p, widget, children }: { p: Props; widget: Widget; children: ReactNode }) {
  const { t } = useTranslation()
  if (!p.visible) return null
  const s = fs(p.schema)
  const help = ui(s).help ?? p.description
  const pending = s['x-zeokeel-rollup'] !== undefined && (p.data === undefined || p.data === null)
  return (
    <Form.Item
      data-widget={widget}
      data-field={p.path}
      label={p.label}
      htmlFor={p.id}
      required={p.required}
      validateStatus={p.errors ? 'error' : undefined}
    >
      {children}
      {/* 错误与帮助直接渲染（不使用 Form.Item 的动画列表），保证首屏即可见、可被读屏器读取 */}
      {p.errors && (
        <div role="alert" className="ant-form-item-explain-error" style={{ color: 'var(--ant-color-error, #ff4d4f)' }}>
          {p.errors}
        </div>
      )}
      {(help || pending) && (
        <Typography.Text type="secondary" style={{ display: 'block' }}>
          {pending ? t('form.rollupPending') : help}
        </Typography.Text>
      )}
    </Form.Item>
  )
}

const status = (p: Props): 'error' | undefined => (p.errors ? 'error' : undefined)
const set = (p: Props, v: unknown) => p.handleChange(p.path, v === '' || v === null ? undefined : v)

type InputFn = (p: Props) => ReactNode

const text =
  (type?: string): InputFn =>
  (p) => (
    <Input
      id={p.id}
      type={type}
      value={typeof p.data === 'string' ? p.data : ''}
      disabled={!p.enabled}
      status={status(p)}
      placeholder={ui(fs(p.schema)).placeholder}
      maxLength={typeof p.schema.maxLength === 'number' ? p.schema.maxLength : undefined}
      onChange={(e) => set(p, e.target.value)}
    />
  )

const textarea: InputFn = (p) => (
  <Input.TextArea
    id={p.id}
    value={typeof p.data === 'string' ? p.data : ''}
    disabled={!p.enabled}
    status={status(p)}
    placeholder={ui(fs(p.schema)).placeholder}
    autoSize={{ minRows: 3, maxRows: 12 }}
    onChange={(e) => set(p, e.target.value)}
  />
)

const number: InputFn = (p) => {
  const s = fs(p.schema)
  const decimalString = s.type === 'string'
  if (decimalString) {
    const scale = typeof s['x-zeokeel-scale'] === 'number' ? s['x-zeokeel-scale'] : undefined
    return (
      <InputNumber<string>
        id={p.id}
        stringMode
        style={{ width: '100%' }}
        value={typeof p.data === 'string' ? p.data : null}
        precision={scale}
        disabled={!p.enabled}
        status={status(p)}
        placeholder={ui(s).placeholder}
        onChange={(v) => set(p, v)}
      />
    )
  }
  return (
    <InputNumber<number>
      id={p.id}
      style={{ width: '100%' }}
      value={typeof p.data === 'number' ? p.data : null}
      precision={s.type === 'integer' ? 0 : undefined}
      disabled={!p.enabled}
      status={status(p)}
      placeholder={ui(s).placeholder}
      onChange={(v) => set(p, s.type === 'integer' ? fromIntegerInput(v) : v)}
    />
  )
}

const money: InputFn = (p) => {
  const s = fs(p.schema)
  const scale = typeof s['x-zeokeel-scale'] === 'number' ? s['x-zeokeel-scale'] : 2
  return (
    <InputNumber<string>
      id={p.id}
      stringMode
      style={{ width: '100%' }}
      value={typeof p.data === 'string' ? p.data : null}
      precision={scale}
      disabled={!p.enabled}
      status={status(p)}
      placeholder={ui(s).placeholder}
      onChange={(v) => set(p, v)}
    />
  )
}

const percent: InputFn = (p) => (
  <InputNumber<number>
    id={p.id}
    style={{ width: '100%' }}
    suffix="%"
    value={toPercentInput(typeof p.data === 'number' ? p.data : undefined) ?? null}
    disabled={!p.enabled}
    status={status(p)}
    onChange={(v) => set(p, fromPercentInput(v))}
  />
)

const toggle: InputFn = (p) => (
  <Switch id={p.id} checked={p.data === true} disabled={!p.enabled} onChange={(v) => p.handleChange(p.path, v)} />
)

const picker =
  (kind: DateKind): InputFn =>
  (p) => {
    const value = toDateInput(kind, p.data) ?? null
    const common = { id: p.id, value, disabled: !p.enabled, status: status(p), style: { width: '100%' } }
    if (kind === 'time') return <TimePicker {...common} onChange={(d) => set(p, fromDateInput(kind, d))} />
    return <DatePicker {...common} showTime={kind === 'datetime'} onChange={(d) => set(p, fromDateInput(kind, d))} />
  }

function optionsOf(s: FieldSchema): Array<{ value: string; label: string }> {
  const src = s.items ?? s
  if (src.oneOf) {
    return src.oneOf
      .filter((o) => o.const !== undefined)
      .map((o) => ({ value: String(o.const), label: o.title ?? String(o.const) }))
  }
  return (src.enum ?? []).map((v) => ({ value: String(v), label: String(v) }))
}

const select =
  (multiple: boolean): InputFn =>
  (p) => (
    <Select
      id={p.id}
      style={{ width: '100%' }}
      mode={multiple ? 'multiple' : undefined}
      allowClear
      value={multiple ? (Array.isArray(p.data) ? p.data : []) : typeof p.data === 'string' ? p.data : undefined}
      options={optionsOf(fs(p.schema))}
      disabled={!p.enabled}
      status={status(p)}
      placeholder={ui(fs(p.schema)).placeholder}
      onChange={(v: string | string[] | undefined) =>
        set(p, Array.isArray(v) && v.length === 0 ? undefined : (v ?? undefined))
      }
    />
  )

/** 表单中的记录选择：级联条件取整个表单的数据。 */
function RecordSelect({ p, multiple }: { p: Props; multiple: boolean }) {
  const ctx = useJsonForms()
  return <RecordSelectIn p={p} multiple={multiple} scope={ctx.core?.data} />
}

/**
 * 记录选择：带级联条件（x-zeokeel-ref.match，ADR-051）；上游字段变化后清掉不再匹配的已选值并提示。
 * scope 是级联条件所在的数据：表单中为整个表单，明细行中为该行（明细子表不订阅 JSON Forms 上下文，避免每次输入整表重渲染）。
 */
function RecordSelectIn({ p, multiple, scope }: { p: Props; multiple: boolean; scope: unknown }) {
  const { t } = useTranslation()
  const source = usePickerSource()
  const s = fs(p.schema)
  const ref = s['x-zeokeel-ref'] ?? s.items?.['x-zeokeel-ref']
  const target = useCascadeTarget(ref, scope)
  const ids =
    p.data === undefined || p.data === null ? [] : Array.isArray(p.data) ? (p.data as string[]) : [String(p.data)]
  const cleared = useCascadeClear(source, target, ids, (kept) =>
    set(p, multiple ? (kept.length > 0 ? kept : undefined) : kept[0]),
  )
  return (
    <>
      <EntitySelect
        id={p.id}
        kind="record"
        {...(target ? { target } : {})}
        multiple={multiple}
        value={p.data as string | string[] | undefined}
        initialOptions={labelsFor(p.config, p.path)}
        disabled={!p.enabled}
        status={status(p)}
        aria-label={p.label}
        onChange={(v) => set(p, Array.isArray(v) && v.length === 0 ? undefined : v)}
      />
      {cleared && (
        <Typography.Text type="warning" data-cascade-cleared style={{ display: 'block' }}>
          {t('ui.cascadeCleared')}
        </Typography.Text>
      )}
    </>
  )
}

const entity =
  (kind: 'user' | 'department' | 'record', multiple: boolean): InputFn =>
  (p) => {
    if (kind === 'record') {
      const row = (p as CellProps).rowData
      return row !== undefined ? (
        <RecordSelectIn p={p} multiple={multiple} scope={row} />
      ) : (
        <RecordSelect p={p} multiple={multiple} />
      )
    }
    return (
      <EntitySelect
        id={p.id}
        kind={kind}
        multiple={multiple}
        value={p.data as string | string[] | undefined}
        initialOptions={labelsFor(p.config, p.path)}
        disabled={!p.enabled}
        status={status(p)}
        aria-label={p.label}
        onChange={(v) => set(p, Array.isArray(v) && v.length === 0 ? undefined : v)}
      />
    )
  }

const upload =
  (multiple: boolean): InputFn =>
  (p) => {
    const f = (fs(p.schema)['x-zeokeel-file'] ?? {}) as { accept?: string[]; maxCount?: number }
    return (
      <FileUpload
        id={p.id}
        target={{ object: objectOf(p.config), field: p.path.split('.')[0] ?? p.path }}
        multiple={multiple}
        accept={f.accept}
        maxCount={f.maxCount}
        value={p.data as string | string[] | undefined}
        initialOptions={labelsFor(p.config, p.path)}
        disabled={!p.enabled}
        onChange={(v) => set(p, Array.isArray(v) && v.length === 0 ? undefined : v)}
      />
    )
  }

/** camera：拍照上传到附件字段（ADR-098），压缩与水印在上传前完成。 */
const camera: InputFn = (p) => {
  const s = fs(p.schema)
  const f = (s['x-zeokeel-file'] ?? {}) as { maxCount?: number }
  const dev = deviceOf(p.config)
  const wm = ui(s).watermark
  const labels = labelsFor(p.config, p.path)
  return (
    <CameraInput
      id={p.id}
      target={{ object: objectOf(p.config), field: p.path.split('.')[0] ?? p.path }}
      multiple={s.type === 'array'}
      {...(f.maxCount !== undefined ? { maxCount: f.maxCount } : {})}
      value={p.data as string | string[] | undefined}
      {...(labels ? { initialOptions: labels } : {})}
      disabled={!p.enabled}
      {...(wm ? { watermark: wm } : {})}
      {...(dev?.user ? { user: dev.user } : {})}
      {...(dev?.timeZone ? { timeZone: dev.timeZone } : {})}
      onChange={(v) => set(p, Array.isArray(v) && v.length === 0 ? undefined : v)}
    />
  )
}

const location: InputFn = (p) => {
  const max = ui(fs(p.schema)).location?.maxAccuracy
  return (
    <LocationInput
      id={p.id}
      value={p.data}
      disabled={!p.enabled}
      {...(max !== undefined ? { maxAccuracy: max } : {})}
      onChange={(v) => set(p, v)}
    />
  )
}

const richtext: InputFn = (p) => (
  <RichTextEditor
    id={p.id}
    aria-label={p.label}
    value={typeof p.data === 'string' ? p.data : ''}
    disabled={!p.enabled}
    onChange={(html) => set(p, html === '' ? undefined : html)}
  />
)

function JsonInput({ p }: { p: Props }) {
  const { t } = useTranslation()
  const [textValue, setText] = useState(() => formatJson(p.data))
  const [bad, setBad] = useState(false)
  return (
    <>
      <Input.TextArea
        id={p.id}
        value={textValue}
        disabled={!p.enabled}
        status={bad || p.errors ? 'error' : undefined}
        autoSize={{ minRows: 4, maxRows: 16 }}
        style={{ fontFamily: 'monospace' }}
        onChange={(e) => {
          setText(e.target.value)
          const r = parseJsonInput(e.target.value)
          setBad(!r.ok)
          if (r.ok) p.handleChange(p.path, r.value)
        }}
      />
      {bad && <Typography.Text type="danger">{t('form.invalidJson')}</Typography.Text>}
    </>
  )
}

function ReadonlyValue({ p }: { p: Props }) {
  const { t } = useTranslation()
  const v = p.data
  return v === undefined || v === null || v === '' ? (
    <Typography.Text type="secondary">{t('form.autonumber')}</Typography.Text>
  ) : (
    <Typography.Text id={p.id}>{String(v)}</Typography.Text>
  )
}

const INPUTS: Record<Widget, InputFn> = {
  input: text(),
  textarea,
  richtext,
  number,
  money,
  percent,
  switch: toggle,
  date: picker('date'),
  datetime: picker('datetime'),
  time: picker('time'),
  select: select(false),
  multiselect: select(true),
  user: entity('user', false),
  multiuser: entity('user', true),
  department: entity('department', false),
  record: entity('record', false),
  multirecord: entity('record', true),
  upload: upload(false),
  multiupload: upload(true),
  email: text('email'),
  phone: text('tel'),
  url: text('url'),
  json: (p) => <JsonInput p={p} />,
  readonly: (p) => <ReadonlyValue p={p} />,
  // 扫码在桌面端退化为文本输入（ADR-098）
  scan: text(),
  location,
  camera,
}

/** 明细子表单元格的输入属性：与控件相同，另带所在行的数据（级联条件）。 */
export type CellProps = Pick<
  ControlProps,
  'id' | 'path' | 'data' | 'enabled' | 'errors' | 'label' | 'handleChange' | 'config'
> & {
  schema: JsonSchema & FieldSchema
  rowData?: Record<string, unknown>
}

/** cellInput：明细子表单元格中按 widget 渲染的输入（与表单控件同一套，不含标签与错误外壳）。 */
export function cellInput(widget: Widget, p: CellProps): ReactNode {
  return INPUTS[widget](p as unknown as Props)
}

function ControlImpl(p: ControlProps) {
  const widget = widgetOf(fs(p.schema)) ?? 'input'
  return (
    <Shell p={p as Props} widget={widget}>
      {INPUTS[widget](p as Props)}
    </Shell>
  )
}

const ZeoKeelControl = withJsonFormsControlProps(ControlImpl)

/** 控件渲染器：每个 widget 一个 tester（按字段的 widgetOf 选择），组件按 widget 渲染对应输入。 */
export const controlRenderers: JsonFormsRendererRegistryEntry[] = (Object.keys(INPUTS) as Widget[]).map((w) => ({
  tester: rankWith(
    10,
    and(
      isControl,
      schemaMatches((s) => widgetOf(fs(s)) === w),
    ),
  ),
  renderer: ZeoKeelControl,
}))
