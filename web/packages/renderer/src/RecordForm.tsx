import { useTranslation } from '@zeokeel/i18n'
import { type FormConfig, missingRequired, SchemaForm } from '@zeokeel/jsonforms-antd'
import type { Option } from '@zeokeel/ui'
import type { ErrorObject } from 'ajv'
import { Alert, Button, Space, Typography } from 'antd'
import { type CSSProperties, type MouseEvent, useEffect, useRef, useState } from 'react'
import { errorField, findField, firstFieldIn, focusField } from './formFocus.ts'
import type { ObjectSchema } from './schema.ts'

export interface RecordFormProps {
  schema: ObjectSchema
  uischema: Record<string, unknown>
  data: Record<string, unknown>
  onChange: (data: Record<string, unknown>) => void
  object: string
  mode: 'create' | 'edit'
  labels?: Record<string, readonly Option[]>
  /** 客户端 CEL 规则错误与后端 fieldErrors。 */
  errors?: ErrorObject[]
  /** 提交前算出的 JSON Schema（ajv）错误（message 已本地化）：只用于顶部汇总，字段下方由 JSON Forms 自己显示。 */
  schemaErrors?: ErrorObject[]
  /** 首次提交后才显示 JSON Schema 校验错误。 */
  showErrors?: boolean
  submitting?: boolean
  conflict?: boolean
  locked?: boolean
  onSubmit: () => void
  onCancel?: () => void
  onViewLatest?: () => void
  onOverwrite?: () => void
  /** 拍照水印中的用户名与时区（ADR-098）。 */
  device?: FormConfig['device']
}

/** formConfig：传给 JSON Forms 的 config（对象、模式、已选值显示名、拍照水印的用户与时区）。 */
export function formConfig(p: Pick<RecordFormProps, 'object' | 'mode' | 'labels' | 'device'>): FormConfig {
  return {
    object: p.object,
    mode: p.mode,
    ...(p.labels ? { labels: p.labels } : {}),
    ...(p.device ? { device: p.device } : {}),
  }
}

/** usesWatermarkUser：表单中有水印含 user 的拍照字段（需要读取当前用户的显示名）。 */
export function usesWatermarkUser(schema: ObjectSchema): boolean {
  return Object.values(schema.properties ?? {}).some((f) => {
    const ui = (f as { 'x-zeokeel-ui'?: { widget?: string; watermark?: readonly string[] } })['x-zeokeel-ui']
    return ui?.widget === 'camera' && (ui.watermark?.includes('user') ?? false)
  })
}

/** errorPath：错误的实例路径；required 错误补上缺失的字段（明细行中的必填）。 */
function errorPath(e: ErrorObject): string {
  const f = errorField(e)
  return f ? `/${f.split('.').join('/')}` : e.instancePath
}

/** 错误汇总中的字段名；明细中的错误（/lines/2/qty）为 "申请明细 第 3 行 数量"。 */
export function fieldTitle(
  schema: ObjectSchema,
  path: string,
  rowNo: (n: number) => string = (n) => `#${n}`,
): string | undefined {
  const [, name, row, field] = path.split('/')
  if (!name) return undefined
  const s = schema.properties?.[name]
  const title = s?.title ?? name
  if (row === undefined || !/^\d+$/.test(row)) return title
  const items = s?.items as ObjectSchema | undefined
  const f = field ? (items?.properties?.[field]?.title ?? field) : ''
  return [title, rowNo(Number(row) + 1), f].filter(Boolean).join(' ')
}

/**
 * 吸顶位置：页面顶栏下方。宿主可用 --zk-form-sticky-top 覆盖（抽屉 / 弹窗 / 自带滚动容器里设为 0）。
 * 底部操作栏贴住视口（或滚动容器）底边，长表单任何位置都能看到"提交"。
 */
const STICKY_TOP = 'var(--zk-form-sticky-top, var(--zk-layout-header-height, 56px))'

const summaryStyle: CSSProperties = {
  position: 'sticky',
  top: STICKY_TOP,
  zIndex: 3,
  maxHeight: '30vh',
  overflowY: 'auto',
  // 吸顶时与顶栏留出间隙，滚动经过的字段不会从缝隙中露出
  paddingBlockStart: 'var(--zk-space-2, 8px)',
  background: 'var(--zk-color-bg-container, #fff)',
}

const footerStyle: CSSProperties = {
  position: 'sticky',
  bottom: 0,
  zIndex: 3,
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  flexWrap: 'wrap',
  gap: 'var(--zk-space-3, 12px)',
  marginTop: 'var(--zk-space-2, 8px)',
  paddingBlock: 'var(--zk-space-3, 12px)',
  background: 'var(--zk-color-bg-container, #fff)',
  borderTop: '1px solid var(--zk-color-split, rgba(5, 5, 5, 0.06))',
}

