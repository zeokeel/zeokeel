// 列表页的导入、导出与批量操作（规格第 12.3.6 节，ADR-054、ADR-055）。
import { ConfirmationNotExecutedError, idem } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { SchemaForm } from '@zeokeel/jsonforms-antd'
import { errorText, StatusTag } from '@zeokeel/ui'
import type { ErrorObject } from 'ajv'
import {
  Alert,
  App,
  Button,
  Dropdown,
  Flex,
  Modal,
  Progress,
  Radio,
  Result,
  Select,
  Space,
  Steps,
  Table,
  Typography,
  Upload,
} from 'antd'
import { type ReactNode, useMemo, useRef, useState } from 'react'
import type { BulkAction } from './BulkToolbar.tsx'
import { useApiClient } from './context.tsx'
import { capabilityId } from './data.ts'
import type { StateMachineInfo } from './manifest.ts'
import type { FieldMeta, ObjectSchema } from './schema.ts'
import {
  asJobResult,
  BULK_MAX,
  bulkFields,
  bulkValues,
  downloadFile,
  exportArgs,
  failureLines,
  IMPORT_MAX_BYTES,
  importMime,
  JobFailedError,
  type JobResult,
  type JobView,
  jobPercent,
  mappingLines,
  uploadImportFile,
  upsertCandidates,
  waitJob,
} from './transfer.ts'

/** 用户在确认对话框中拒绝（或确认过期）时不提示错误。 */
const declined = (e: unknown) => e instanceof ConfirmationNotExecutedError && e.outcome.status !== 'failed'

function useFailText() {
  const { t } = useTranslation()
  return (e: unknown) => t('transfer.failed', { reason: e instanceof JobFailedError ? e.message : errorText(t, e) })
}

function JobProgress({ job }: { job: JobView | undefined }) {
  const { t } = useTranslation()
  const pct = job ? jobPercent(job) : undefined
  const done = job?.progress?.done
  const total = job?.progress?.total
  return (
    <Space orientation="vertical" style={{ width: '100%' }} data-job-progress>
      <Progress percent={pct ?? 0} status="active" />
      <Typography.Text type="secondary">
        {typeof done === 'number' && typeof total === 'number'
          ? t('transfer.progress', { done, total })
          : t('transfer.reading')}
      </Typography.Text>
    </Space>
  )
}

// ---------- 导出 ----------

export interface ExportButtonProps {
  app: string
  object: string
  /** 当前的筛选、排序与可见列（点击时读取）。 */
  current: () => { filter?: unknown; sort: ReadonlyArray<{ field: string; dir: 'asc' | 'desc' }>; fields: string[] }
}

/** 导出：按列表当前的筛选、排序与可见列导出为 Excel / CSV，完成后自动下载（页头 "更多" 菜单与 ExportButton 共用）。 */
export function useExport({ app, object, current }: ExportButtonProps) {
  const { t } = useTranslation()
  const client = useApiClient()
  const { message } = App.useApp()
  const fail = useFailText()
  const [busy, setBusy] = useState(false)
  const run = async (format: 'xlsx' | 'csv') => {
    setBusy(true)
    const key = 'zk-export'
    void message.open({ key, type: 'loading', content: t('transfer.exporting'), duration: 0 })
    try {
      const r = await client.call<{ jobId: string }>(
        capabilityId(app, object, 'export'),
        exportArgs({ ...current(), format }),
        idem(),
      )
      const j = await waitJob(client, app, r.jobId)
      const out = (j.result ?? {}) as { fileId?: string; rows?: number }
      if (out.fileId) await downloadFile(client, app, out.fileId)
      void message.open({ key, type: 'success', content: t('transfer.exported', { count: out.rows ?? 0 }) })
    } catch (e) {
      if (declined(e)) message.destroy(key)
      else void message.open({ key, type: 'error', content: fail(e) })
    } finally {
      setBusy(false)
    }
  }
  return { busy, run }
}

