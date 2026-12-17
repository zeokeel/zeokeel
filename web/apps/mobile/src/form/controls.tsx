// 移动端表单控件（antd-mobile）。值的 JSON 表示与桌面端一致（第 5.5.4 节）。
import { useTranslation } from '@zeokeel/i18n'
import { parseJsonInput } from '@zeokeel/jsonforms-antd'
import { type FieldMeta, type FieldSchema, formatValue, useFormatOptions as useFormat } from '@zeokeel/renderer'
import { debounce, mergeOptions, type Option, useCascadeClear, useCascadeTarget, usePickerSource } from '@zeokeel/ui'
import {
  Button,
  CheckList,
  DatePicker,
  Input,
  Picker,
  Popup,
  SearchBar,
  Selector,
  Switch,
  TextArea,
  Toast,
} from 'antd-mobile'
import { type ReactNode, useEffect, useMemo, useState } from 'react'
import { CameraControl, LocationControl, ScanRefControl, ScanTextControl } from './device.tsx'
import {
  type ControlKind,
  dateFromValue,
  dateToValue,
  fromDecimalInput,
  fromPercentText,
  idsOf,
  pickerTarget,
  timeFromValue,
  timeToValue,
  toPercentText,
} from './model.ts'

export interface ControlProps {
  kind: ControlKind
  meta: FieldMeta
  value: unknown
  onChange: (v: unknown) => void
  readOnly: boolean
  object: string
  /** 选择器、附件字段已选项的显示名。 */
  labels?: readonly Option[]
  /** 整个表单的当前值（级联选择按上游字段筛选，ADR-051）。 */
  data?: Readonly<Record<string, unknown>>
  /** 控件 id：表单项的 label for 指向它（a11y）。 */
  id?: string
  /** 字段标题：不能经 label for 关联的控件（开关、多选）用作 aria-label。 */
  ariaLabel?: string
}

const emptyToUndef = (s: string) => (s === '' ? undefined : s)

/** 点击打开弹层的取值框：显示当前值或占位文字。 */
function Trigger({ text, onOpen, readOnly, id }: { text: string; onOpen: () => void; readOnly: boolean; id?: string }) {
  const { t } = useTranslation()
  return (
    <button
      id={id}
      type="button"
      className="m-trigger"
      data-empty={text === '' ? 'true' : undefined}
      disabled={readOnly}
      onClick={onOpen}
    >
      {text === '' ? t('mobile.select') : text}
    </button>
  )
}

function inputType(s: FieldSchema): 'text' | 'email' | 'tel' | 'url' {
  const w = (s['x-zeokeel-ui'] as { widget?: string } | undefined)?.widget
  const t = s['x-zeokeel-type']
  if (w === 'email' || t === 'email' || s.format === 'email') return 'email'
  if (w === 'phone' || t === 'phone') return 'tel'
  if (w === 'url' || t === 'url' || s.format === 'uri') return 'url'
  return 'text'
}

function PercentInput({ value, onChange, readOnly, id }: Pick<ControlProps, 'value' | 'onChange' | 'readOnly' | 'id'>) {
  const [text, setText] = useState(() => toPercentText(value))
  return (
    <div className="m-suffix">
      <Input
        id={id}
        value={text}
        inputMode="decimal"
        readOnly={readOnly}
        onChange={(s) => {
          setText(s)
          onChange(fromPercentText(s))
        }}
      />
      <span>%</span>
    </div>
  )
}

function DateControl({ kind, value, onChange, readOnly, meta, id }: ControlProps & { kind: 'date' | 'datetime' }) {
  const [open, setOpen] = useState(false)
  const fmt = useFormat()
  const d = dateFromValue(kind, value)
  return (
    <>
      <Trigger id={id} text={formatValue(meta, value, fmt)} readOnly={readOnly} onOpen={() => setOpen(true)} />
      <DatePicker
        visible={open}
        precision={kind === 'date' ? 'day' : 'minute'}
        {...(d ? { value: d } : {})}
        onClose={() => setOpen(false)}
        onConfirm={(v) => onChange(dateToValue(kind, v))}
      />
    </>
  )
}

