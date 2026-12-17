// 记录的单条操作界面（ADR-115、116，第 12.3.2 节）：更换负责人对话框（详情页与选中行工具栏）、删除确认与 "撤销"、
// 列表页的 "最近删除" 抽屉。按 /api/capabilities 显示（recordOps）。

import { useQuery, useQueryClient } from '@tanstack/react-query'
import { idem } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { SchemaForm } from '@zeokeel/jsonforms-antd'
import { errorText } from '@zeokeel/ui'
import type { ErrorObject } from 'ajv'
import { Alert, App, Button, Drawer, Dropdown, List, Modal, Skeleton, Typography } from 'antd'
import { type ReactNode, useState } from 'react'
import { type BulkResult, runEach } from './actions.ts'
import { useApiClient } from './context.tsx'
import { capabilityId, type QueryResult } from './data.ts'
import { formatAt } from './format.ts'
import type { UiManifest } from './manifest.ts'
import {
  ASSIGN_FIELD,
  assignArgs,
  assignSchema,
  deleteArgs,
  deletedByMeArgs,
  recordTitleOf,
  restoreArgs,
} from './recordOps.ts'
import { classifySubmitError } from './submit.ts'
import { useFormatOptions } from './useFormat.ts'

type Rec = Record<string, unknown>

/** failureText：记录操作失败的业务文案（冲突 / 锁定 / 校验逐条 / 其余统一错误；桌面与手机共用）。 */
export function failureText(t: (k: string) => string, e: unknown): string {
  const f = classifySubmitError(e, {})
  if (f.kind === 'conflict') return t('form.conflictTitle')
  if (f.kind === 'locked') return t('form.locked')
  if (f.kind === 'validation') return [f.message, ...f.errors.map((x) => x.message)].join('；')
  return f.message
}

export interface AssignDialogProps {
  app: string
  object: string
  /** 要更换负责人的记录（需带 id 与 row_version）；多条时逐条调用 assign。 */
  records: readonly Rec[]
  /** 记录显示名（多条失败列表用）。 */
  labelOf?: (id: string) => string
  onCancel: () => void
  /** 至少一条成功后调用。 */
  onDone: () => void
}

/** 更换负责人对话框：选择新负责人后调用 <obj>.assign（ADR-115）。 */
export function AssignDialog({ app, object, records, labelOf, onCancel, onDone }: AssignDialogProps) {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const client = useApiClient()
  const [values, setValues] = useState<Rec>({})
  const [errs, setErrs] = useState<ErrorObject[]>([])
  const [tried, setTried] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const [report, setReport] = useState<BulkResult | null>(null)
  const cap = capabilityId(app, object, 'assign')

  const submit = async () => {
    setTried(true)
    const owner = values[ASSIGN_FIELD]
    if (errs.length > 0 || typeof owner !== 'string' || owner === '') return
    setBusy(true)
    setError(undefined)
    try {
      if (records.length === 1) {
        try {
          await client.call(cap, assignArgs(records[0] as Rec, owner), idem())
          void message.success(t('recordOps.assignDone'))
          onDone()
        } catch (e) {
          setError(failureText(t, e))
        }
        return
      }
      const byId = new Map(records.map((r) => [String(r.id), r]))
      const r = await runEach([...byId.keys()], (id) =>
        client.call(cap, assignArgs(byId.get(id) as Rec, owner), idem()),
      )
      if (r.failures.length === 0) {
        void message.success(t('recordOps.bulkDone', { ok: r.ok }))
        onDone()
      } else setReport(r)
    } finally {
      setBusy(false)
    }
  }

  if (report) {
    // 部分成功：关闭结果时再刷新（onDone 会关闭对话框）
    const close = () => (report.ok > 0 ? onDone() : onCancel())
    return (
      <Modal
        open
        title={t('recordOps.bulkFailedTitle')}
        onCancel={close}
        footer={
          <Button type="primary" data-action="assign-report-close" onClick={close}>
            {t('runtime.action.close')}
          </Button>
        }
      >
        <Typography.Paragraph data-assign-summary>
          {t('recordOps.bulkPartial', { ok: report.ok, failed: report.failures.length })}
        </Typography.Paragraph>
        <List
          size="small"
          dataSource={report.failures}
          renderItem={(f) => (
            <List.Item key={f.id} data-assign-failure={f.id}>
              <Typography.Text>{labelOf?.(f.id) ?? f.id}</Typography.Text>
              <Typography.Text type="danger">{failureText(t, f.error)}</Typography.Text>
            </List.Item>
          )}
        />
      </Modal>
    )
  }
  return (
    <Modal
      open
      title={t('recordOps.assign')}
      okText={t('recordOps.assignSubmit')}
      okButtonProps={{ 'data-action': 'assign-submit', loading: busy }}
      onCancel={onCancel}
      onOk={() => void submit()}
      data-assign-dialog
    >
      <Typography.Paragraph type="secondary">
        {records.length > 1 ? t('recordOps.assignBulkHint', { count: records.length }) : t('recordOps.assignHint')}
      </Typography.Paragraph>
      <SchemaForm
        schema={assignSchema(t('recordOps.newOwner'))}
        data={values}
        config={{ object, mode: 'edit' }}
        validationMode={tried ? 'ValidateAndShow' : 'ValidateAndHide'}
        onChange={(d, e) => {
          setValues(d)
          setErrs(e)
        }}
      />
      {error && <Alert style={{ marginTop: 12 }} type="error" showIcon title={error} data-assign-error />}
    </Modal>
  )
}