/** "导出"：选择 Excel / CSV，按列表当前的筛选、排序与可见列导出，完成后自动下载。 */
export function ExportButton(p: ExportButtonProps) {
  const { t } = useTranslation()
  const { busy, run } = useExport(p)
  return (
    <Dropdown
      trigger={['click']}
      disabled={busy}
      menu={{
        items: [
          { key: 'xlsx', label: t('transfer.exportXlsx') },
          { key: 'csv', label: t('transfer.exportCsv') },
        ],
        onClick: ({ key }) => void run(key as 'xlsx' | 'csv'),
      }}
    >
      <Button data-action="export" loading={busy}>
        {t('transfer.export')}
      </Button>
    </Dropdown>
  )
}

// ---------- 导入 ----------

export interface ImportDialogProps {
  app: string
  object: string
  objectTitle: string
  fields: readonly FieldMeta[]
  onClose: () => void
  /** 导入执行完成（刷新列表）。 */
  onImported: () => void
}

type ImportStep =
  | { k: 'file' }
  | { k: 'checking'; job?: JobView }
  | { k: 'checked'; fileId: string; result: JobResult }
  | { k: 'running'; fileId: string; job?: JobView }
  | { k: 'done'; result: JobResult }

/** 导入对话框：选择文件（可下载模板）→ 预检（逐行错误）→ 确认导入（后台任务进度）。 */
export function ImportDialog({ app, object, objectTitle, fields, onClose, onImported }: ImportDialogProps) {
  const { t } = useTranslation()
  const client = useApiClient()
  const { message } = App.useApp()
  const fail = useFailText()
  const [file, setFile] = useState<File>()
  const [upsert, setUpsert] = useState<string>('')
  const [step, setStep] = useState<ImportStep>({ k: 'file' })
  const [error, setError] = useState<string>()
  const [template, setTemplate] = useState(false)
  const abort = useRef<AbortController | undefined>(undefined)
  const importCap = capabilityId(app, object, 'import')
  const candidates = useMemo(() => upsertCandidates(fields), [fields])
  const signal = () => {
    abort.current = new AbortController()
    return abort.current.signal
  }
  const args = (fileId: string, mode: 'precheck' | 'execute') => ({
    file_id: fileId,
    mode,
    ...(upsert ? { upsert_key: upsert } : {}),
  })

  const downloadTemplate = async () => {
    setTemplate(true)
    try {
      const r = await client.call<{ jobId: string }>(importCap, { mode: 'template' }, idem())
      const j = await waitJob(client, app, r.jobId)
      const out = (j.result ?? {}) as { fileId?: string }
      if (out.fileId) await downloadFile(client, app, out.fileId)
    } catch (e) {
      if (!declined(e)) void message.error(fail(e))
    } finally {
      setTemplate(false)
    }
  }

  const check = async () => {
    if (!file) return
    setError(undefined)
    setStep({ k: 'checking' })
    try {
      const s = signal()
      const fileId = await uploadImportFile(client, app, object, file, s)
      const r = await client.call<{ jobId: string }>(importCap, args(fileId, 'precheck'), idem())
      const j = await waitJob(client, app, r.jobId, { signal: s, onUpdate: (job) => setStep({ k: 'checking', job }) })
      setStep({ k: 'checked', fileId, result: asJobResult(j.result) })
    } catch (e) {
      if (e instanceof DOMException && e.name === 'AbortError') return
      setStep({ k: 'file' })
      if (!declined(e)) setError(fail(e))
    }
  }

  const execute = async (fileId: string) => {
    setError(undefined)
    setStep({ k: 'running', fileId })
    try {
      const s = signal()
      const r = await client.call<{ jobId: string }>(importCap, args(fileId, 'execute'), idem())
      const j = await waitJob(client, app, r.jobId, {
        signal: s,
        onUpdate: (job) => setStep({ k: 'running', fileId, job }),
      })
      setStep({ k: 'done', result: asJobResult(j.result) })
      onImported()
    } catch (e) {
      if (e instanceof DOMException && e.name === 'AbortError') return
      setStep((cur) => (cur.k === 'running' ? { k: 'file' } : cur))
      if (!declined(e)) setError(fail(e))
    }
  }

  const close = () => {
    abort.current?.abort() // 只停止本页轮询；后台任务继续
    onClose()
  }

  const current = step.k === 'file' ? 0 : step.k === 'checking' || step.k === 'checked' ? 1 : 2
  let body: ReactNode
  let footer: ReactNode
  switch (step.k) {
    case 'file':
      body = (
        <Space orientation="vertical" style={{ width: '100%' }} size="middle">
          <Upload.Dragger
            accept=".xlsx,.csv"
            maxCount={1}
            showUploadList={false}
            beforeUpload={(f) => {
              if (!importMime(f.name)) {
                setError(t('transfer.badType'))
              } else if (f.size > IMPORT_MAX_BYTES) {
                setError(t('transfer.tooLarge'))
              } else {
                setError(undefined)
                setFile(f)
              }
              return false
            }}
          >
            <Typography.Text strong>
              {file ? t('transfer.chosen', { name: file.name }) : t('transfer.pickFile')}
            </Typography.Text>
            <br />
            <Typography.Text type="secondary">{t('transfer.fileHint')}</Typography.Text>
          </Upload.Dragger>
          <Typography.Text type="secondary">{t('transfer.refHint')}</Typography.Text>
          <Button data-action="import-template" loading={template} onClick={() => void downloadTemplate()}>
            {t('transfer.template')}
          </Button>
          {candidates.length > 0 && (
            <Space orientation="vertical" size="small">
              <Typography.Text>{t('transfer.upsert')}</Typography.Text>
              <Radio.Group value={upsert} onChange={(e) => setUpsert(e.target.value as string)}>
                <Space orientation="vertical" size="small">
                  <Radio value="">{t('transfer.upsertNone')}</Radio>
                  {candidates.map((f) => (
                    <Radio key={f.name} value={f.name}>
                      {t('transfer.upsertBy', { field: f.title })}
                    </Radio>
                  ))}
                </Space>
              </Radio.Group>
            </Space>
          )}
        </Space>
      )
      footer = (
        <Space>
          <Button onClick={close}>{t('transfer.close')}</Button>
          <Button type="primary" data-action="import-check" disabled={!file} onClick={() => void check()}>
            {t('transfer.check')}
          </Button>
        </Space>
      )
      break
    case 'checking':
    case 'running':
      body = (
        <Space orientation="vertical" style={{ width: '100%' }}>
          <JobProgress job={step.job} />
          <Typography.Text type="secondary">{t('transfer.background')}</Typography.Text>
        </Space>
      )
      footer = <Button onClick={close}>{t('transfer.close')}</Button>
      break
    case 'checked': {
      const r = step.result
      const bad = r.failed.length
      body = (
        <Space orientation="vertical" style={{ width: '100%' }} size="middle">
          <ImportMapping result={r} fields={fields} />
          {r.total === 0 ? (
            <Alert type="warning" showIcon title={t('transfer.noRows')} />
          ) : (
            <Flex gap="small" wrap data-import-summary>
              <StatusTag tone="success">{t('transfer.okRows', { count: r.succeeded })}</StatusTag>
              {bad > 0 && <StatusTag tone="error">{t('transfer.badRows', { count: r.total - r.succeeded })}</StatusTag>}
            </Flex>
          )}
          {r.succeeded === 0 && r.total > 0 && <Alert type="error" showIcon title={t('transfer.allBad')} />}
          <FailureTable result={r} fields={fields} kind="row" />
        </Space>
      )
      footer = (
        <Space>
          <Button
            onClick={() => {
              setFile(undefined)
              setStep({ k: 'file' })
            }}
          >
            {t('transfer.reselect')}
          </Button>
          <Button
            type="primary"
            data-action="import-run"
            disabled={r.succeeded === 0}
            onClick={() => void execute(step.fileId)}
          >
            {t('transfer.run', { count: r.succeeded })}
          </Button>
        </Space>
      )
      break
    }
    case 'done': {
      const r = step.result
      body = (
        <Space orientation="vertical" style={{ width: '100%' }}>
          <Result
            status={r.failed.length > 0 ? 'warning' : 'success'}
            title={t('transfer.done', {
              created: r.created ?? 0,
              updated: r.updated ?? 0,
              failed: r.total - r.succeeded,
            })}
          />
          <FailureTable result={r} fields={fields} kind="row" />
        </Space>
      )
      footer = (
        <Button type="primary" onClick={close}>
          {t('transfer.close')}
        </Button>
      )
      break
    }
  }
  return (
    <Modal
      open
      width={720}
      title={t('transfer.importTitle', { object: objectTitle })}
      onCancel={close}
      footer={footer}
      maskClosable={false}
    >
      <Space orientation="vertical" style={{ width: '100%' }} size="large">
        <Steps
          size="small"
          current={current}
          items={[
            { title: t('transfer.stepFile') },
            { title: t('transfer.stepCheck') },
            { title: t('transfer.stepRun') },
          ]}
        />
        {error && <Alert type="error" showIcon title={error} data-import-error />}
        {body}
      </Space>
    </Modal>
  )
}

