// 明细子表控件（组成关系，ADR-060，规格第 12.3.3 节）：单据表单中逐行录入明细。
// 行内编辑复用表单控件；增删、复制行；回车在行间移动（最后一行回车新增）；行级错误标红并可从错误汇总定位到单元格；
// 合计行实时预估（权威值为单据上的汇总字段）；单据不可编辑时只读。行组件按行记忆化，录入一格只重渲染该行。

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
import { isRecord } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import type { ErrorObject } from 'ajv'
import { Button, Form, Tooltip, Typography } from 'antd'
import { type KeyboardEvent, memo, useCallback, useMemo, useRef, useState } from 'react'
import { cellInput } from './controls.tsx'
import { ajvMessage } from './messages.ts'
import {
  allowAutoFocus,
  copyRow,
  isComposition,
  moveTarget,
  newRow,
  rowErrors,
  type SubtableColumn,
  subtableColumns,
  subtableMeta,
  subtableTotals,
} from './subtable.ts'
import type { FieldSchema } from './widgets.ts'

type Rec = Record<string, unknown>

/** 子表样式：只用设计 token（--zk-*）；React 19 按 href 去重，多张子表只注入一次。 */
const CSS = `
.zk-subtable-wrap{overflow-x:auto;border:1px solid var(--zk-color-border,#E3E5EA);border-radius:var(--zk-radius-card,8px);background:var(--zk-color-bg-container,#fff)}
.zk-subtable{width:100%;border-collapse:separate;border-spacing:0;font-variant-numeric:tabular-nums}
.zk-subtable th{position:sticky;top:0;z-index:1;background:var(--zk-color-bg-sider,#FAFBFC);color:var(--zk-color-text-secondary,#4E5669);font-weight:var(--zk-font-weight-medium,500);text-align:start;padding:var(--zk-space-2,8px);border-bottom:1px solid var(--zk-color-border,#E3E5EA);white-space:nowrap}
.zk-subtable td{padding:var(--zk-space-1,4px) var(--zk-space-2,8px);border-bottom:1px solid var(--zk-color-split,#EDEFF2);vertical-align:top}
.zk-subtable tbody tr:last-child td{border-bottom:none}
.zk-subtable tr[data-row-error] td{background:var(--zk-status-red-bg,#FDEEEE)}
.zk-subtable tr[data-row-error] td:first-child{box-shadow:inset 3px 0 0 var(--zk-color-error,#C8322F)}
.zk-subtable .zk-num{text-align:end}
.zk-subtable .zk-no{width:48px;color:var(--zk-color-text-tertiary,#697184);text-align:center;padding-top:var(--zk-space-2,8px)}
.zk-subtable .zk-ops{width:1%;white-space:nowrap}
.zk-subtable .zk-ro{display:block;padding:5px 0;min-height:32px;color:var(--zk-color-text,#1D2129)}
.zk-subtable .zk-cell-error{display:block;color:var(--zk-color-error,#C8322F);font-size:var(--zk-font-size-xs,12px);line-height:var(--zk-font-line-height-xs,20px)}
.zk-subtable tfoot td{background:var(--zk-color-bg-sider,#FAFBFC);font-weight:var(--zk-font-weight-medium,500);border-top:1px solid var(--zk-color-border,#E3E5EA);padding:var(--zk-space-2,8px)}
.zk-subtable-bar{display:flex;align-items:center;gap:var(--zk-space-3,12px);flex-wrap:wrap;margin-top:var(--zk-space-2,8px)}
.zk-subtable-empty{padding:var(--zk-space-6,24px);text-align:center;color:var(--zk-color-text-tertiary,#697184)}
`

const WIDTH: Partial<Record<string, number>> = {
  record: 200,
  multirecord: 220,
  user: 160,
  department: 160,
  select: 140,
  multiselect: 180,
  date: 150,
  datetime: 190,
  time: 120,
  number: 110,
  money: 130,
  percent: 100,
  switch: 64,
  textarea: 200,
}

