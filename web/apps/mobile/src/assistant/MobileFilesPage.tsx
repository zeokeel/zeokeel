import { useQueries, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  type ApiClient,
  type AppItemV2,
  type AssistantFileItem,
  type AttachApp,
  type AttachField,
  type AttachObject,
  type AttachRecordOption,
  attachAppsFrom,
  attachAssistantFile,
  attachableAppKeys,
  deleteAssistantFile,
  listAssistantFiles,
  requestAssistantDownload,
  searchAttachRecords,
  startBrowserDownload,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { loadManifest, previewUrl, useApiClient } from '@zeokeel/renderer'
import { EmptyState, errorText, formatFileSize, tokens, useDateTimeFormat } from '@zeokeel/ui'
import { ActionSheet, Button, Dialog, List, NoticeBar, Popup, SearchBar, Toast } from 'antd-mobile'
import { useEffect, useState } from 'react'
import { useNavigate } from 'react-router'
import { idem } from '../client.ts'
import { ErrorView, Loading, Page } from '../layout/Page.tsx'
import { filePreviewHref } from './MobileFilePreview.tsx'
import { MobileProcessBar, MobileProcessTag, MobileTidyHint } from './MobileWorkspaceTidy.tsx'
import { MobileOrganizeSheet, type OrganizeOp } from './mobileFileOrganize.tsx'

const FILES_KEY = ['platform.assistant.file.list', 'mobile'] as const

/** 下载一个文件：工作区文件经下载令牌（流式、不限大小，ADR-299）；应用附件经 <app>.file.get。 */
export async function downloadAssistantItem(client: ApiClient, f: AssistantFileItem): Promise<void> {
  if (f.appFile) {
    const out = await client.call<{ downloadUrl: string; downloadToken: string }>(`${f.appFile.app}.file.get`, {
      fileId: f.appFile.fileId,
    })
    window.open(previewUrl(out.downloadUrl, out.downloadToken), '_blank', 'noopener')
    return
  }
  const d = await requestAssistantDownload(client, { path: f.path })
  startBrowserDownload(d.url, d.name)
}

/** 本人可保存附件的应用（ADR-301）。 */
function useAttachApps(client: ApiClient, enabled: boolean) {
  const apps = useQuery({
    queryKey: ['platform.app.list'],
    enabled,
    queryFn: async ({ signal }) =>
      (await client.call<{ items: AppItemV2[] }>('platform.app.list', {}, { signal })).items,
  })
  const keys = attachableAppKeys(apps.data ?? [])
  const manifests = useQueries({
    queries: keys.map((key) => ({
      queryKey: ['manifest', key],
      enabled,
      retry: false,
      staleTime: 60_000,
      queryFn: ({ signal }: { signal: AbortSignal }) => loadManifest(client, key, signal),
    })),
  })
  const byKey: Parameters<typeof attachAppsFrom>[1] = {}
  keys.forEach((k, i) => {
    ;(byKey as Record<string, unknown>)[k] = manifests[i]?.data
  })
  return {
    apps: attachAppsFrom(apps.data ?? [], byKey),
    pending: enabled && (apps.isPending || manifests.some((m) => m.isPending)),
    noApps: !apps.isPending && keys.length === 0,
  }
}

/**
 * 保存到记录（全屏分步，ADR-301）：应用 → 对象 → 记录（搜索）→ 附件字段。
 * 只有一个选项的步骤自动跳过。
 */
export function MobileSaveToRecord({ file, onClose }: { file: AssistantFileItem | undefined; onClose: () => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const navigate = useNavigate()
  const open = file !== undefined
  const targets = useAttachApps(client, open)
  const [app, setApp] = useState<AttachApp>()
  const [obj, setObj] = useState<AttachObject>()
  const [record, setRecord] = useState<AttachRecordOption>()
  const [q, setQ] = useState('')
  const [saving, setSaving] = useState(false)
  useEffect(() => {
    if (!open) {
      setApp(undefined)
      setObj(undefined)
      setRecord(undefined)
      setQ('')
    }
  }, [open])
  const pickApp = (a: AttachApp) => {
    setApp(a)
    setObj(a.objects.length === 1 ? a.objects[0] : undefined)
  }
  useEffect(() => {
    const only = targets.apps.length === 1 ? targets.apps[0] : undefined
    if (open && !app && only) {
      setApp(only)
      setObj(only.objects.length === 1 ? only.objects[0] : undefined)
    }
  }, [open, app, targets.apps])
  const records = useQuery({
    queryKey: ['m-attach-records', app?.key, obj?.object, q],
    enabled: open && !!app && !!obj && !record,
    retry: false,
    queryFn: ({ signal }) =>
      searchAttachRecords(client, app?.key ?? '', obj?.object ?? '', obj?.titleField, q, { signal }),
  })

  const save = async (field: AttachField) => {
    if (!file || !app || !obj || !record) return
    setSaving(true)
    try {
      const out = await attachAssistantFile(
        client,
        { path: file.path, app: app.key, object: obj.object, recordId: record.id, field: field.name },
        idem(),
      )
      onClose()
      const go = await Dialog.confirm({
        content: (
          <span data-zk="m-save-to-record-done">
            {t('assistantFiles.saved', { record: out.recordTitle || record.title, field: field.title })}
          </span>
        ),
        confirmText: t('assistantFiles.openRecord'),
        cancelText: t('common.cancel'),
      })
      if (go)
        navigate(
          `/a/${encodeURIComponent(app.key)}/objects/${encodeURIComponent(obj.object)}/${encodeURIComponent(record.id)}`,
        )
    } catch (e) {
      Toast.show({ icon: 'fail', content: `${t('assistantFiles.failed')}：${errorText(t, e)}` })
    } finally {
      setSaving(false)
    }
  }

  const back = () => {
    if (record) setRecord(undefined)
    else if (obj && app && app.objects.length > 1) setObj(undefined)
    else if (app && targets.apps.length > 1) {
      setApp(undefined)
      setObj(undefined)
    } else onClose()
  }

  let body: React.ReactNode
  if (targets.pending) body = <Loading />
  else if (targets.apps.length === 0)
    body = (
      <div className="m-pad" data-zk="m-save-to-record-empty">
        <EmptyState
          illustration="inbox"
          size="compact"
          title={targets.noApps ? t('assistantFiles.noApps') : t('assistantFiles.noTargets')}
        />
      </div>
    )
  else if (!app)
    body = (
      <List header={t('assistantFiles.pickApp')} data-zk="m-save-to-record-apps">
        {targets.apps.map((a) => (
          <List.Item key={a.key} arrow data-action="m-save-to-app" data-app={a.key} onClick={() => pickApp(a)}>
            {a.name}
          </List.Item>
        ))}
      </List>
    )
  else if (!obj)
    body = (
      <List header={t('assistantFiles.pickObject')} data-zk="m-save-to-record-objects">
        {app.objects.map((o) => (
          <List.Item key={o.object} arrow data-action="m-save-to-object" onClick={() => setObj(o)}>
            {o.title}
          </List.Item>
        ))}
      </List>
    )
  else if (!record)
    body = (
      <div data-zk="m-save-to-record-records">
        <div className="m-pad">
          <SearchBar placeholder={t('assistantFiles.pickRecord')} value={q} onChange={setQ} />
        </div>
        {records.isPending ? (
          <Loading />
        ) : records.isError ? (
          <ErrorView error={records.error} inline onRetry={() => void records.refetch()} />
        ) : (records.data ?? []).length === 0 ? (
          <div className="m-pad">
            <EmptyState illustration="search" size="compact" title={t('assistantFiles.noRecords')} />
          </div>
        ) : (
          <List>
            {(records.data ?? []).map((r) => (
              <List.Item key={r.id} arrow data-action="m-save-to-record-pick" onClick={() => setRecord(r)}>
                {r.title}
              </List.Item>
            ))}
          </List>
        )}
      </div>
    )
  else
    body = (
      <List header={t('assistantFiles.pickField')} data-zk="m-save-to-record-fields">
        {obj.fields.map((f) => (
          <List.Item
            key={f.name}
            data-action="m-save-to-field"
            description={
              f.multiple
                ? t('assistantFiles.appendHint', { field: f.title })
                : t('assistantFiles.replaceHint', { field: f.title })
            }
            extra={
              <Button
                size="mini"
                color="primary"
                loading={saving}
                data-action="m-save-to-record-ok"
                onClick={() => void save(f)}
              >
                {t('assistantFiles.save')}
              </Button>
            }
          >
            {f.title}
          </List.Item>
        ))}
      </List>
    )

  return (
    <Popup
      visible={open}
      onMaskClick={onClose}
      position="right"
      bodyStyle={{ width: '100vw', height: '100%' }}
      destroyOnClose
    >
      <div className="m-page" data-zk="m-save-to-record">
        <div className="m-pad" style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2] }}>
          <Button size="small" fill="none" data-action="m-save-to-record-back" onClick={back}>
            {t('common.back')}
          </Button>
          <strong style={{ flex: 1, textAlign: 'center' }}>{t('assistantFiles.saveToTitle')}</strong>
          <Button size="small" fill="none" onClick={onClose}>
            {t('common.cancel')}
          </Button>
        </div>
        <div className="m-pad" style={{ color: 'var(--adm-color-weak)', overflowWrap: 'anywhere' }}>
          {t('assistantFiles.fileLabel')}：{file?.name}
          {app ? ` → ${app.name}` : ''}
          {obj ? ` · ${obj.title}` : ''}
          {record ? ` · ${record.title}` : ''}
        </div>
        <main className="m-body">{body}</main>
      </div>
    </Popup>
  )
}