function ImportMapping({ result, fields }: { result: JobResult; fields: readonly FieldMeta[] }) {
  const { t } = useTranslation()
  const lines = mappingLines(result, fields)
  if (lines.length === 0) return null
  return (
    <Space orientation="vertical" size="small" data-import-mapping>
      <Typography.Text strong>{t('transfer.mapping')}</Typography.Text>
      <Flex gap="small" wrap>
        {lines.map((l) => (
          <StatusTag key={l.header} tone={l.field ? 'processing' : 'neutral'}>
            {l.header} → {l.field ?? t('transfer.ignored')}
          </StatusTag>
        ))}
      </Flex>
    </Space>
  )
}

/** 失败明细表：导入按行号，批量按记录（labelOf 给出记录标题）。 */
function FailureTable({
  result,
  fields,
  kind,
  labelOf,
}: {
  result: JobResult
  fields: readonly FieldMeta[]
  kind: 'row' | 'record'
  labelOf?: (id: string) => string
}) {
  const { t } = useTranslation()
  const lines = failureLines(result, fields)
  if (lines.length === 0) return null
  return (
    <Space orientation="vertical" style={{ width: '100%' }} size="small">
      <Table
        size="small"
        data-failures
        rowKey="key"
        pagination={lines.length > 10 ? { pageSize: 10, showSizeChanger: false } : false}
        dataSource={lines}
        columns={[
          kind === 'row'
            ? { key: 'row', title: t('transfer.errRow'), dataIndex: 'row', width: 72 }
            : {
                key: 'id',
                title: t('bulk.record'),
                render: (_: unknown, l: (typeof lines)[number]) => (l.id ? (labelOf?.(l.id) ?? l.id) : ''),
              },
          { key: 'field', title: t('transfer.errField'), dataIndex: 'field', width: 140 },
          { key: 'reason', title: t('transfer.errReason'), dataIndex: 'reason' },
        ]}
      />
      {result.failedTruncated && <Typography.Text type="secondary">{t('transfer.truncated')}</Typography.Text>}
    </Space>
  )
}