/** 只读单元格的显示：枚举取显示名，金额按千分位，布尔为是 / 否。 */
function display(col: SubtableColumn, v: unknown, t: (k: string) => string): string {
  if (v === undefined || v === null || v === '') return ''
  const s = col.schema
  const opts = (s.oneOf ?? s.items?.oneOf) as ReadonlyArray<{ const?: unknown; title?: string }> | undefined
  if (opts) {
    const list = Array.isArray(v) ? v : [v]
    return list.map((x) => opts.find((o) => o.const === x)?.title ?? String(x)).join('、')
  }
  if (typeof v === 'boolean') return v ? t('common.yes') : t('common.no')
  if (col.widget === 'money' && typeof v === 'string') {
    const [i = '', f] = v.split('.')
    return `${i.replace(/\B(?=(\d{3})+(?!\d))/g, ',')}${f !== undefined ? `.${f}` : ''}`
  }
  if (col.widget === 'percent' && typeof v === 'number') return `${Number((v * 100).toPrecision(12))}%`
  return Array.isArray(v) ? v.join('、') : String(v)
}

interface RowProps {
  path: string
  index: number
  row: Rec
  columns: readonly SubtableColumn[]
  errors: Record<string, string[]> | undefined
  /** errors 的摘要：行记忆化按它比较。 */
  errorKey: string
  editable: boolean
  canAdd: boolean
  config: unknown
  onCell: (index: number, field: string, value: unknown) => void
  onCopy: (index: number, from: Element | null) => void
  onRemove: (index: number) => void
}

const SubtableRow = memo(
  function SubtableRow(p: RowProps) {
    const { t } = useTranslation()
    const n = p.index + 1
    const errCount = p.errors ? Object.values(p.errors).reduce((a, x) => a + x.length, 0) : 0
    return (
      <tr data-row={p.index} {...(errCount > 0 ? { 'data-row-error': '' } : {})}>
        <td className="zk-no">
          {errCount > 0 ? (
            <Tooltip title={t('lines.rowHasErrors', { count: errCount })}>
              <span style={{ color: 'var(--zk-color-error, #C8322F)', fontWeight: 600 }}>{n}</span>
            </Tooltip>
          ) : (
            n
          )}
        </td>
        {p.columns.map((c, ci) => {
          const cellPath = `${p.path}.${p.index}.${c.name}`
          const errs = p.errors?.[c.name]
          const id = `${p.path}-${p.index}-${c.name}`
          return (
            <td
              key={c.name}
              className={c.numeric ? 'zk-num' : undefined}
              data-field={cellPath}
              data-col={ci}
              style={{ minWidth: WIDTH[c.widget] ?? 160 }}
            >
              {p.editable && c.editable ? (
                cellInput(c.widget, {
                  id,
                  path: cellPath,
                  data: p.row[c.name],
                  enabled: true,
                  errors: errs ? errs.join('；') : '',
                  label: `${t('lines.rowNo', { n })} ${c.title}`,
                  schema: c.schema as JsonSchema & FieldSchema,
                  config: p.config,
                  rowData: p.row,
                  handleChange: (_: string, v: unknown) => p.onCell(p.index, c.name, v),
                })
              ) : c.widget === 'record' || c.widget === 'multirecord' || c.widget === 'user' ? (
                cellInput(c.widget, {
                  id,
                  path: cellPath,
                  data: p.row[c.name],
                  enabled: false,
                  errors: '',
                  label: c.title,
                  schema: c.schema as JsonSchema & FieldSchema,
                  config: p.config,
                  rowData: p.row,
                  handleChange: () => {},
                })
              ) : (
                <span className="zk-ro" id={id}>
                  {display(c, p.row[c.name], t) || (
                    <Typography.Text type="secondary">
                      {(c.schema['x-zeokeel-ui'] as { placeholder?: string } | undefined)?.placeholder ?? ''}
                    </Typography.Text>
                  )}
                </span>
              )}
              {errs && (
                <span role="alert" className="zk-cell-error" data-cell-error={cellPath}>
                  {errs.join('；')}
                </span>
              )}
            </td>
          )
        })}
        {p.editable && (
          <td className="zk-ops">
            <Button
              size="small"
              type="link"
              data-action="copy-row"
              aria-label={t('lines.copyRow', { n })}
              disabled={!p.canAdd}
              onClick={(e) => p.onCopy(p.index, e.currentTarget)}
            >
              {t('lines.copy')}
            </Button>
            <Button
              size="small"
              type="link"
              danger
              data-action="remove-row"
              aria-label={t('lines.removeRow', { n })}
              onClick={() => p.onRemove(p.index)}
            >
              {t('lines.remove')}
            </Button>
          </td>
        )}
      </tr>
    )
  },
  (a, b) =>
    a.row === b.row &&
    a.index === b.index &&
    a.errorKey === b.errorKey &&
    a.editable === b.editable &&
    a.canAdd === b.canAdd &&
    a.columns === b.columns &&
    a.config === b.config &&
    a.path === b.path,
)