const range = (n: number) => Array.from({ length: n }, (_, i) => String(i).padStart(2, '0'))
const TIME_COLUMNS = [range(24), range(60), range(60)].map((c) => c.map((v) => ({ label: v, value: v })))

function TimeControl({ value, onChange, readOnly, id }: ControlProps) {
  const [open, setOpen] = useState(false)
  return (
    <>
      <Trigger id={id} text={typeof value === 'string' ? value : ''} readOnly={readOnly} onOpen={() => setOpen(true)} />
      <Picker
        visible={open}
        columns={TIME_COLUMNS}
        value={timeFromValue(value)}
        onClose={() => setOpen(false)}
        onConfirm={(v) => onChange(timeToValue(v))}
      />
    </>
  )
}

function SelectControl({ meta, value, onChange, readOnly, id }: ControlProps) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const fmt = useFormat()
  const columns = [
    [{ label: t('mobile.clear'), value: '' }, ...meta.options.map((o) => ({ label: o.title, value: o.value }))],
  ]
  return (
    <>
      <Trigger id={id} text={formatValue(meta, value, fmt)} readOnly={readOnly} onOpen={() => setOpen(true)} />
      <Picker
        visible={open}
        columns={columns}
        value={[typeof value === 'string' ? value : '']}
        onClose={() => setOpen(false)}
        onConfirm={(v) => onChange(emptyToUndef(String(v[0] ?? '')))}
      />
    </>
  )
}

function JsonControl({ value, onChange, readOnly, id }: Pick<ControlProps, 'value' | 'onChange' | 'readOnly' | 'id'>) {
  const { t } = useTranslation()
  const [text, setText] = useState(() => (value === undefined || value === null ? '' : JSON.stringify(value, null, 2)))
  return (
    <TextArea
      id={id}
      value={text}
      readOnly={readOnly}
      autoSize={{ minRows: 3, maxRows: 10 }}
      onChange={setText}
      onBlur={() => {
        const r = parseJsonInput(text)
        if (r.ok) onChange(r.value)
        else Toast.show({ content: t('form.invalidJson') })
      }}
    />
  )
}