// ---------- 批量操作 ----------

export interface BulkOperationsOptions {
  app: string
  object: string
  objectTitle: string
  schema: ObjectSchema
  fields: readonly FieldMeta[]
  caps?: ReadonlySet<string>
  stateMachine?: StateMachineInfo
  selected: readonly string[]
  /** 记录 ID → 标题（失败明细）。 */
  labelOf: (id: string) => string
  /** 任务完成（清除选择并刷新列表）。 */
  onDone: () => void
}

type BulkDialog =
  | { k: 'update' }
  | { k: 'transition'; name: string; title: string; input?: ObjectSchema }
  | { k: 'delete' }
  | { k: 'running'; title: string; job?: JobView }
  | { k: 'done'; title: string; result: JobResult }

/**
 * useBulkOperations：批量修改、批量流转、批量删除（第 7.11 节、第 12.3.6 节）。按能力返回工具栏动作（没有能力时为空），
 * element 为对话框（填写 → 提交，按第 12.3.4 节走确认 → 任务进度 → 结果与失败明细）。
 */
export function useBulkOperations(o: BulkOperationsOptions): { actions: BulkAction[]; element: ReactNode } {
  const { t } = useTranslation()
  const client = useApiClient()
  const { message } = App.useApp()
  const fail = useFailText()
  const [dialog, setDialog] = useState<BulkDialog>()
  const cap = (verb: string) => capabilityId(o.app, o.object, verb)
  const has = (verb: string) => !!o.caps?.has(cap(verb))
  const editable = useMemo(() => bulkFields(o.fields, o.stateMachine?.field), [o.fields, o.stateMachine?.field])
  const count = o.selected.length
  const over = count > BULK_MAX

  const submit = async (verb: string, title: string, extra: Record<string, unknown>) => {
    const ids = o.selected.slice(0, BULK_MAX)
    try {
      const r = await client.call<{ jobId: string }>(cap(verb), { ids, ...extra }, idem())
      setDialog({ k: 'running', title })
      const j = await waitJob(client, o.app, r.jobId, { onUpdate: (job) => setDialog({ k: 'running', title, job }) })
      setDialog({ k: 'done', title, result: asJobResult(j.result) })
      o.onDone()
    } catch (e) {
      setDialog(undefined)
      if (!declined(e)) void message.error(fail(e))
    }
  }

  const actions: BulkAction[] = []
  if (has('bulk_update') && editable.length > 0) {
    actions.push({
      key: 'bulk-update',
      label: t('bulk.update'),
      disabled: over,
      onClick: () => setDialog({ k: 'update' }),
    })
  }
  const transitions = o.stateMachine?.transitions ?? []
  if (has('bulk_transition') && transitions.length > 0) {
    actions.push({
      key: 'bulk-transition',
      label: t('bulk.transition'),
      disabled: over,
      items: transitions.map((tr) => ({
        key: tr.name,
        label: tr.title ?? tr.name,
        onClick: () =>
          setDialog({
            k: 'transition',
            name: tr.name,
            title: tr.title ?? tr.name,
            ...(tr.input ? { input: tr.input } : {}),
          }),
      })),
    })
  }
  if (has('bulk_delete')) {
    actions.push({
      key: 'bulk-delete',
      label: t('bulk.delete'),
      danger: true,
      disabled: over,
      onClick: () => setDialog({ k: 'delete' }),
    })
  }

  let element: ReactNode = null
  if (dialog?.k === 'update') {
    element = (
      <BulkUpdateDialog
        title={t('bulk.updateTitle', { count, object: o.objectTitle })}
        object={o.object}
        schema={o.schema}
        fields={editable}
        onCancel={() => setDialog(undefined)}
        onSubmit={(field, value) => submit('bulk_update', t('bulk.update'), { values: bulkValues(field, value) })}
      />
    )
  } else if (dialog?.k === 'transition') {
    const d = dialog
    element = (
      <BulkTransitionDialog
        title={t('bulk.transitionTitle', { count, name: d.title })}
        object={o.object}
        {...(d.input ? { input: d.input } : {})}
        onCancel={() => setDialog(undefined)}
        onSubmit={(input) => submit('bulk_transition', d.title, { transition: d.name, ...(input ? { input } : {}) })}
      />
    )
  } else if (dialog?.k === 'delete') {
    element = (
      <Modal
        open
        title={t('bulk.deleteTitle', { count, object: o.objectTitle })}
        okText={t('bulk.delete')}
        okButtonProps={{ danger: true, 'data-action': 'bulk-delete-ok' }}
        onCancel={() => setDialog(undefined)}
        onOk={() => submit('bulk_delete', t('bulk.delete'), {})}
      >
        <Typography.Text type="secondary">{t('bulk.deleteHint')}</Typography.Text>
      </Modal>
    )
  } else if (dialog?.k === 'running' || dialog?.k === 'done') {
    const d = dialog
    element = (
      <Modal
        open
        title={d.title}
        maskClosable={false}
        onCancel={() => setDialog(undefined)}
        footer={
          <Button type="primary" onClick={() => setDialog(undefined)}>
            {t('transfer.close')}
          </Button>
        }
      >
        {d.k === 'running' ? (
          <JobProgress job={d.job} />
        ) : (
          <Space orientation="vertical" style={{ width: '100%' }}>
            <Result
              status={d.result.failed.length > 0 ? 'warning' : 'success'}
              title={t('bulk.done', { succeeded: d.result.succeeded, failed: d.result.total - d.result.succeeded })}
            />
            {d.result.failed.length > 0 && <Typography.Text strong>{t('bulk.failedTitle')}</Typography.Text>}
            <FailureTable result={d.result} fields={o.fields} kind="record" labelOf={o.labelOf} />
          </Space>
        )}
      </Modal>
    )
  }
  return { actions, element }
}

