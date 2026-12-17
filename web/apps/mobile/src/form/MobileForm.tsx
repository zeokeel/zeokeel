import { useTranslation } from '@zeokeel/i18n'
import { type Ajv, ajvMessage, REVEAL_FIELD_EVENT } from '@zeokeel/jsonforms-antd'
import {
  errorField,
  type FieldMeta,
  fieldsOf,
  findField,
  firstFieldIn,
  focusField,
  type ObjectSchema,
} from '@zeokeel/renderer'
import type { Option } from '@zeokeel/ui'
import type { ErrorObject } from 'ajv'
import { Form, Tabs } from 'antd-mobile'
import { type ReactNode, useEffect, useId, useMemo, useRef, useState } from 'react'
import { Control } from './controls.tsx'
import { MobileLines } from './MobileLines.tsx'
import { controlNames, errorsByField, fieldWriter, type LayoutNode, layoutTree, validate } from './model.ts'

export interface MobileFormProps {
  /** 表单用的 JSON Schema（已按字段权限处理，见 @zeokeel/renderer formSchema）。 */
  schema: ObjectSchema
  /** 预处理后的 UI Schema（@zeokeel/renderer prepareUiSchema）。 */
  uischema: unknown
  data: Record<string, unknown>
  onChange: (data: Record<string, unknown>) => void
  ajv: Ajv
  object: string
  labels?: Record<string, readonly Option[]>
  /** 客户端 CEL 规则错误与后端 fieldErrors（JSON Schema 错误由表单自己计算）。 */
  errors?: readonly ErrorObject[]
  /** 首次提交后才显示错误。 */
  showErrors?: boolean
  /** 每次变化（提交失败）时，若有错误则滚动并聚焦第一个错误字段。 */
  focusRequest?: number
}

/** formErrors：JSON Schema 错误 + 额外错误（提交前判断能否提交）。 */
export function formErrors(
  ajv: Ajv,
  schema: ObjectSchema,
  data: Record<string, unknown>,
  extra: readonly ErrorObject[] = [],
) {
  return [...validate(ajv, schema, data), ...extra]
}

/** 以 id 关联 label 的控件（原生输入框、文本域、取值按钮）；开关、多选、选择器弹层等以 aria-label 命名。 */
const LABELABLE: ReadonlySet<string> = new Set([
  'input',
  'textarea',
  'integer',
  'decimal',
  'percent',
  'date',
  'datetime',
  'time',
  'select',
  'json',
])