/** 当前应显示的错误：ValidateAndHide 时只显示额外错误（规则、后端），与 JSON Forms 控件一致。 */
function visibleErrors(core: unknown): ErrorObject[] {
  const c = (core ?? {}) as { errors?: ErrorObject[]; additionalErrors?: ErrorObject[]; validationMode?: string }
  const extra = c.additionalErrors ?? []
  return c.validationMode === 'ValidateAndHide' ? extra : [...(c.errors ?? []), ...extra]
}

/** 新行的默认值：明细字段的常量默认值（运行时默认值 $me 等由服务端填）。 */
function rowDefaults(columns: readonly SubtableColumn[]): Rec {
  const out: Rec = {}
  for (const c of columns) {
    const d = c.schema.default
    if (d === undefined || !c.editable || (typeof d === 'string' && d.startsWith('$'))) continue
    out[c.name] = structuredClone(d)
  }
  return out
}

function SubtableImpl(p: ControlProps) {
  const { t } = useTranslation()
  const ctx = useJsonForms()
  const s = p.schema as unknown as FieldSchema
  const meta = subtableMeta(s)
  const columns = useMemo(() => subtableColumns(s), [s])
  const rows: Rec[] = Array.isArray(p.data) ? (p.data as unknown[]).filter(isRecord) : []
  const editable = p.enabled && s.readOnly !== true
  const max = meta.maxItems ?? 0
  const canAdd = editable && (max === 0 || rows.length < max)
  const instance = `/${p.path.split('.').join('/')}`
  const errs = rowErrors(
    instance.slice(1),
    visibleErrors(ctx.core).map((e) => ({ ...e, message: ajvMessage(e, (k, o) => t(k, o)) })),
  )
  const tableRef = useRef<HTMLDivElement>(null)
  const [removed, setRemoved] = useState<{ row: Rec; index: number } | null>(null)

  // 最新的数据与 handleChange：行回调保持稳定，行组件才能记忆化
  const latest = useRef({ rows, handle: p.handleChange, path: p.path })
  latest.current = { rows, handle: p.handleChange, path: p.path }
  const set = useCallback((next: Rec[]) => latest.current.handle(latest.current.path, next), [])
  const onCell = useCallback((i: number, field: string, v: unknown) => {
    const cur = latest.current.rows
    const row = cur[i]
    if (!row) return
    const next = [...cur]
    const r = { ...row }
    if (v === undefined || v === null || v === '') delete r[field]
    else r[field] = v
    next[i] = r
    latest.current.handle(latest.current.path, next)
  }, [])
  const defaults = useMemo(() => rowDefaults(columns), [columns])
  const add = useCallback(
    (focus = true, from: Element | null = null) => {
      const cur = latest.current.rows
      set([...cur, newRow(defaults)])
      if (focus) focusCell(tableRef.current, cur.length, firstEditable(columns), from)
    },
    [set, defaults, columns],
  )
  const onCopy = useCallback(
    (i: number, from: Element | null = null) => {
      const cur = latest.current.rows
      const row = cur[i]
      if (!row) return
      set([...cur.slice(0, i + 1), copyRow(row), ...cur.slice(i + 1)])
      focusCell(tableRef.current, i + 1, firstEditable(columns), from)
    },
    [set, columns],
  )
  const onRemove = useCallback(
    (i: number) => {
      const cur = latest.current.rows
      const row = cur[i]
      if (!row) return
      setRemoved({ row, index: i })
      set(cur.filter((_, j) => j !== i))
    },
    [set],
  )
  const undo = () => {
    if (!removed) return
    const cur = latest.current.rows
    const at = Math.min(removed.index, cur.length)
    set([...cur.slice(0, at), removed.row, ...cur.slice(at)])
    setRemoved(null)
  }

  // 回车：同一列的下一行（最后一行新增一行）；Shift+回车：上一行。下拉、日期等控件自己处理回车
  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key !== 'Enter' || e.nativeEvent.isComposing || e.ctrlKey || e.metaKey || e.altKey) return
    const el = e.target as HTMLElement
    if (el.tagName !== 'INPUT' || el.closest('.ant-select, .ant-picker')) return
    const cell = el.closest<HTMLElement>('td[data-col]')
    const tr = cell?.closest<HTMLElement>('tr[data-row]')
    if (!cell || !tr) return
    const target = moveTarget(Number(tr.dataset.row), latest.current.rows.length, e.shiftKey, canAdd)
    if (!target) return
    e.preventDefault()
    const col = Number(cell.dataset.col)
    if (target.add) {
      set([...latest.current.rows, newRow(defaults)])
    }
    focusCell(tableRef.current, target.row, col, el)
  }

  if (!p.visible) return null
  const totals = meta.totals ?? []
  const sums = totals.length > 0 ? subtableTotals(columns, totals, rows) : {}
  const totalCols = columns.filter((c) => c.name in sums)
  return (
    <Form.Item
      data-widget="subtable"
      data-field={p.path}
      label={
        <span>
          {p.label}
          <Typography.Text type="secondary" style={{ marginInlineStart: 8, fontWeight: 'normal' }}>
            {max > 0 ? t('lines.countMax', { count: rows.length, max }) : t('lines.count', { count: rows.length })}
          </Typography.Text>
        </span>
      }
      required={p.required || (meta.minItems ?? 0) > 0}
      validateStatus={errs.table.length > 0 ? 'error' : undefined}
    >
      <style href="zk-subtable" precedence="default">
        {CSS}
      </style>
      {/* biome-ignore lint/a11y/noStaticElementInteractions: 回车在单元格之间移动（键盘录入明细）；事件来自其中的输入框 */}
      <div className="zk-subtable-wrap" ref={tableRef} onKeyDown={onKeyDown} data-subtable={p.path}>
        <table className="zk-subtable" aria-label={p.label}>
          <thead>
            <tr>
              <th className="zk-no" scope="col">
                {t('lines.no')}
              </th>
              {columns.map((c) => (
                <th key={c.name} scope="col" className={c.numeric ? 'zk-num' : undefined}>
                  {c.title}
                  {c.required && c.editable && editable && (
                    <span aria-hidden="true" style={{ color: 'var(--zk-color-error, #C8322F)', marginInlineStart: 2 }}>
                      *
                    </span>
                  )}
                </th>
              ))}
              {editable && (
                <th className="zk-ops" scope="col">
                  {t('lines.actions')}
                </th>
              )}
            </tr>
          </thead>
          <tbody>
            {rows.length === 0 ? (
              <tr>
                <td colSpan={columns.length + (editable ? 2 : 1)} className="zk-subtable-empty" data-lines-empty>
                  {t('lines.empty')}
                  {editable && (
                    <Typography.Text type="secondary" style={{ display: 'block' }}>
                      {t('lines.emptyHint')}
                    </Typography.Text>
                  )}
                </td>
              </tr>
            ) : (
              rows.map((r, i) => {
                const re = errs.rows.get(i)
                return (
                  <SubtableRow
                    key={typeof r.id === 'string' ? r.id : typeof r._key === 'string' ? r._key : `i${i}`}
                    path={p.path}
                    index={i}
                    row={r}
                    columns={columns}
                    errors={re}
                    errorKey={re ? JSON.stringify(re) : ''}
                    editable={editable}
                    canAdd={canAdd}
                    config={p.config}
                    onCell={onCell}
                    onCopy={onCopy}
                    onRemove={onRemove}
                  />
                )
              })
            )}
          </tbody>
          {totalCols.length > 0 && rows.length > 0 && (
            <tfoot>
              <tr data-lines-total>
                <td className="zk-no">
                  <Tooltip title={t('lines.totalHint')}>
                    <span>{t('lines.total')}</span>
                  </Tooltip>
                </td>
                {columns.map((c) => (
                  <td
                    key={c.name}
                    className={c.numeric ? 'zk-num' : undefined}
                    data-total={c.name in sums ? c.name : undefined}
                  >
                    {c.name in sums ? display(c, sums[c.name], t) : null}
                  </td>
                ))}
                {editable && <td />}
              </tr>
            </tfoot>
          )}
        </table>
      </div>
      {errs.table.length > 0 && (
        <div role="alert" className="ant-form-item-explain-error" style={{ color: 'var(--ant-color-error, #ff4d4f)' }}>
          {errs.table.join('；')}
        </div>
      )}
      <div className="zk-subtable-bar">
        {editable ? (
          <>
            <Tooltip title={canAdd ? undefined : t('lines.full', { max })}>
              <Button
                type="dashed"
                data-action="add-row"
                disabled={!canAdd}
                onClick={(e) => add(true, e.currentTarget)}
              >
                + {t('lines.add')}
              </Button>
            </Tooltip>
            {removed && (
              <Typography.Text type="secondary" data-lines-removed>
                {t('lines.removed', { n: removed.index + 1 })}
                <Button type="link" size="small" data-action="undo-remove" onClick={undo}>
                  {t('lines.undo')}
                </Button>
              </Typography.Text>
            )}
            {rows.length > 0 && (
              <Typography.Text type="secondary" style={{ marginInlineStart: 'auto' }}>
                {t('lines.keyboardHint')}
              </Typography.Text>
            )}
          </>
        ) : (
          rows.length > 0 && (
            <Typography.Text type="secondary" data-lines-readonly>
              {t('lines.readonly')}
            </Typography.Text>
          )
        )}
      </div>
    </Form.Item>
  )
}