function BulkUpdateDialog({
  title,
  object,
  schema,
  fields,
  onCancel,
  onSubmit,
}: {
  title: string
  object: string
  schema: ObjectSchema
  fields: readonly FieldMeta[]
  onCancel: () => void
  onSubmit: (field: string, value: unknown) => Promise<void>
}) {
  const { t } = useTranslation()
  const [field, setField] = useState<string>()
  const [values, setValues] = useState<Record<string, unknown>>({})
  const [errs, setErrs] = useState<ErrorObject[]>([])
  const [busy, setBusy] = useState(false)
  const one = useMemo<ObjectSchema | undefined>(() => {
    const s = field ? schema.properties?.[field] : undefined
    return s ? { type: 'object', properties: { [field as string]: s } } : undefined
  }, [field, schema])
  return (
    <Modal
      open
      title={title}
      okText={t('bulk.submit')}
      okButtonProps={{ disabled: !field, 'data-action': 'bulk-update-ok' }}
      confirmLoading={busy}
      onCancel={onCancel}
      onOk={async () => {
        if (!field || errs.length > 0) return
        setBusy(true)
        try {
          await onSubmit(field, values[field])
        } finally {
          setBusy(false)
        }
      }}
    >
      <Space orientation="vertical" style={{ width: '100%' }}>
        <Typography.Text>{t('bulk.field')}</Typography.Text>
        <Select
          data-bulk-field
          aria-label={t('bulk.field')}
          style={{ width: '100%' }}
          placeholder={t('bulk.pickField')}
          value={field}
          options={fields.map((f) => ({ value: f.name, label: f.title }))}
          onChange={(v: string) => {
            setField(v)
            setValues({})
            setErrs([])
          }}
        />
        {one && (
          <SchemaForm
            key={field}
            schema={one}
            data={values}
            config={{ object, mode: 'edit' }}
            onChange={(d, e) => {
              setValues(d)
              setErrs(e)
            }}
          />
        )}
        {one && <Typography.Text type="secondary">{t('bulk.emptyMeansClear')}</Typography.Text>}
      </Space>
    </Modal>
  )
}