/** 新建 / 编辑表单：字段下方显示错误、顶部吸顶汇总（可点击跳到字段）、底部固定操作栏；409 冲突与审批锁定提示（第 12.3.4 节）。 */
export function RecordForm(p: RecordFormProps) {
  const { t } = useTranslation()
  const errors = p.errors ?? []
  const summary = [...errors, ...(p.schemaErrors ?? [])]
  const config = formConfig(p)
  const missing = missingRequired(p.schema, p.data).length
  const shown = p.showErrors ? summary : []

  const root = useRef<HTMLDivElement>(null)
  const summaryRef = useRef<HTMLDivElement>(null)
  // 点击提交后"待聚焦"：本次（或随后后端返回的）校验错误出现时，滚动并聚焦第一个错误字段。
  // 记下提交时的数据：用户之后改动了表单就不再抢焦点（JSON Forms 的 onChange 也会在重新校验时触发，不能据此判断）
  const armed = useRef<string | null>(null)
  const [attempt, setAttempt] = useState(0)
  const errorKey = shown.map((e) => `${e.instancePath}:${e.message}`).join('|')
  // biome-ignore lint/correctness/useExhaustiveDependencies: errorKey 是 shown 的摘要（shown 每次渲染都是新数组）；p.data 只在错误变化时比对
  useEffect(() => {
    if (attempt === 0 || armed.current === null || errorKey === '' || !root.current) return
    if (armed.current !== JSON.stringify(p.data)) {
      armed.current = null
      return
    }
    armed.current = null
    const paths = new Set(shown.map(errorField).filter((x): x is string => x !== undefined))
    const field = firstFieldIn(root.current, paths)
    if (field) focusField(field)
    else if (summaryRef.current) {
      summaryRef.current.scrollIntoView({ block: 'nearest' })
      summaryRef.current.focus({ preventScroll: true })
    }
  }, [attempt, errorKey])

  const submit = () => {
    armed.current = JSON.stringify(p.data)
    setAttempt((n) => n + 1)
    p.onSubmit()
  }
  const jump = (e: MouseEvent, path: string) => {
    e.preventDefault()
    const field = root.current && findField(root.current, path)
    if (field) focusField(field)
  }

  return (
    <div
      ref={root}
      data-role="record-form"
      style={{ display: 'flex', flexDirection: 'column', gap: 'var(--zk-space-2, 8px)' }}
    >
      {p.conflict && (
        <Alert
          type="warning"
          showIcon
          title={t('form.conflictTitle')}
          description={t('form.conflictBody')}
          action={
            <Space>
              <Button size="small" data-action="view-latest" onClick={p.onViewLatest}>
                {t('form.viewLatest')}
              </Button>
              <Button size="small" danger data-action="overwrite" onClick={p.onOverwrite}>
                {t('form.overwrite')}
              </Button>
            </Space>
          }
        />
      )}
      {p.locked && <Alert type="info" showIcon title={t('form.locked')} />}
      {shown.length > 0 && (
        <div ref={summaryRef} tabIndex={-1} style={{ ...summaryStyle, outline: 'none' }} data-role="error-summary">
          <Alert
            type="error"
            showIcon
            title={t('form.errorsSummary')}
            description={
              <ul style={{ margin: 0, paddingInlineStart: 20 }}>
                {shown.map((e) => {
                  const title = fieldTitle(p.schema, errorPath(e), (n) => t('lines.rowNo', { n }))
                  const text = title ? `${title}：${e.message}` : e.message
                  const path = errorField(e)
                  return (
                    <li key={`${e.instancePath}:${e.message}`}>
                      {path ? (
                        <a href={`#field-${path}`} data-target={path} onClick={(ev) => jump(ev, path)}>
                          {text}
                        </a>
                      ) : (
                        text
                      )}
                    </li>
                  )
                })}
              </ul>
            }
          />
        </div>
      )}
      <SchemaForm
        schema={p.schema}
        uischema={p.uischema}
        data={p.data}
        config={config}
        additionalErrors={errors.filter((e) => e.instancePath !== '')}
        validationMode={p.showErrors ? 'ValidateAndShow' : 'ValidateAndHide'}
        onChange={(d) => p.onChange(d)}
      />
      <div data-role="form-footer" style={footerStyle}>
        <Typography.Text type="secondary" data-role="required-left" aria-live="polite">
          {missing > 0 ? t('form.requiredLeft', { count: missing }) : null}
        </Typography.Text>
        <Space style={{ marginInlineStart: 'auto' }}>
          {p.onCancel && (
            <Button data-action="cancel" onClick={p.onCancel}>
              {t('common.cancel')}
            </Button>
          )}
          <Button type="primary" data-action="submit" loading={p.submitting} disabled={p.locked} onClick={submit}>
            {t('form.submit')}
          </Button>
        </Space>
      </div>
    </div>
  )
}