export interface DeleteRecordOptions {
  app: string
  m: UiManifest
  object: string
  /** 能否自行恢复（有 restore 与 delete，ADR-116）：决定确认文案与提示中是否带 "撤销"。 */
  canRestore: boolean
  /** 删除成功后（例如回到列表）。 */
  onDeleted: () => void
  /** 撤销（恢复成功）后（例如回到该记录）。 */
  onRestored?: () => void
}

/** useDeleteRecord：返回 remove(记录)：危险确认 → <obj>.delete → 提示 "已删除「…」"，可恢复时带 "撤销"。 */
export function useDeleteRecord({ app, m, object, canRestore, onDeleted, onRestored }: DeleteRecordOptions) {
  const { t } = useTranslation()
  const { message, modal } = App.useApp()
  const client = useApiClient()
  const qc = useQueryClient()
  // 列表与记录的缓存在删除、恢复后失效（回到列表时不显示已删除的记录）
  const invalidate = (id?: string) =>
    Promise.all([
      qc.invalidateQueries({ queryKey: ['query', app, object] }),
      qc.invalidateQueries({ queryKey: ['deleted-by-me', app, object] }),
      ...(id ? [qc.invalidateQueries({ queryKey: ['get', app, object, id] })] : []),
    ])

  const undo = async (id: string, title: string, key: string) => {
    message.destroy(key)
    try {
      await client.call(capabilityId(app, object, 'restore'), restoreArgs(id), idem())
      await invalidate(id)
      void message.success(t('recordOps.restored', { title }))
      onRestored?.()
    } catch (e) {
      void message.error(errorText(t, e))
    }
  }

  return (record: Rec) => {
    const title = recordTitleOf(m, object, record)
    const id = String(record.id)
    modal.confirm({
      title: t('recordOps.deleteTitle', { title }),
      content: canRestore ? t('recordOps.deleteHintRecover') : t('recordOps.deleteHintAdmin'),
      okText: t('recordOps.deleteOk'),
      okButtonProps: { danger: true, 'data-action': 'delete-confirm' } as { danger: boolean },
      cancelText: t('common.cancel'),
      onOk: async () => {
        try {
          await client.call(capabilityId(app, object, 'delete'), deleteArgs(record), idem())
        } catch (e) {
          void message.error(failureText(t, e))
          return
        }
        void invalidate()
        const key = `deleted:${id}`
        void message.open({
          key,
          type: 'success',
          duration: 8,
          content: (
            <span data-record-deleted={id}>
              {t('recordOps.deleted', { title })}
              {canRestore && (
                <Button type="link" size="small" data-action="undo-delete" onClick={() => void undo(id, title, key)}>
                  {t('recordOps.undo')}
                </Button>
              )}
            </span>
          ),
        })
        onDeleted()
      },
    })
  }
}