function firstEditable(columns: readonly SubtableColumn[]): number {
  const i = columns.findIndex((c) => c.editable)
  return Math.max(i, 0)
}

/**
 * focusCell：渲染后聚焦第 row 行第 col 列的输入（新增的行在下一帧才出现）。
 * 下一帧到达时若焦点已被用户 / 自动化移到别的可编辑控件（例如刚点进新行的另一格），不再抢焦点：
 * 否则会把它正在输入的内容写进旧单元格（快速连续录入丢值）。
 */
function focusCell(root: HTMLElement | null, row: number, col: number, from: Element | null = null, tries = 5): void {
  if (!root || typeof requestAnimationFrame !== 'function') return
  requestAnimationFrame(() => {
    const el = root.querySelector<HTMLElement>(
      `tr[data-row="${row}"] td[data-col="${col}"] input:not([disabled]), tr[data-row="${row}"] td[data-col="${col}"] textarea`,
    )
    if (el) {
      const active = document.activeElement
      const editable =
        active instanceof HTMLElement && active.matches('input, textarea, select, [contenteditable="true"]')
      if (!allowAutoFocus({ editable, isTarget: active === el, isFrom: from !== null && active === from })) return
      el.focus()
      if (el instanceof HTMLInputElement && el.type !== 'checkbox') el.select?.()
    } else if (tries > 0) focusCell(root, row, col, from, tries - 1)
  })
}

const SubtableControl = withJsonFormsControlProps(SubtableImpl)

/** 明细子表渲染器：带 x-zeokeel-composition 的数组属性（优先于其他控件）。 */
export const subtableRenderers: JsonFormsRendererRegistryEntry[] = [
  {
    tester: rankWith(
      30,
      and(
        isControl,
        schemaMatches((sc) => isComposition(sc as unknown as FieldSchema)),
      ),
    ),
    renderer: SubtableControl,
  },
]
