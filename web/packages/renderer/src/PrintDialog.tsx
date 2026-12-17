// 打印对话框（ADR-087，第 12.3.9 节）：选择打印样式 → 调用 <obj>.print 取回 HTML → 沙箱 iframe 预览 →
// 浏览器打印（可另存为 PDF）；配置了 PDF 转换服务时可下载 PDF。
import { isApiErrorCode } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { errorText } from '@zeokeel/ui'
import { Alert, App, Button, Flex, Modal, Select, Skeleton, Space, Tag, Typography } from 'antd'
import { forwardRef, useEffect, useMemo, useRef, useState } from 'react'
import { useApiClient } from './context.tsx'
import { capabilityId } from './data.ts'
import type { UiManifest } from './manifest.ts'
import { chunkIds, mergePrintHtml, PDF_MAX_IDS, PRINT_BATCH, printTemplatesFor } from './printing.ts'
import { downloadFile } from './transfer.ts'

interface PrintOutput {
  html?: string
  fileId?: string
  count?: number
  skipped?: number
}

export interface PrintFrameProps {
  html: string
  title?: string
}

/** PrintFrame 是打印预览：iframe 不允许脚本（模板输出已在服务端净化，这里再加一道隔离）；allow-modals 用于调用 print()。 */
export const PrintFrame = forwardRef<HTMLIFrameElement, PrintFrameProps>(function PrintFrame({ html, title }, ref) {
  return (
    <iframe
      ref={ref}
      title={title}
      sandbox="allow-same-origin allow-modals"
      srcDoc={html}
      data-print-preview
      style={{
        width: '100%',
        height: '62vh',
        border: '1px solid var(--zk-color-border, #d9d9d9)',
        borderRadius: 6,
        background: '#fff',
      }}
    />
  )
})

export interface PrintDialogProps {
  app: string
  m: UiManifest
  object: string
  /** 要打印的记录。 */
  ids: string[]
  onClose: () => void
}

type Load =
  | { k: 'loading'; done: number; total: number }
  | { k: 'ready'; html: string; count: number; skipped: number }
  | { k: 'error'; text: string }