export interface RecordMoreMenuProps {
  assign?: (() => void) | undefined
  remove?: (() => void) | undefined
  disabled?: boolean
}

/** 详情页右上角的 "更多"：更换负责人、删除（没有可用项时不显示）。 */
export function RecordMoreMenu({ assign, remove, disabled }: RecordMoreMenuProps) {
  const { t } = useTranslation()
  const items = [
    ...(assign ? [{ key: 'assign', label: <span data-action="assign">{t('recordOps.assign')}</span> }] : []),
    ...(remove
      ? [{ key: 'delete', danger: true, label: <span data-action="delete">{t('recordOps.delete')}</span> }]
      : []),
  ]
  if (items.length === 0) return null
  return (
    <Dropdown
      trigger={['click']}
      disabled={disabled}
      menu={{
        items,
        onClick: ({ key }) => (key === 'assign' ? assign?.() : remove?.()),
      }}
    >
      <Button data-action="record-more">{t('recordOps.more')}</Button>
    </Dropdown>
  )
}

export interface RecentlyDeletedProps {
  app: string
  m: UiManifest
  object: string
  /** 恢复成功后（刷新列表）。 */
  onRestored: () => void
}

/** 列表页头的 "最近删除"：抽屉列出本人删除、仍在保留期内的记录，可逐条恢复（ADR-116）。 */
export function RecentlyDeletedButton({ app, m, object, onRestored }: RecentlyDeletedProps) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  return (
    <>
      <Button data-action="recently-deleted" onClick={() => setOpen(true)}>
        {t('recordOps.recentlyDeleted')}
      </Button>
      {open && (
        <RecentlyDeletedDrawer app={app} m={m} object={object} onRestored={onRestored} onClose={() => setOpen(false)} />
      )}
    </>
  )
}

/** "最近删除" 抽屉：本人删除、仍在保留期内的记录，可逐条恢复（ADR-116）。 */
export function RecentlyDeletedDrawer({
  app,
  m,
  object,
  onRestored,
  onClose,
}: RecentlyDeletedProps & { onClose: () => void }) {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const client = useApiClient()
  const fmt = useFormatOptions()
  const [busy, setBusy] = useState<string>()
  const objectTitle = m.objects[object]?.title ?? object
  const q = useQuery({
    queryKey: ['deleted-by-me', app, object],
    queryFn: ({ signal }) =>
      client.call<QueryResult>(capabilityId(app, object, 'query'), deletedByMeArgs(m, object), { signal }),
  })
  const restore = async (r: Rec) => {
    const id = String(r.id)
    setBusy(id)
    try {
      await client.call(capabilityId(app, object, 'restore'), restoreArgs(id), idem())
      void message.success(t('recordOps.restored', { title: recordTitleOf(m, object, r) }))
      onRestored()
      await q.refetch()
    } catch (e) {
      void message.error(errorText(t, e))
    } finally {
      setBusy(undefined)
    }
  }
  let body: ReactNode
  if (q.error) body = <Alert type="error" showIcon title={errorText(t, q.error)} />
  else if (!q.data) body = <Skeleton active />
  else
    body = (
      <List
        dataSource={q.data.items}
        locale={{ emptyText: t('recordOps.recentlyDeletedEmpty', { object: objectTitle }) }}
        renderItem={(r) => (
          <List.Item
            key={String(r.id)}
            data-deleted-record={String(r.id)}
            actions={[
              <Button
                key="restore"
                size="small"
                data-action="restore"
                loading={busy === String(r.id)}
                onClick={() => void restore(r)}
              >
                {t('recordOps.restore')}
              </Button>,
            ]}
          >
            <List.Item.Meta
              title={recordTitleOf(m, object, r)}
              description={
                typeof r.deleted_at === 'string' ? t('recordOps.deletedAt', { at: formatAt(r.deleted_at, fmt) }) : null
              }
            />
          </List.Item>
        )}
      />
    )
  return (
    <Drawer
      open
      width={440}
      title={t('recordOps.recentlyDeletedTitle', { object: objectTitle })}
      onClose={onClose}
      data-recently-deleted
    >
      <Typography.Paragraph type="secondary">{t('recordOps.recentlyDeletedHint')}</Typography.Paragraph>
      {body}
    </Drawer>
  )
}
