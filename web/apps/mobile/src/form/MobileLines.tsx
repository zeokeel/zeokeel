// 移动端的组成明细（ADR-060，规格第 12.6 节）：明细显示为卡片列表（行号、标题与几个关键字段），
// 点击卡片在底部弹层中编辑这一行（与单据表单同一套控件），可删除；底部 "添加一行" 与合计。
import { useTranslation } from '@zeokeel/i18n'
import {
  type Ajv,
  copyRow,
  newRow,
  rowErrors,
  subtableColumns,
  subtableMeta,
  subtableTotals,
} from '@zeokeel/jsonforms-antd'
import {
  defaultUiSchema,
  type FieldMeta,
  type FieldSchema,
  fieldsOf,
  formatValue,
  type ObjectSchema,
  useFormatOptions as useFormat,
} from '@zeokeel/renderer'
import { tokens } from '@zeokeel/ui'
import type { ErrorObject } from 'ajv'
import { Button, Dialog, Popup } from 'antd-mobile'
import { type CSSProperties, useMemo, useState } from 'react'
import { MobileForm } from './MobileForm.tsx'

type Rec = Record<string, unknown>
const isObj = (v: unknown): v is Rec => v !== null && typeof v === 'object' && !Array.isArray(v)

export interface MobileLinesProps {
  name: string
  label: string
  /** 单据 schema 中的明细数组属性。 */
  schema: FieldSchema
  value: unknown
  onChange: (rows: Rec[]) => void
  readOnly: boolean
  object: string
  ajv: Ajv
  /** 整张表单的错误（按 /<关系>/<行号>/<字段> 分到各行）。 */
  errors: readonly ErrorObject[]
}

const card: CSSProperties = {
  display: 'block',
  width: '100%',
  textAlign: 'start',
  padding: '10px 12px',
  marginBottom: tokens.space[2],
  border: '1px solid var(--adm-color-border, #eee)',
  borderRadius: tokens.radius.card,
  background: 'var(--adm-color-background, #fff)',
  font: 'inherit',
  color: 'inherit',
}

/** 卡片上显示的字段：标题字段之外的前 3 个有值字段。 */
function summaryFields(fields: readonly FieldMeta[], titleField: string | undefined): FieldMeta[] {
  return fields.filter((f) => f.name !== titleField && f.type !== 'richtext' && f.type !== 'json').slice(0, 4)
}