function BulkTransitionDialog({
  title,
  object,
  input,
  onCancel,
  onSubmit,
}: {
  title: string
  object: string
  input?: ObjectSchema
  onCancel: () => void
  onSubmit: (input: Record<string, unknown> | undefined) => Promise<void>
}) {
  const { t } = useTranslation()
  const [values, setValues] = useState<Record<string, unknown>>({})
  const [errs, setErrs] = useState<ErrorObject[]>([])
  const [busy, setBusy] = useState(false)
  const hasInput = Object.keys(input?.properties ?? {}).length > 0
  return (
    <Modal
      open
      title={title}
      okText={t('bulk.submit')}
      okButtonProps={{ 'data-action': 'bulk-transition-ok' }}
      confirmLoading={busy}
      onCancel={onCancel}
      onOk={async () => {
        if (errs.length > 0) return
        setBusy(true)
        try {
          const clean = Object.fromEntries(Object.entries(values).filter(([, v]) => v !== undefined && v !== ''))
          await onSubmit(hasInput ? clean : undefined)
        } finally {
          setBusy(false)
        }
      }}
    >
      <Space orientation="vertical" style={{ width: '100%' }}>
        <Typography.Text type="secondary">{t('bulk.transitionHint')}</Typography.Text>
        {hasInput && input && (
          <SchemaForm
            schema={input}
            data={values}
            config={{ object, mode: 'edit' }}
            onChange={(d, e) => {
              setValues(d)
              setErrs(e)
            }}
          />
        )}
      </Space>
    </Modal>
  )
}