/** 移动端表单：与桌面端同一份 Schema / UI Schema；字段下方显示错误，顶部汇总（第 12.3.4 节）。 */
export function MobileForm(p: MobileFormProps) {
  const { t } = useTranslation()
  // 控件 id 前缀：同一页面可能有多个表单（详情页的流转弹层）
  const formId = useId()
  const metas = useMemo(() => new Map<string, FieldMeta>(fieldsOf(p.schema).map((f) => [f.name, f])), [p.schema])
  const tree = layoutTree(p.uischema, p.schema, p.data, p.ajv)
  const all = p.showErrors
    ? formErrors(p.ajv, p.schema, p.data, p.errors).map((e) => ({ ...e, message: ajvMessage(e, (k, o) => t(k, o)) }))
    : []
  // 异步控件（附件上传、选择器）回写时基于最新数据合并，而不是回调闭包里的旧 data
  const latest = useRef(p.data)
  latest.current = p.data
  const setField = fieldWriter(latest, (d) => p.onChange(d))
  const byField = errorsByField(all)
  const title = (name: string) => metas.get(name)?.title ?? p.schema.properties?.[name]?.title ?? name
  // 明细中的错误（/lines/2/qty）在汇总中写明第几行、哪个字段
  const rowPart = (e: ErrorObject): string => {
    const [, rel, row, field] = e.instancePath.split('/')
    if (!rel || row === undefined || !/^\d+$/.test(row)) return ''
    const items = p.schema.properties?.[rel]?.items as ObjectSchema | undefined
    const missing = e.keyword === 'required' ? (e.params as { missingProperty?: string }).missingProperty : undefined
    const f = field ?? missing
    const ft = f ? (items?.properties?.[f]?.title ?? f) : ''
    return ` ${t('lines.rowNo', { n: Number(row) + 1 })}${ft ? ` ${ft}` : ''}`
  }
  const root = useRef<HTMLDivElement>(null)
  const errorPaths = new Set(all.map(errorField).filter((x): x is string => x !== undefined))
  const pathsRef = useRef(errorPaths)
  pathsRef.current = errorPaths
  useEffect(() => {
    if (!p.focusRequest || !root.current) return
    const field = firstFieldIn(root.current, pathsRef.current)
    if (field) focusField(field)
  }, [p.focusRequest])
  const jump = (e: { preventDefault: () => void }, name: string) => {
    e.preventDefault()
    const field = root.current && findField(root.current, name)
    if (field) focusField(field)
  }

  const render = (nodes: LayoutNode[]): ReactNode[] =>
    nodes.map((n, i) => {
      switch (n.kind) {
        case 'label':
          return (
            // biome-ignore lint/suspicious/noArrayIndexKey: 布局元素顺序固定，来自 UI Schema
            <Form.Header key={`l${i}`}>
              <span className="m-label">{n.text}</span>
            </Form.Header>
          )
        case 'group':
          return (
            // biome-ignore lint/suspicious/noArrayIndexKey: 布局元素顺序固定，来自 UI Schema
            <div key={`g${i}`} className="m-group">
              {n.label && <Form.Header>{n.label}</Form.Header>}
              {render(n.children)}
            </div>
          )
        case 'tabs':
          return (
            <FormTabs
              // biome-ignore lint/suspicious/noArrayIndexKey: 布局元素顺序固定，来自 UI Schema
              key={`t${i}`}
              tabs={n.tabs.map((tab) => ({
                label: tab.label,
                errors: controlNames(tab.children).filter((f) => byField[f]).length,
                content: render(tab.children),
              }))}
            />
          )
        case 'control': {
          if (n.control === 'subtable') {
            const fs = p.schema.properties?.[n.name]
            return fs ? (
              <Form.Item key={n.name} label={n.label} data-field={n.name}>
                <MobileLines
                  name={n.name}
                  label={n.label}
                  schema={fs}
                  value={p.data[n.name]}
                  readOnly={n.readOnly}
                  object={p.object}
                  ajv={p.ajv}
                  errors={all}
                  onChange={(rows) => setField(n.name, rows)}
                />
              </Form.Item>
            ) : null
          }
          const meta = metas.get(n.name)
          if (!meta) return null
          const errs = byField[n.name]
          return (
            <Form.Item
              key={n.name}
              // 没有 name 的 Form.Item 不会渲染 required 标记（antd-mobile 只对受控字段计算），这里自己加
              label={
                n.required ? (
                  <>
                    {n.label}
                    <span className="adm-form-item-required-asterisk" aria-hidden="true">
                      *
                    </span>
                  </>
                ) : (
                  n.label
                )
              }
              required={n.required}
              data-field={n.name}
              {...(errs
                ? {
                    description: (
                      <span className="m-error" data-error={n.name}>
                        {errs.join('；')}
                      </span>
                    ),
                  }
                : {})}
            >
              {/* antd-mobile 不给无 name 的表单项设置 label for：另加只供读屏与按标签定位的 label（a11y） */}
              {!n.readOnly && LABELABLE.has(n.control) && (
                <label htmlFor={`${formId}-${n.name}`} className="m-sr-only">
                  {n.label}
                </label>
              )}
              <Control
                id={`${formId}-${n.name}`}
                ariaLabel={n.label}
                kind={n.control}
                meta={meta}
                value={p.data[n.name]}
                readOnly={n.readOnly}
                object={p.object}
                data={p.data}
                {...(p.labels?.[n.name] ? { labels: p.labels[n.name] } : {})}
                onChange={(v) => setField(n.name, v)}
              />
            </Form.Item>
          )
        }
        default:
          return null
      }
    })

  return (
    <div className="m-form" ref={root}>
      {all.length > 0 && (
        <div className="m-error-summary" role="alert" data-role="error-summary">
          <strong>{t('form.errorsSummary')}</strong>
          <ul>
            {all.map((e) => {
              const top = e.instancePath.split('/')[1]
              const name =
                e.keyword === 'required' && !top ? (e.params as { missingProperty?: string }).missingProperty : top
              const text = name ? `${title(name)}${rowPart(e)}：${e.message}` : e.message
              return (
                <li key={`${e.instancePath}:${e.keyword}:${e.message}`}>
                  {name ? (
                    <a href={`#field-${name}`} data-target={name} onClick={(ev) => jump(ev, name)}>
                      {text}
                    </a>
                  ) : (
                    text
                  )}
                </li>
              )
            })}
          </ul>
        </div>
      )}
      <Form layout="vertical">{render(tree)}</Form>
    </div>
  )
}

/**
 * 页签：标题带错误字段数；所有页签预先渲染（隐藏），字段上派发 REVEAL_FIELD_EVENT 时切换到它所在的页签，
 * 以便提交失败或点击错误汇总时聚焦其他页签里的字段。
 */
function FormTabs({ tabs }: { tabs: Array<{ label: string; errors: number; content: ReactNode[] }> }) {
  const id = useId()
  const [active, setActive] = useState('0')
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const el = ref.current
    if (!el) return
    const on = (e: Event) => {
      const pane = (e.target as Element | null)?.closest?.(`[data-category^="${id}:"]`)
      const key = pane?.getAttribute('data-category')?.slice(id.length + 1)
      if (key !== undefined) setActive(key)
    }
    el.addEventListener(REVEAL_FIELD_EVENT, on)
    return () => el.removeEventListener(REVEAL_FIELD_EVENT, on)
  }, [id])
  return (
    <div ref={ref}>
      <Tabs activeKey={Number(active) < tabs.length ? active : '0'} onChange={setActive}>
        {tabs.map((tab, j) => (
          <Tabs.Tab
            key={String(j)}
            forceRender
            title={
              <>
                {tab.label}
                {tab.errors > 0 && (
                  <span className="m-tab-errors" data-role="tab-errors">
                    {tab.errors}
                  </span>
                )}
              </>
            }
          >
            <div data-category={`${id}:${j}`}>{tab.content}</div>
          </Tabs.Tab>
        ))}
      </Tabs>
    </div>
  )
}