export function PrintDialog({ app, m, object, ids, onClose }: PrintDialogProps) {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const client = useApiClient()
  const templates = useMemo(() => printTemplatesFor(m, object), [m, object])
  const [name, setName] = useState(templates[0]?.name)
  const tpl = templates.find((x) => x.name === name)
  const batches = useMemo(() => chunkIds(ids, PRINT_BATCH), [ids])
  const [load, setLoad] = useState<Load>({ k: 'loading', done: 0, total: batches.length })
  const [pdfBusy, setPdfBusy] = useState(false)
  const [pdfOff, setPdfOff] = useState<string>()
  const frame = useRef<HTMLIFrameElement>(null)
  const cap = capabilityId(app, object, 'print')
  const total = batches.reduce((n, b) => n + b.length, 0)

  useEffect(() => {
    if (!name) return
    let stop = false
    const run = async () => {
      setLoad({ k: 'loading', done: 0, total: batches.length })
      const docs: string[] = []
      let count = 0
      let skipped = 0
      try {
        for (const [i, b] of batches.entries()) {
          const r = await client.call<PrintOutput>(cap, { template: name, ids: b, format: 'html' })
          if (stop) return
          if (r?.html) docs.push(r.html)
          count += r?.count ?? 0
          skipped += r?.skipped ?? 0
          setLoad({ k: 'loading', done: i + 1, total: batches.length })
        }
        if (stop) return
        setLoad({ k: 'ready', html: mergePrintHtml(docs, tpl?.mode), count, skipped })
      } catch (e) {
        if (stop) return
        const tooLarge = e instanceof Error && e.message === 'tooLarge'
        if (!tooLarge && isApiErrorCode(e, 'not_found')) {
          setLoad({ k: 'error', text: t('print.none') })
          return
        }
        setLoad({ k: 'error', text: tooLarge ? t('print.tooLarge') : t('print.failed', { reason: errorText(t, e) }) })
      }
    }
    void run()
    return () => {
      stop = true
    }
  }, [client, cap, name, batches, tpl?.mode, t])

  const doPrint = () => {
    const w = frame.current?.contentWindow
    if (!w) return
    w.focus()
    w.print()
  }

  const doPdf = async () => {
    setPdfBusy(true)
    try {
      const r = await client.call<PrintOutput>(cap, { template: name, ids: batches.flat(), format: 'pdf' })
      if (r?.fileId) {
        await downloadFile(client, app, r.fileId)
        void message.success(t('print.pdfDone'))
      }
    } catch (e) {
      if (isApiErrorCode(e, 'unavailable')) setPdfOff(errorText(t, e))
      else void message.error(t('print.failed', { reason: errorText(t, e) }))
    } finally {
      setPdfBusy(false)
    }
  }

  const objTitle = m.objects[object]?.title ?? object
  const paper = tpl?.paper
    ? t('print.paper', {
        size: tpl.paper,
        orientation: tpl.orientation === 'landscape' ? t('print.landscape') : t('print.portrait'),
      })
    : undefined
  const tooManyPdf = total > PDF_MAX_IDS
  const ready = load.k === 'ready' && load.count > 0

  return (
    <Modal
      open
      width={960}
      title={
        <Space size={8}>
          <span>{t('print.title', { object: objTitle })}</span>
          {paper && <Tag data-print-paper>{paper}</Tag>}
        </Space>
      }
      onCancel={onClose}
      data-print-dialog
      footer={
        <Flex justify="space-between" align="center" gap={8}>
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
            {pdfOff ?? t('print.hint')}
          </Typography.Text>
          <Space>
            <Button
              data-action="print-pdf"
              disabled={!ready || !!pdfOff || tooManyPdf}
              title={tooManyPdf ? t('print.tooManyPdf', { max: PDF_MAX_IDS }) : undefined}
              loading={pdfBusy}
              onClick={() => void doPdf()}
            >
              {t('print.pdf')}
            </Button>
            <Button type="primary" data-action="print-go" disabled={!ready} onClick={doPrint}>
              {t('print.print')}
            </Button>
          </Space>
        </Flex>
      }
    >
      <Flex vertical gap={12}>
        {templates.length > 1 && (
          <Flex align="center" gap={8}>
            <Typography.Text>{t('print.template')}</Typography.Text>
            <Select
              data-print-template
              style={{ minWidth: 220 }}
              value={name}
              onChange={setName}
              options={templates.map((x) => ({ value: x.name, label: x.title ?? x.name }))}
            />
          </Flex>
        )}
        {load.k === 'ready' && load.skipped > 0 && (
          <Alert type="warning" showIcon title={t('print.skipped', { count: load.skipped })} data-print-skipped />
        )}
        {load.k === 'error' ? (
          <Alert type="error" showIcon title={load.text} data-print-error />
        ) : load.k === 'loading' ? (
          <Flex vertical gap={8} data-print-loading>
            <Typography.Text type="secondary">
              {load.total > 1 ? t('print.progress', { done: load.done, total: load.total }) : t('print.loading')}
            </Typography.Text>
            <Skeleton active paragraph={{ rows: 8 }} />
          </Flex>
        ) : load.count === 0 ? (
          <Alert type="info" showIcon title={t('print.none')} />
        ) : (
          <>
            <Typography.Text type="secondary" data-print-count>
              {t('print.count', { count: load.count })}
            </Typography.Text>
            <PrintFrame ref={frame} html={load.html} title={tpl?.title} />
          </>
        )}
      </Flex>
    </Modal>
  )
}

export interface PrintButtonProps {
  app: string
  m: UiManifest
  object: string
  ids: string[]
  caps?: ReadonlySet<string>
  size?: 'small' | 'middle'
}

/** PrintButton：对象有可用打印模板且有 <obj>.print 能力时显示 "打印"，点击打开打印对话框。 */
export function PrintButton({ app, m, object, ids, caps, size }: PrintButtonProps) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  if (!caps?.has(capabilityId(app, object, 'print')) || printTemplatesFor(m, object).length === 0) return null
  return (
    <>
      <Button data-action="print" size={size} disabled={ids.length === 0} onClick={() => setOpen(true)}>
        {t('print.button')}
      </Button>
      {open && <PrintDialog app={app} m={m} object={object} ids={ids} onClose={() => setOpen(false)} />}
    </>
  )
}
