// 移动端详情的记录操作弹层（ADR-115、116、118）：更换负责人、删除确认、单据转换（明细数量）、打印与下载 PDF。

import { useQuery } from '@tanstack/react-query'
import { ApiError } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { createAjv } from '@zeokeel/jsonforms-antd'
import {
  ASSIGN_FIELD,
  assignArgs,
  assignSchema,
  type ConversionRow,
  capabilityId,
  conversionArgs,
  conversionRows,
  defaultUiSchema,
  deleteArgs,
  downloadFile,
  failureText,
  formatValue,
  loadRecord,
  type NamedAction,
  printTemplatesFor,
  recordTitleOf,
  type UiManifest,
  useApiClient,
  useFormatOptions as useFormat,
  useRefTitles,
} from '@zeokeel/renderer'
import { errorText } from '@zeokeel/ui'
import { Button, CheckList, Dialog, Input, List, Popup, Toast } from 'antd-mobile'
import { useEffect, useMemo, useState } from 'react'
import { idem } from '../client.ts'
import { formErrors, MobileForm } from '../form/MobileForm.tsx'
import { ErrorView, Loading } from '../layout/Page.tsx'
import { conversionLabelField } from './model.ts'

type Rec = Record<string, unknown>
const ajv = createAjv()

/** 更换负责人：底部弹层选人，调用 <obj>.assign（ADR-115）。 */
export function AssignPopup({
  app,
  object,
  record,
  onClose,
  onDone,
}: {
  app: string
  object: string
  record: Rec
  onClose: () => void
  onDone: () => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const schema = useMemo(() => assignSchema(t('recordOps.newOwner')), [t])
  const ui = useMemo(() => defaultUiSchema(schema), [schema])
  const [values, setValues] = useState<Rec>({})
  const [submitted, setSubmitted] = useState(false)
  const [busy, setBusy] = useState(false)
  const submit = async () => {
    setSubmitted(true)
    const owner = values[ASSIGN_FIELD]
    if (formErrors(ajv, schema, values).length > 0 || typeof owner !== 'string') return
    setBusy(true)
    try {
      await client.call(capabilityId(app, object, 'assign'), assignArgs(record, owner), idem())
      Toast.show({ icon: 'success', content: t('recordOps.assignDone') })
      onDone()
    } catch (e) {
      Toast.show({ icon: 'fail', content: failureText(t, e) })
    } finally {
      setBusy(false)
    }
  }
  return (
    <Popup visible onMaskClick={onClose} bodyStyle={{ maxHeight: '85vh', overflowY: 'auto' }} data-assign-popup>
      <div className="m-popup-title">{t('recordOps.assign')}</div>
      <div className="m-hint m-pad">{t('recordOps.assignHint')}</div>
      <MobileForm
        schema={schema}
        uischema={ui}
        data={values}
        onChange={setValues}
        ajv={ajv}
        object={object}
        showErrors={submitted}
      />
      <div className="m-footer m-popup-footer">
        <Button block color="primary" loading={busy} data-action="assign-submit" onClick={() => void submit()}>
          {t('recordOps.assignSubmit')}
        </Button>
      </div>
    </Popup>
  )
}

/** confirmDelete：确认后调用 <obj>.delete（ADR-116）；成功返回 true。 */
export async function confirmDelete(
  t: ReturnType<typeof useTranslation>['t'],
  call: (cap: string, args: Rec) => Promise<unknown>,
  {
    app,
    m,
    object,
    record,
    canRestore,
  }: { app: string; m: UiManifest; object: string; record: Rec; canRestore: boolean },
): Promise<boolean> {
  const title = recordTitleOf(m, object, record)
  const ok = await Dialog.confirm({
    title: t('recordOps.deleteTitle', { title }),
    content: canRestore ? t('recordOps.deleteHintRecover') : t('recordOps.deleteHintAdmin'),
    confirmText: (
      <span data-action="delete-confirm" style={{ color: 'var(--adm-color-danger)' }}>
        {t('recordOps.deleteOk')}
      </span>
    ),
    cancelText: t('common.cancel'),
  })
  if (!ok) return false
  try {
    await call(capabilityId(app, object, 'delete'), deleteArgs(record))
  } catch (e) {
    Toast.show({ icon: 'fail', content: failureText(t, e) })
    return false
  }
  Toast.show({ icon: 'success', content: t('recordOps.deleted', { title }) })
  return true
}

/** 单据转换（ADR-066、118）：有明细数量时列出可转明细与本次数量；成功后提示并打开新单据（规则同桌面端对话框）。 */
export function ConversionPopup({
  app,
  m,
  action: a,
  id,
  onClose,
  onDone,
}: {
  app: string
  m: UiManifest
  action: NamedAction
  id: string
  onClose: () => void
  onDone: (object: string, id: string) => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const fmt = useFormat()
  const from = a.object ?? ''
  const rec = useQuery({
    queryKey: ['get', app, from, id],
    queryFn: ({ signal }) => loadRecord(client, m, app, from, id, signal),
  })
  const [rows, setRows] = useState<ConversionRow[] | undefined>()
  useEffect(() => {
    if (rec.data && rows === undefined) setRows(a.lines ? conversionRows(a, rec.data) : [])
  }, [rec.data, rows, a])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const label = useMemo(() => conversionLabelField(m, a), [m, a])
  const titles = useRefTitles(
    label ? [label] : [],
    (rows ?? []).map((r) => r.row),
  )
  const withQty = !!a.lines?.quantity
  const target = (a.to && (m.objects[a.to]?.title ?? a.to)) || ''
  const tooMuch = (rows ?? []).some((r) => r.qty !== undefined && r.left !== undefined && r.qty > r.left)
  const nothing = !!a.lines && (rows ?? []).every((r) => r.qty !== undefined && r.qty <= 0)

  const submit = async () => {
    if (!rows || tooMuch || nothing) return
    setBusy(true)
    setError(undefined)
    try {
      const r = await client.call<{ object?: string; id?: string }>(
        capabilityId(app, from, a.name),
        conversionArgs(id, a.lines ? rows : undefined),
        idem(),
      )
      onDone(r?.object ?? a.to ?? '', String(r?.id ?? ''))
    } catch (e) {
      setError(failureText(t, e))
    } finally {
      setBusy(false)
    }
  }

  const lineText = (r: ConversionRow, i: number) => {
    const v = label ? r.row[label.name] : undefined
    const text =
      label?.type === 'ref' && typeof v === 'string'
        ? (titles?.get(`${label.name}:${v}`) ?? '')
        : label
          ? formatValue(label, v, fmt)
          : ''
    return text || t('lines.rowNo', { n: i + 1 })
  }

  return (
    <Popup visible onMaskClick={onClose} bodyStyle={{ maxHeight: '85vh', overflowY: 'auto' }}>
      <div data-conversion={a.name}>
        <div className="m-popup-title">{a.title}</div>
        {a.confirmText && <div className="m-pad">{a.confirmText}</div>}
        {rec.error ? (
          <ErrorView inline error={rec.error} />
        ) : !rows ? (
          <Loading />
        ) : !a.lines ? null : rows.length === 0 ? (
          <div className="m-pad m-hint" data-conversion-empty>
            {t('lines.convertNoLines')}
          </div>
        ) : (
          <>
            {withQty && <div className="m-pad m-hint">{t('lines.convertIntro', { target })}</div>}
            <List mode="card">
              {rows.map((r, i) => {
                const over = r.qty !== undefined && r.left !== undefined && r.qty > r.left
                return (
                  <List.Item
                    key={r.id}
                    description={
                      withQty
                        ? `${t('lines.convertTotal')} ${r.total} · ${t('lines.convertDone')} ${r.done} · ${t('lines.convertLeft')} ${r.left}`
                        : undefined
                    }
                  >
                    <div className="m-convert-row">
                      <span>{lineText(r, i)}</span>
                      {withQty && (
                        <Input
                          type="number"
                          inputMode="decimal"
                          aria-label={`${t('lines.rowNo', { n: i + 1 })} ${t('lines.convertQty')}`}
                          className="m-convert-qty"
                          data-convert-qty={r.id}
                          style={{ width: 96, '--text-align': 'right' }}
                          value={r.qty === undefined ? '' : String(r.qty)}
                          onChange={(v) => {
                            const n = v === '' ? 0 : Number(v)
                            setRows((cur) =>
                              cur?.map((x) => (x.id === r.id ? { ...x, qty: Number.isFinite(n) ? n : 0 } : x)),
                            )
                          }}
                        />
                      )}
                    </div>
                    {over && <div className="m-error">{t('lines.convertQtyTooMuch', { max: r.left })}</div>}
                  </List.Item>
                )
              })}
            </List>
            {nothing && <div className="m-pad m-error">{t('lines.convertNothing')}</div>}
          </>
        )}
        {error && (
          <div className="m-pad m-error" data-conversion-error>
            {error}
          </div>
        )}
        <div className="m-footer m-popup-footer">
          <Button block onClick={onClose}>
            {t('common.cancel')}
          </Button>
          <Button
            block
            color="primary"
            loading={busy}
            disabled={!rows || tooMuch || nothing}
            data-action="convert-submit"
            onClick={() => void submit()}
          >
            {t('lines.convertSubmit')}
          </Button>
        </div>
      </div>
    </Popup>
  )
}

interface PrintOutput {
  html?: string
  fileId?: string
  count?: number
}

/** 打印（ADR-087、118）：选择打印样式 → 预览 → "打印"（浏览器打印）或 "下载 PDF"（配置了转换服务时）。 */
export function PrintPopup({
  app,
  m,
  object,
  id,
  onClose,
}: {
  app: string
  m: UiManifest
  object: string
  id: string
  onClose: () => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const templates = useMemo(() => printTemplatesFor(m, object), [m, object])
  const [name, setName] = useState(templates[0]?.name)
  const [frame, setFrame] = useState<HTMLIFrameElement | null>(null)
  const [pdfBusy, setPdfBusy] = useState(false)
  const [pdfOff, setPdfOff] = useState<string>()
  const cap = capabilityId(app, object, 'print')
  const html = useQuery({
    queryKey: ['print', app, object, id, name],
    enabled: !!name,
    retry: false,
    queryFn: ({ signal }) => client.call<PrintOutput>(cap, { template: name, ids: [id], format: 'html' }, { signal }),
  })
  const ready = !!html.data?.html && (html.data.count ?? 1) > 0
  const doPdf = async () => {
    setPdfBusy(true)
    try {
      const r = await client.call<PrintOutput>(cap, { template: name, ids: [id], format: 'pdf' })
      if (r?.fileId) {
        await downloadFile(client, app, r.fileId)
        Toast.show({ icon: 'success', content: t('print.pdfDone') })
      }
    } catch (e) {
      if (e instanceof ApiError && e.code === 'unavailable') setPdfOff(errorText(t, e))
      else Toast.show({ icon: 'fail', content: t('print.failed', { reason: errorText(t, e) }) })
    } finally {
      setPdfBusy(false)
    }
  }
  const tpl = templates.find((x) => x.name === name)
  return (
    <Popup visible onMaskClick={onClose} bodyStyle={{ maxHeight: '90vh', overflowY: 'auto' }} data-print-dialog>
      <div className="m-popup-title">{t('print.title', { object: m.objects[object]?.title ?? object })}</div>
      {templates.length > 1 && (
        <CheckList value={name ? [name] : []} onChange={(v) => v[0] && setName(String(v[0]))} data-print-template>
          {templates.map((x) => (
            <CheckList.Item key={x.name} value={x.name}>
              {x.title ?? x.name}
            </CheckList.Item>
          ))}
        </CheckList>
      )}
      <div className="m-pad">
        {html.error ? (
          <div className="m-error" data-print-error>
            {t('print.failed', { reason: errorText(t, html.error) })}
          </div>
        ) : !html.data ? (
          <div className="m-hint" data-print-loading>
            {t('print.loading')}
          </div>
        ) : !ready ? (
          <div className="m-hint">{t('print.none')}</div>
        ) : (
          <iframe
            ref={setFrame}
            title={tpl?.title ?? t('print.button')}
            sandbox="allow-same-origin allow-modals"
            srcDoc={html.data.html}
            className="m-print-frame"
            data-print-preview
          />
        )}
        {pdfOff && <div className="m-hint">{pdfOff}</div>}
      </div>
      <div className="m-footer m-popup-footer">
        <Button
          block
          data-action="print-pdf"
          disabled={!ready || !!pdfOff}
          loading={pdfBusy}
          onClick={() => void doPdf()}
        >
          {t('print.pdf')}
        </Button>
        <Button
          block
          color="primary"
          data-action="print-go"
          disabled={!ready}
          onClick={() => {
            frame?.contentWindow?.focus()
            frame?.contentWindow?.print()
          }}
        >
          {t('print.print')}
        </Button>
      </div>
    </Popup>
  )
}