export function MobileLines(p: MobileLinesProps) {
  const { t } = useTranslation()
  const fmt = useFormat()
  const meta = subtableMeta(p.schema as never)
  const items = (p.schema.items ?? { type: 'object' }) as unknown as ObjectSchema
  const fields = useMemo(() => fieldsOf(items), [items])
  const ui = useMemo(() => defaultUiSchema(items), [items])
  const rows: Rec[] = Array.isArray(p.value) ? (p.value as unknown[]).filter(isObj) : []
  const max = meta.maxItems ?? 0
  const canAdd = !p.readOnly && (max === 0 || rows.length < max)
  const errs = rowErrors(p.name, p.errors)
  const [editing, setEditing] = useState<number | null>(null)
  const titleMeta = fields.find((f) => f.name === meta.titleField)
  const shown = summaryFields(fields, meta.titleField)
  const totals = meta.totals?.length ? subtableTotals(subtableColumns(p.schema as never), meta.totals, rows) : {}

  const setRow = (i: number, r: Rec) => p.onChange(rows.map((x, j) => (j === i ? r : x)))
  const remove = async (i: number) => {
    const ok = await Dialog.confirm({ content: t('lines.removeConfirm', { n: i + 1 }) })
    if (!ok) return
    setEditing(null)
    p.onChange(rows.filter((_, j) => j !== i))
  }
  const add = () => {
    p.onChange([...rows, newRow()])
    setEditing(rows.length)
  }
  const current = editing !== null ? rows[editing] : undefined
  // 行编辑弹层中的错误：去掉 /<关系>/<行号> 前缀
  const rowErrs =
    editing === null
      ? []
      : p.errors
          .filter(
            (e) => e.instancePath.startsWith(`/${p.name}/${editing}/`) || e.instancePath === `/${p.name}/${editing}`,
          )
          .map((e) => ({ ...e, instancePath: e.instancePath.slice(`/${p.name}/${editing}`.length) }))

  return (
    <div data-subtable={p.name}>
      {rows.length === 0 && (
        <div className="m-hint" data-lines-empty>
          {t('lines.empty')}
        </div>
      )}
      {rows.map((r, i) => {
        const re = errs.rows.get(i)
        const n = re ? Object.values(re).reduce((a, x) => a + x.length, 0) : 0
        const title = titleMeta ? formatValue(titleMeta, r[titleMeta.name], fmt) : ''
        return (
          <button
            type="button"
            key={typeof r.id === 'string' ? r.id : typeof r._key === 'string' ? r._key : i}
            style={{ ...card, ...(n > 0 ? { borderColor: 'var(--m-error, #ff3141)' } : {}) }}
            data-line-card={i}
            disabled={p.readOnly && shown.length === 0}
            onClick={() => setEditing(i)}
          >
            <div style={{ display: 'flex', justifyContent: 'space-between', gap: tokens.space[2] }}>
              <strong>
                {t('lines.rowNo', { n: i + 1 })}
                {title ? ` · ${title}` : ''}
              </strong>
              {!p.readOnly && <span style={{ color: 'var(--adm-color-weak, #999)' }}>{t('lines.tapToEdit')}</span>}
            </div>
            {shown.map((f) => {
              const v = formatValue(f, r[f.name], fmt)
              return v ? (
                <div
                  key={f.name}
                  style={{ color: 'var(--adm-color-text-secondary, #666)', fontSize: tokens.font.size.compact }}
                >
                  {f.title}：{v}
                </div>
              ) : null
            })}
            {n > 0 && (
              <div style={{ color: 'var(--m-error, #ff3141)', fontSize: tokens.font.size.compact }} data-line-error={i}>
                {t('lines.rowHasErrors', { count: n })}
              </div>
            )}
          </button>
        )
      })}
      {Object.keys(totals).length > 0 && rows.length > 0 && (
        <div className="m-hint" data-lines-total>
          {t('lines.total')}：
          {Object.entries(totals)
            .map(([k, v]) => {
              const f = fields.find((x) => x.name === k)
              return f ? `${f.title} ${formatValue(f, v, fmt)}` : ''
            })
            .filter(Boolean)
            .join('，')}
        </div>
      )}
      {errs.table.length > 0 && (
        <div style={{ color: 'var(--m-error, #ff3141)', fontSize: tokens.font.size.compact }} role="alert">
          {errs.table.join('；')}
        </div>
      )}
      {!p.readOnly && (
        <Button block fill="outline" size="small" disabled={!canAdd} data-action="add-row" onClick={add}>
          + {t('lines.add')}
          {max > 0 ? `（${t('lines.countMax', { count: rows.length, max })}）` : ''}
        </Button>
      )}
      <Popup
        visible={current !== undefined}
        onMaskClick={() => setEditing(null)}
        bodyStyle={{ maxHeight: '85vh', overflowY: 'auto' }}
        destroyOnClose
      >
        {current !== undefined && editing !== null && (
          <>
            <div className="m-popup-title">
              {p.label} · {t('lines.editRow', { n: editing + 1 })}
            </div>
            <MobileForm
              schema={p.readOnly ? readOnlySchema(items) : items}
              uischema={ui}
              data={current}
              onChange={(d) => setRow(editing, d)}
              ajv={p.ajv}
              object={p.object}
              errors={rowErrs}
              showErrors={rowErrs.length > 0}
            />
            <div className="m-footer">
              {!p.readOnly && (
                <>
                  <Button color="danger" fill="outline" data-action="remove-row" onClick={() => void remove(editing)}>
                    {t('lines.remove')}
                  </Button>
                  <Button
                    fill="outline"
                    data-action="copy-row"
                    disabled={!canAdd}
                    onClick={() => {
                      p.onChange([...rows.slice(0, editing + 1), copyRow(current), ...rows.slice(editing + 1)])
                      setEditing(editing + 1)
                    }}
                  >
                    {t('lines.copy')}
                  </Button>
                </>
              )}
              <Button color="primary" data-action="row-done" onClick={() => setEditing(null)}>
                {t('lines.done')}
              </Button>
            </div>
          </>
        )}
      </Popup>
    </div>
  )
}

function readOnlySchema(s: ObjectSchema): ObjectSchema {
  const props: Record<string, FieldSchema> = {}
  for (const [k, v] of Object.entries(s.properties ?? {})) props[k] = { ...v, readOnly: true }
  return { ...s, properties: props }
}
