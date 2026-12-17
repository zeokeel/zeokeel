import { useQueries, useQuery } from '@tanstack/react-query'
import {
  type ApiClient,
  type AppItemV2,
  type AttachRecordOption,
  attachAppsFrom,
  attachAssistantFile,
  attachableAppKeys,
  searchAttachRecords,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { loadManifest, useApiClient } from '@zeokeel/renderer'
import { EmptyState, errorText, tokens } from '@zeokeel/ui'
import { Alert, App, Form, Modal, Select, Skeleton, Typography } from 'antd'
import { useEffect, useMemo, useRef, useState } from 'react'
import { Link } from 'react-router'
import { appsQuery } from '../../shared/apps.ts'
import { idem } from '../../shared/useAction.ts'

/** 要保存的工作区文件。 */
export interface SaveToRecordFile {
  path: string
  name: string
}

/** 本人可保存附件的应用（逐个读取清单，只保留有可写附件字段的应用，ADR-301）。 */
export function useAttachApps(client: ApiClient, enabled: boolean) {
  // 与其他页面共用 platform.app.list 缓存（AppItem[]，ADR-219）；后端返回的条目本就含 V2 字段。
  const apps = useQuery({ ...appsQuery(client), enabled })
  const keys = attachableAppKeys((apps.data ?? []) as AppItemV2[])
  const manifests = useQueries({
    queries: keys.map((key) => ({
      queryKey: ['manifest', key],
      enabled,
      retry: false,
      staleTime: 60_000,
      queryFn: ({ signal }: { signal: AbortSignal }) => loadManifest(client, key, signal),
    })),
  })
  const byKey: Record<string, Parameters<typeof attachAppsFrom>[1][string]> = {}
  keys.forEach((k, i) => {
    byKey[k] = manifests[i]?.data as Parameters<typeof attachAppsFrom>[1][string]
  })
  const pending = apps.isPending || manifests.some((m) => m.isPending)
  return {
    apps: attachAppsFrom(apps.data ?? [], byKey),
    pending: enabled && pending,
    error: apps.error,
    noApps: !apps.isPending && keys.length === 0,
  }
}

/** "保存到记录" 对话框（ADR-301）：应用 → 对象 → 记录（搜索）→ 附件字段。 */
export function SaveToRecordDialog({ file, onClose }: { file: SaveToRecordFile | undefined; onClose: () => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const { message } = App.useApp()
  const open = file !== undefined
  const targets = useAttachApps(client, open)
  const [app, setApp] = useState<string>()
  const [object, setObject] = useState<string>()
  const [record, setRecord] = useState<AttachRecordOption>()
  const [field, setField] = useState<string>()
  const [q, setQ] = useState('')
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string>()
  const appT = targets.apps.find((a) => a.key === app)
  const objT = appT?.objects.find((o) => o.object === object)
  const fieldT = objT?.fields.find((f) => f.name === field)

  // 打开时重置；只有一个选项时自动选中
  useEffect(() => {
    if (!open) {
      setApp(undefined)
      setObject(undefined)
      setRecord(undefined)
      setField(undefined)
      setQ('')
      setError(undefined)
    }
  }, [open])
  useEffect(() => {
    if (!app && targets.apps.length === 1) setApp(targets.apps[0]?.key)
  }, [app, targets.apps])
  useEffect(() => {
    if (appT && !object && appT.objects.length === 1) setObject(appT.objects[0]?.object)
  }, [appT, object])
  useEffect(() => {
    if (objT && !field && objT.fields.length === 1) setField(objT.fields[0]?.name)
  }, [objT, field])

  // 记录搜索（输入停顿 250ms 后查询）
  const [kw, setKw] = useState('')
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined)
  useEffect(() => {
    clearTimeout(timer.current)
    timer.current = setTimeout(() => setKw(q), 250)
    return () => clearTimeout(timer.current)
  }, [q])
  const records = useQuery({
    queryKey: ['assistant-attach-records', app, object, kw],
    enabled: open && !!app && !!objT,
    retry: false,
    queryFn: ({ signal }) => searchAttachRecords(client, app ?? '', object ?? '', objT?.titleField, kw, { signal }),
  })
  const recordOptions = useMemo(() => {
    const items = records.data ?? []
    const list = record && !items.some((r) => r.id === record.id) ? [record, ...items] : items
    return list.map((r) => ({ value: r.id, label: r.title }))
  }, [records.data, record])

  const save = async () => {
    if (!file || !app || !object || !record || !field) return
    setSaving(true)
    setError(undefined)
    try {
      const out = await attachAssistantFile(
        client,
        { path: file.path, app, object, recordId: record.id, field },
        idem(),
      )
      const recordTitle = out.recordTitle || record.title
      const href = `/a/${encodeURIComponent(app)}/objects/${encodeURIComponent(object)}/${encodeURIComponent(record.id)}`
      void message.success({
        content: (
          <span data-zk="save-to-record-done">
            {t('assistantFiles.saved', { record: recordTitle, field: fieldT?.title ?? field })}{' '}
            <Link to={href} data-action="save-to-record-open">
              {t('assistantFiles.openRecord')}
            </Link>
          </span>
        ),
        duration: 6,
      })
      onClose()
    } catch (e) {
      setError(errorText(t, e))
    } finally {
      setSaving(false)
    }
  }

  const noTargets = !targets.pending && targets.apps.length === 0
  return (
    <Modal
      open={open}
      title={t('assistantFiles.saveToTitle')}
      onCancel={onClose}
      onOk={() => void save()}
      okText={t('assistantFiles.save')}
      okButtonProps={{
        disabled: !record || !field || noTargets,
        loading: saving,
        ...({ 'data-action': 'save-to-record-ok' } as Record<`data-${string}`, string>),
      }}
      destroyOnHidden
      width={560}
    >
      <div data-zk="save-to-record-dialog">
        <Typography.Paragraph type="secondary" style={{ marginBottom: tokens.space[3], overflowWrap: 'anywhere' }}>
          {t('assistantFiles.fileLabel')}：{file?.name}
        </Typography.Paragraph>
        {targets.pending ? (
          <div data-zk="save-to-record-loading">
            <Typography.Text type="secondary">{t('assistantFiles.loadingTargets')}</Typography.Text>
            <Skeleton active paragraph={{ rows: 3 }} />
          </div>
        ) : noTargets ? (
          <div data-zk="save-to-record-empty">
            <EmptyState
              size="compact"
              illustration="inbox"
              title={targets.noApps ? t('assistantFiles.noApps') : t('assistantFiles.noTargets')}
            />
          </div>
        ) : (
          <Form layout="vertical" requiredMark={false}>
            <Form.Item label={t('assistantFiles.app')}>
              <Select
                data-zk="save-to-record-app"
                placeholder={t('assistantFiles.pickApp')}
                value={app}
                showSearch
                optionFilterProp="label"
                options={targets.apps.map((a) => ({ value: a.key, label: a.name }))}
                onChange={(v: string) => {
                  setApp(v)
                  setObject(undefined)
                  setRecord(undefined)
                  setField(undefined)
                }}
              />
            </Form.Item>
            {appT && (
              <Form.Item label={t('assistantFiles.object')}>
                <Select
                  data-zk="save-to-record-object"
                  placeholder={t('assistantFiles.pickObject')}
                  value={object}
                  options={appT.objects.map((o) => ({ value: o.object, label: o.title }))}
                  onChange={(v: string) => {
                    setObject(v)
                    setRecord(undefined)
                    setField(undefined)
                  }}
                />
              </Form.Item>
            )}
            {objT && (
              <Form.Item label={t('assistantFiles.record')}>
                <Select
                  data-zk="save-to-record-record"
                  placeholder={t('assistantFiles.pickRecord')}
                  showSearch
                  filterOption={false}
                  value={record?.id}
                  searchValue={q}
                  onSearch={setQ}
                  loading={records.isFetching}
                  notFoundContent={records.isFetching ? undefined : t('assistantFiles.noRecords')}
                  options={recordOptions}
                  onChange={(v: string) => {
                    const hit = (records.data ?? []).find((r) => r.id === v)
                    if (hit) setRecord(hit)
                  }}
                />
              </Form.Item>
            )}
            {objT && (
              <Form.Item
                label={t('assistantFiles.field')}
                extra={
                  fieldT ? (
                    <span data-zk="save-to-record-hint">
                      {fieldT.multiple
                        ? t('assistantFiles.appendHint', { field: fieldT.title })
                        : t('assistantFiles.replaceHint', { field: fieldT.title })}
                    </span>
                  ) : undefined
                }
              >
                <Select
                  data-zk="save-to-record-field"
                  placeholder={t('assistantFiles.pickField')}
                  value={field}
                  options={objT.fields.map((f) => ({ value: f.name, label: f.title }))}
                  onChange={(v: string) => setField(v)}
                />
              </Form.Item>
            )}
          </Form>
        )}
        {error && (
          <Alert
            type="error"
            showIcon
            title={`${t('assistantFiles.failed')}：${error}`}
            data-zk="save-to-record-error"
          />
        )}
      </div>
    </Modal>
  )
}