/** 人员、部门、记录选择：弹层内搜索，单选或多选（数据来源与桌面端相同，第 12.3.3 节）。 */
function EntityPicker({ meta, value, onChange, readOnly, labels, data }: ControlProps) {
  const { t } = useTranslation()
  const source = usePickerSource()
  const spec = pickerTarget(meta.schema)
  const ids = idsOf(value)
  // 级联选择：搜索带上游字段的条件；上游变化后清掉不再匹配的已选值（ADR-051）
  const cascade = useCascadeTarget(spec?.kind === 'record' ? spec.target : undefined, data)
  const cleared = useCascadeClear(source, cascade, ids, (kept) =>
    onChange(spec?.multiple ? (kept.length > 0 ? kept : undefined) : kept[0]),
  )
  const [known, setKnown] = useState<Option[]>(() => [...(labels ?? [])])
  const [open, setOpen] = useState(false)
  const [found, setFound] = useState<Option[]>([])
  const [draft, setDraft] = useState<string[]>(ids)
  const idKey = ids.join(',')

  // 补齐已选 ID 的显示名
  useEffect(() => {
    if (!spec) return
    const missing = idKey.split(',').filter((id) => id !== '' && !known.some((o) => o.value === id))
    if (missing.length === 0) return
    const ac = new AbortController()
    source
      .resolve(spec.kind, missing, spec.target, ac.signal)
      .then((r) => setKnown((k) => mergeOptions(k, r)))
      .catch(() => {})
    return () => ac.abort()
  }, [idKey, source, spec, known])

  const search = useMemo(
    () =>
      debounce((q: string) => {
        if (!spec) return
        source
          .search(spec.kind, q, spec.kind === 'record' ? cascade : spec.target)
          .then(setFound)
          .catch(() => setFound([]))
      }, 300),
    [source, spec, cascade],
  )
  useEffect(() => () => search.cancel(), [search])

  if (!spec) return null
  const label = (id: string) => known.find((o) => o.value === id)?.label ?? id
  const options = mergeOptions(
    draft.map((id) => ({ value: id, label: label(id) })),
    found,
  )
  return (
    <>
      <Trigger
        text={ids.map(label).join('、')}
        readOnly={readOnly}
        onOpen={() => {
          setDraft(ids)
          setOpen(true)
          search('')
        }}
      />
      {cleared && (
        <div className="m-hint" data-cascade-cleared>
          {t('ui.cascadeCleared')}
        </div>
      )}
      <Popup visible={open} onMaskClick={() => setOpen(false)} bodyStyle={{ height: '70vh' }} destroyOnClose>
        <div className="m-picker">
          <SearchBar placeholder={t('ui.search')} onChange={(q) => search(q)} />
          <div className="m-picker-list">
            <CheckList
              multiple={spec.multiple}
              value={draft}
              onChange={(v) => {
                const next = v.map(String)
                setDraft(next)
                setKnown((k) =>
                  mergeOptions(
                    k,
                    found.filter((o) => next.includes(o.value)),
                  ),
                )
                if (!spec.multiple) {
                  onChange(next[0])
                  setOpen(false)
                }
              }}
            >
              {options.map((o) => (
                <CheckList.Item key={o.value} value={o.value}>
                  {o.label}
                </CheckList.Item>
              ))}
            </CheckList>
          </div>
          <div className="m-picker-actions">
            <Button
              onClick={() => {
                onChange(undefined)
                setOpen(false)
              }}
            >
              {t('mobile.clear')}
            </Button>
            {spec.multiple && (
              <Button
                color="primary"
                onClick={() => {
                  onChange(draft.length ? draft : undefined)
                  setOpen(false)
                }}
              >
                {t('mobile.done')}
              </Button>
            )}
          </div>
        </div>
      </Popup>
    </>
  )
}

/** 附件：选择文件后经 <app>.file.upload 上传（第 13.1.3 节），值为文件 ID。 */
function FileControl({ meta, value, onChange, readOnly, labels, object }: ControlProps) {
  const { t } = useTranslation()
  const source = usePickerSource()
  const multiple = meta.schema.type === 'array'
  const ids = idsOf(value)
  const [names, setNames] = useState<Option[]>(() => [...(labels ?? [])])
  const [busy, setBusy] = useState(false)
  const name = (id: string) => names.find((o) => o.value === id)?.label ?? id
  return (
    <div className="m-files">
      {ids.map((id) => (
        <div key={id} className="m-file">
          <span>{name(id)}</span>
          {!readOnly && (
            <Button
              size="mini"
              fill="none"
              onClick={() => {
                const rest = ids.filter((x) => x !== id)
                onChange(multiple ? (rest.length ? rest : undefined) : undefined)
              }}
            >
              {t('mobile.clear')}
            </Button>
          )}
        </div>
      ))}
      {!readOnly && (multiple || ids.length === 0) && (
        <label className="m-file-pick">
          {busy ? t('ui.uploading') : t('mobile.fileChoose')}
          <input
            type="file"
            hidden
            disabled={busy}
            onChange={async (e) => {
              const f = e.currentTarget.files?.[0]
              e.currentTarget.value = ''
              if (!f) return
              setBusy(true)
              try {
                const r = await source.upload({ object, field: meta.name }, f)
                setNames((n) => mergeOptions(n, [{ value: r.id, label: r.name }]))
                onChange(multiple ? [...ids, r.id] : r.id)
              } catch {
                Toast.show({ content: t('ui.uploadFailed') })
              } finally {
                setBusy(false)
              }
            }}
          />
        </label>
      )}
    </div>
  )
}