/** /assistant/files：手机上的 "我的文件"（ADR-301）：下载、保存到记录、删除。 */
export function MobileFilesPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const fmt = useDateTimeFormat()
  // 默认不列助理过程文件（ADR-362），"显示全部"时一并列出
  const [showAll, setShowAll] = useState(false)
  const q = useQuery({
    queryKey: showAll ? [...FILES_KEY, 'everything'] : FILES_KEY,
    queryFn: ({ signal }) => listAssistantFiles(client, { all: showAll, signal }),
  })
  const hiddenCount = q.data?.hiddenCount ?? 0
  const [current, setCurrent] = useState<AssistantFileItem>()
  const [saveTo, setSaveTo] = useState<AssistantFileItem>()
  // 新建文件夹 / 重命名 / 移动（ADR-481）；本次新建的空文件夹也可作为移动目标
  const [organize, setOrganize] = useState<OrganizeOp>()
  const [createdFolders, setCreatedFolders] = useState<string[]>([])
  const navigate = useNavigate()
  const available = q.data?.workspace.available === true
  const items = q.data?.items ?? []
  const isWorkspace = (f: AssistantFileItem) => available && f.source === 'workspace'

  const download = async (f: AssistantFileItem) => {
    try {
      await downloadAssistantItem(client, f)
      Toast.show({ content: t('assistantFiles.downloadStarted', { name: f.name }) })
    } catch (e) {
      Toast.show({ icon: 'fail', content: `${t('assistantFiles.downloadFailed')}：${errorText(t, e)}` })
    }
  }
  const remove = async (f: AssistantFileItem) => {
    if (!(await Dialog.confirm({ content: t('assistantFiles.deleteConfirm', { name: f.name }) }))) return
    try {
      await deleteAssistantFile(client, f.path, idem())
      Toast.show({ icon: 'success', content: t('assistantFiles.deleted') })
      void qc.invalidateQueries({ queryKey: FILES_KEY })
    } catch (e) {
      Toast.show({ icon: 'fail', content: errorText(t, e) })
    }
  }
  const actions = current
    ? [
        ...(isWorkspace(current)
          ? [{ key: 'preview', text: t('filePreview.preview'), onClick: () => navigate(filePreviewHref(current.path)) }]
          : []),
        ...(isWorkspace(current) || current.appFile
          ? [{ key: 'download', text: t('assistantFiles.download'), onClick: () => void download(current) }]
          : []),
        ...(isWorkspace(current)
          ? [
              { key: 'save', text: t('assistantFiles.saveTo'), onClick: () => setSaveTo(current) },
              {
                key: 'rename',
                text: t('assistantFiles.rename'),
                onClick: () => setOrganize({ mode: 'rename', target: { path: current.path, name: current.name } }),
              },
              {
                key: 'move',
                text: t('assistantFiles.move'),
                onClick: () => setOrganize({ mode: 'move', target: { path: current.path, name: current.name } }),
              },
              { key: 'delete', text: t('assistantFiles.delete'), danger: true, onClick: () => void remove(current) },
            ]
          : []),
      ]
    : []

  return (
    <Page title={t('assistantFiles.mobileTitle')}>
      <div data-zk="m-files">
        {q.data && !available && (
          <NoticeBar content={t('assistantFiles.mobileDegraded')} color="info" wrap data-zk="m-files-degraded" />
        )}
        {available && (
          <div className="m-pad" style={{ display: 'flex', justifyContent: 'flex-end' }}>
            <Button size="small" data-action="m-files-mkdir" onClick={() => setOrganize({ mode: 'mkdir' })}>
              {t('assistantFiles.mkdir')}
            </Button>
          </div>
        )}
        {available && <MobileTidyHint count={q.data?.legacyHiddenCount ?? 0} onReview={() => setShowAll(true)} />}
        {available && (
          <MobileProcessBar
            hidden={hiddenCount}
            showAll={showAll}
            onToggle={setShowAll}
            processItems={items.filter((f) => f.role === 'process' && f.source === 'workspace')}
            onCleaned={() => void qc.invalidateQueries({ queryKey: FILES_KEY })}
          />
        )}
        {q.isPending ? (
          <Loading />
        ) : q.isError ? (
          <ErrorView error={q.error} onRetry={() => void q.refetch()} />
        ) : items.length === 0 && hiddenCount > 0 ? null : items.length === 0 ? (
          <div className="m-pad">
            <EmptyState illustration="inbox" title={t('assistantFiles.mobileEmpty')} />
          </div>
        ) : (
          <List>
            {items.map((f) => (
              <List.Item
                key={`${f.source}:${f.path}:${f.taskId ?? ''}`}
                data-zk="m-files-row"
                data-path={f.path}
                arrow
                description={`${formatFileSize(f.bytes, { style: 'fixed' })} · ${fmt.dateTime(f.modifiedAt)}`}
                onClick={() => setCurrent(f)}
              >
                <span style={{ overflowWrap: 'anywhere' }}>{f.name}</span>
                {f.role === 'process' && <MobileProcessTag />}
              </List.Item>
            ))}
          </List>
        )}
      </div>
      <ActionSheet
        visible={current !== undefined && actions.length > 0}
        actions={actions}
        extra={current?.name}
        cancelText={t('common.cancel')}
        onClose={() => setCurrent(undefined)}
        closeOnAction
      />
      <MobileSaveToRecord file={saveTo} onClose={() => setSaveTo(undefined)} />
      <MobileOrganizeSheet
        op={organize}
        paths={items.filter((f) => f.source === 'workspace').map((f) => f.path)}
        created={createdFolders}
        onClose={() => setOrganize(undefined)}
        onDone={(dir) => {
          if (dir) setCreatedFolders((cur) => (cur.includes(dir) ? cur : [...cur, dir]))
          setOrganize(undefined)
          void qc.invalidateQueries({ queryKey: FILES_KEY })
        }}
      />
    </Page>
  )
}