function ReadOnlyText({ meta, value, labels }: Pick<ControlProps, 'meta' | 'value' | 'labels'>) {
  const fmt = useFormat()
  const ids = idsOf(value)
  const text =
    labels && labels.length > 0 && ids.length > 0
      ? ids.map((id) => labels.find((o) => o.value === id)?.label ?? id).join('、')
      : formatValue(meta, value, fmt)
  return <div className="m-readonly">{text || '—'}</div>
}

/** Control：按控件种类渲染。只读时以文本显示（选择器显示名称）。 */
export function Control(p: ControlProps): ReactNode {
  const { t } = useTranslation()
  const { kind, value, onChange, readOnly, meta, id, ariaLabel } = p
  if (kind === 'unsupported') {
    return (
      <div>
        <ReadOnlyText meta={meta} value={value} />
        <div className="m-hint">{t('mobile.desktopOnly')}</div>
      </div>
    )
  }
  if (
    kind === 'readonly' ||
    (readOnly && kind !== 'file' && kind !== 'switch' && kind !== 'location' && kind !== 'camera')
  ) {
    if (kind === 'readonly' && (value === undefined || value === null)) {
      return <div className="m-readonly">{meta.type === 'autonumber' ? t('form.autonumber') : '—'}</div>
    }
    return <ReadOnlyText meta={meta} value={value} {...(p.labels ? { labels: p.labels } : {})} />
  }
  switch (kind) {
    case 'input':
      return (
        <Input
          id={id}
          value={typeof value === 'string' ? value : ''}
          type={inputType(meta.schema)}
          clearable
          onChange={(s) => onChange(emptyToUndef(s))}
        />
      )
    case 'textarea':
      return (
        <TextArea
          id={id}
          value={typeof value === 'string' ? value : ''}
          autoSize={{ minRows: 2, maxRows: 8 }}
          onChange={(s) => onChange(emptyToUndef(s))}
        />
      )
    case 'integer':
      return (
        <Input
          id={id}
          value={typeof value === 'number' ? String(value) : ''}
          inputMode="numeric"
          onChange={(s) => {
            const n = Number(s)
            onChange(s.trim() === '' || !Number.isFinite(n) ? undefined : n)
          }}
        />
      )
    case 'decimal':
      return (
        <Input
          id={id}
          value={typeof value === 'string' ? value : typeof value === 'number' ? String(value) : ''}
          inputMode="decimal"
          onChange={(s) => onChange(fromDecimalInput(s))}
        />
      )
    case 'percent':
      return <PercentInput id={id} value={value} onChange={onChange} readOnly={readOnly} />
    case 'switch':
      return (
        <Switch aria-label={ariaLabel} checked={value === true} disabled={readOnly} onChange={(c) => onChange(c)} />
      )
    case 'date':
    case 'datetime':
      return <DateControl {...p} kind={kind} />
    case 'time':
      return <TimeControl {...p} />
    case 'select':
      return <SelectControl {...p} />
    case 'multiselect':
      return (
        <Selector
          aria-label={ariaLabel}
          multiple
          options={meta.options.map((o) => ({ label: o.title, value: o.value }))}
          value={idsOf(value)}
          onChange={(v) => onChange(v.length ? v : undefined)}
        />
      )
    case 'picker':
      return <EntityPicker {...p} />
    case 'file':
      return <FileControl {...p} />
    case 'json':
      return <JsonControl id={id} value={value} onChange={onChange} readOnly={readOnly} />
    case 'scan':
      return meta.schema['x-zeokeel-ref'] !== undefined ? (
        <ScanRefControl {...p} picker={<EntityPicker {...p} />} />
      ) : (
        <ScanTextControl {...p} />
      )
    case 'location':
      return <LocationControl {...p} />
    case 'camera':
      return <CameraControl {...p} />
    default:
      return null
  }
}
