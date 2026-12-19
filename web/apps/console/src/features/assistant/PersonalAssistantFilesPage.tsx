import {
  DeleteOutlined,
  DownloadOutlined,
  EditOutlined,
  EyeOutlined,
  FileZipOutlined,
  FolderAddOutlined,
  FolderOpenOutlined,
  FolderOutlined,
  HistoryOutlined,
  MoreOutlined,
  PlusOutlined,
  UploadOutlined,
} from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  ASSISTANT_UPLOAD_MAX_BYTES,
  type AssistantFileItem,
  deleteAssistantFile,
  listAssistantFiles,
  localUploadResumeStore,
  requestAssistantDownload,
  startBrowserDownload,
  uploadAssistantFile,
  uploadAssistantFileChunked,
  workspaceFolders,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, EmptyState, ErrorState, errorText, PageHeader, tokens } from '@zeokeel/ui'
import { Alert, App, Button, Card, Dropdown, Modal, Skeleton, Space, Table, Tooltip } from 'antd'
import { useRef, useState } from 'react'
import { Link } from 'react-router'
import { useDateTime } from '../../shared/datetime.ts'
import { idem } from '../../shared/useAction.ts'
import { type UploadProgress, UploadProgressBar, useFileOrganize } from './FileOrganize.tsx'
import { FileTypeIcon } from './FileTypeIcon.tsx'
import { useFileActions } from './ThreadView.tsx'
import { FILES_KEY } from './useAssistantThread.ts'
import { WorkspaceBrowser } from './WorkspaceBrowser.tsx'
import { ProcessFilesBar, ProcessFileTag, TidyHint, workspaceLocation } from './WorkspaceTidy.tsx'
import { MY_RUNTIME_KEY, useWorkspaceUsage, WorkspaceUsageView } from './WorkspaceUsageCard.tsx'
import { bytesToBase64, formatBytes } from './workbench.ts'

/**
 * /assistant/files：我的文件（ADR-206）。
 * 列出助理工作区文件与任务产出（最近修改在前），可上传、下载、预览、删除；
 * 助理电脑未启用时降级为只看任务产出清单（应用附件仍可下载）。
 */
export function PersonalAssistantFilesPage() {
  const { t } = useTranslation()
  // 草稿区 / 归档区不显示内部路径与对话编号（ADR-359、360）
  const locationText = (p: string) => {
    const loc = workspaceLocation(p)
    return loc ? t(loc.key) : p
  }
  const client = useApiClient()
  const qc = useQueryClient()
  const dt = useDateTime()
  const { message } = App.useApp()
  const actions = useFileActions()
  const inputRef = useRef<HTMLInputElement>(null)
  const [uploading, setUploading] = useState(false)
  // 大文件分片上传（ADR-477）：进度与取消
  const [progress, setProgress] = useState<UploadProgress | undefined>()
  const abortRef = useRef<AbortController | undefined>(undefined)
  const [createdFolders, setCreatedFolders] = useState<string[]>([])
  const [selected, setSelected] = useState<string[]>([])
  const [zipping, setZipping] = useState(false)
  const [confirmDelete, setConfirmDelete] = useState<AssistantFileItem | undefined>()
  const [browse, setBrowse] = useState(false)
  // 默认不列助理过程文件（ADR-362）；"显示全部"时一并列出并标出
  const [showAll, setShowAll] = useState(false)
  const q = useQuery({
    queryKey: showAll ? [...FILES_KEY, 'all', 'everything'] : [...FILES_KEY, 'all'],
    queryFn: ({ signal }) => listAssistantFiles(client, { all: showAll, signal }),
  })
  const hiddenCount = q.data?.hiddenCount ?? 0
  const available = q.data?.workspace.available === true
  const items = q.data?.items ?? []
  const usage = useWorkspaceUsage()
  const refresh = () => {
    setSelected([])
    void qc.invalidateQueries({ queryKey: FILES_KEY })
    void qc.invalidateQueries({ queryKey: MY_RUNTIME_KEY })
  }

  const upload = async (file: File) => {
    setUploading(true)
    const ac = new AbortController()
    try {
      let out: AssistantFileItem
      if (file.size > ASSISTANT_UPLOAD_MAX_BYTES) {
        // 大文件分片上传，中断后从服务端已收到的位置续传（单文件上限默认 1 GB，ADR-477）
        abortRef.current = ac
        setProgress({ name: file.name, sent: 0, total: file.size })
        out = await uploadAssistantFileChunked(client, file, {
          ...idem(),
          signal: ac.signal,
          onProgress: (sent, total) => setProgress({ name: file.name, sent, total }),
          resume: localUploadResumeStore(), // 刷新页面后重新选择同一文件从断点续传（ADR-481）
        })
      } else {
        const b64 = bytesToBase64(new Uint8Array(await file.arrayBuffer()))
        out = await uploadAssistantFile(client, { name: file.name, contentBase64: b64 }, idem())
      }
      void message.success(t('assistantWorkbench.composer.uploadDone', { path: out.path }))
      refresh()
    } catch (e) {
      if (ac.signal.aborted) void message.info(t('assistantFileOrganize.uploadCanceled'))
      else void message.error(`${t('assistantWorkbench.composer.uploadFailed')}：${errorText(t, e)}`)
    } finally {
      abortRef.current = undefined
      setProgress(undefined)
      setUploading(false)
    }
  }
  // 打包下载（ADR-300）：多选的文件或某个文件夹；超过上限时服务端返回业务化提示
  const zip = async (target: { paths: string[] } | { dir: string }) => {
    setZipping(true)
    try {
      const d = await requestAssistantDownload(client, target)
      void message.info(t('assistantFiles.zipStarted', { count: d.files, size: formatBytes(d.bytes) }))
      startBrowserDownload(d.url, d.name)
    } catch (e) {
      void message.error(`${t('assistantFiles.downloadFailed')}：${errorText(t, e)}`)
    } finally {
      setZipping(false)
    }
  }
  const folders = [
    ...new Set(
      items.filter((f) => f.source === 'workspace' && f.path.includes('/')).map((f) => f.path.split('/')[0] ?? ''),
    ),
  ]
    .filter((d) => d !== '')
    .sort()
  // 新建文件夹 / 重命名 / 移动（ADR-477）：候选文件夹含各级上级与本页新建的空文件夹
  const allFolders = [
    ...new Set([
      ...workspaceFolders(items.filter((f) => f.source === 'workspace').map((f) => f.path)),
      ...createdFolders,
    ]),
  ].sort()
  const organize = useFileOrganize({
    folders: allFolders,
    onDone: (created) => {
      if (created) setCreatedFolders((xs) => (xs.includes(created) ? xs : [...xs, created]))
      refresh()
    },
  })
  const remove = async (f: AssistantFileItem) => {
    try {
      await deleteAssistantFile(client, f.path, idem())
      void message.success(t('assistantWorkbench.filesPage.deleted'))
      refresh()
    } catch (e) {
      void message.error(errorText(t, e))
    }
  }

  return (
    <div data-zk="assistant-files-page">
      <PageHeader
        title={t('assistantWorkbench.filesPage.title')}
        description={t('assistantWorkbench.filesPage.subtitle')}
        actions={
          available ? (
            <>
              {selected.length > 0 && (
                <Button
                  icon={<FileZipOutlined />}
                  loading={zipping}
                  data-action="files-zip-selected"
                  onClick={() => void zip({ paths: selected })}
                >
                  {t('assistantFiles.zipSelected', { count: selected.length })}
                </Button>
              )}
              <Button icon={<PlusOutlined />} data-action="files-mkdir" onClick={organize.openMkdir}>
                {t('assistantFileOrganize.mkdir')}
              </Button>
              <Button icon={<FolderOpenOutlined />} data-action="files-browse" onClick={() => setBrowse(true)}>
                {t('filePreview.browseWorkspace')}
              </Button>
              {folders.length > 0 && (
                <Dropdown
                  trigger={['click']}
                  menu={{
                    items: folders.map((d) => ({ key: d, label: <span data-folder={d}>{`${d}/`}</span> })),
                    onClick: ({ key }) => void zip({ dir: key }),
                  }}
                >
                  <Button icon={<FileZipOutlined />} loading={zipping} data-action="files-zip-folder">
                    {t('assistantFiles.zipFolder')}
                  </Button>
                </Dropdown>
              )}
              <input
                ref={inputRef}
                type="file"
                hidden
                data-zk="files-upload-input"
                onChange={(e) => {
                  const f = e.target.files?.[0]
                  e.target.value = ''
                  if (f) void upload(f)
                }}
              />
              <Button
                type="primary"
                icon={<UploadOutlined />}
                loading={uploading}
                data-action="files-upload"
                onClick={() => inputRef.current?.click()}
              >
                {t('assistantWorkbench.filesPage.upload')}
              </Button>
            </>
          ) : undefined
        }
      />
      <Card>
        <Space orientation="vertical" size={tokens.space[4]} style={{ width: '100%' }}>
          {usage && usage.kind !== 'disabled' && <WorkspaceUsageView usage={usage} filesLink={false} />}
          {progress && <UploadProgressBar progress={progress} onCancel={() => abortRef.current?.abort()} />}
          {q.data && !available && (
            <Alert
              type="info"
              showIcon
              data-zk="files-degraded"
              title={t('assistantWorkbench.filesPage.degradedTitle')}
              description={
                usage?.kind === 'disabled' && usage.reason
                  ? usage.reason
                  : t('assistantWorkbench.filesPage.degradedHint')
              }
            />
          )}
          {available && <TidyHint count={q.data?.legacyHiddenCount ?? 0} onReview={() => setShowAll(true)} />}
          {available && (
            <ProcessFilesBar
              hidden={hiddenCount}
              showAll={showAll}
              onToggle={(v) => {
                setSelected([])
                setShowAll(v)
              }}
              processItems={items.filter((f) => f.role === 'process' && f.source === 'workspace')}
              onCleaned={refresh}
            />
          )}
          {q.data?.truncated && (
            <Alert type="info" showIcon title={t('assistantWorkbench.filesPage.truncated', { count: items.length })} />
          )}
          {q.isPending ? (
            <Skeleton active paragraph={{ rows: 5 }} />
          ) : q.isError ? (
            <ErrorState error={q.error} onRetry={() => void q.refetch()} />
          ) : items.length === 0 && hiddenCount > 0 ? null : items.length === 0 ? (
            <EmptyState
              illustration="inbox"
              title={t('assistantWorkbench.filesPage.emptyTitle')}
              description={t('assistantWorkbench.filesPage.emptyHint')}
              action={
                <Link to="/assistant" data-action="files-go-assistant">
                  {t('assistantWorkbench.filesPage.goAssistant')}
                </Link>
              }
            />
          ) : (
            <Table<AssistantFileItem>
              data-zk="files-table"
              rowKey={(f) => `${f.source}:${f.path}:${f.taskId ?? ''}`}
              dataSource={items}
              rowSelection={
                available
                  ? {
                      selectedRowKeys: selected.map((p) => `workspace:${p}:`),
                      getCheckboxProps: (f) => ({ disabled: f.source !== 'workspace' }),
                      onChange: (_, rows) =>
                        setSelected(rows.filter((r) => r.source === 'workspace').map((r) => r.path)),
                    }
                  : undefined
              }
              pagination={items.length > 50 ? { pageSize: 50, showSizeChanger: false } : false}
              scroll={{ x: 640 }}
              columns={[
                {
                  key: 'name',
                  title: t('assistantWorkbench.filesPage.colName'),
                  render: (_, f) => {
                    const canPreview = available && f.source === 'workspace'
                    return (
                      <div style={{ display: 'flex', gap: tokens.space[2], alignItems: 'flex-start', minWidth: 0 }}>
                        <FileTypeIcon
                          name={f.name}
                          style={{ fontSize: tokens.font.size.lg, marginTop: tokens.space[1] }}
                        />
                        <div style={{ display: 'flex', flexDirection: 'column', minWidth: 0 }}>
                          {canPreview ? (
                            <button
                              type="button"
                              className="zk-text-link"
                              data-zk="files-row"
                              data-path={f.path}
                              data-action="files-open"
                              onClick={() => actions.open(f)}
                              style={{
                                overflowWrap: 'anywhere',
                                background: 'none',
                                border: 0,
                                padding: 0,
                                font: 'inherit',
                                color: cssVar('color.text'),
                                cursor: 'pointer',
                                textAlign: 'start',
                              }}
                            >
                              {f.name}
                            </button>
                          ) : (
                            <span data-zk="files-row" data-path={f.path} style={{ overflowWrap: 'anywhere' }}>
                              {f.name}
                            </span>
                          )}
                          {f.role === 'process' && <ProcessFileTag block />}
                          <span
                            style={{
                              fontSize: tokens.font.size.xs,
                              color: cssVar('color.textTertiary'),
                              overflowWrap: 'anywhere',
                            }}
                          >
                            {f.path !== f.name ? locationText(f.path) : ''}
                            {f.taskId && (
                              <>
                                {f.path !== f.name ? ' · ' : ''}
                                <Link
                                  to={`/assistant/tasks/${encodeURIComponent(f.taskId)}`}
                                  data-action="files-task-link"
                                >
                                  {t('assistantWorkbench.filesPage.fromTask')}
                                </Link>
                              </>
                            )}
                          </span>
                        </div>
                      </div>
                    )
                  },
                },
                {
                  key: 'size',
                  title: t('assistantWorkbench.filesPage.colSize'),
                  width: 110,
                  render: (_, f) => <span style={{ fontVariantNumeric: 'tabular-nums' }}>{formatBytes(f.bytes)}</span>,
                },
                {
                  key: 'modified',
                  title: t('assistantWorkbench.filesPage.colModified'),
                  width: 180,
                  render: (_, f) => dt(f.modifiedAt),
                },
                {
                  // B11：固定 "下载" 图标按钮 + "⋯" 菜单，各行对齐
                  key: 'actions',
                  title: t('assistantWorkbench.filesPage.colActions'),
                  width: 96,
                  align: 'right',
                  render: (_, f) => {
                    const readable = (available && f.source === 'workspace') || !!f.appFile
                    const own = available && f.source === 'workspace'
                    const menu = own
                      ? [
                          { key: 'preview', icon: <EyeOutlined />, label: t('filePreview.preview') },
                          { key: 'versions', icon: <HistoryOutlined />, label: t('filePreview.versions') },
                          { key: 'save', icon: <FolderAddOutlined />, label: t('assistantFiles.saveTo') },
                          { key: 'rename', icon: <EditOutlined />, label: t('assistantFileOrganize.rename') },
                          { key: 'move', icon: <FolderOutlined />, label: t('assistantFileOrganize.move') },
                          { type: 'divider' as const },
                          {
                            key: 'delete',
                            icon: <DeleteOutlined />,
                            danger: true,
                            label: t('assistantWorkbench.filesPage.delete'),
                          },
                        ]
                      : []
                    return (
                      <div
                        style={{
                          display: 'inline-flex',
                          gap: tokens.space[1],
                          justifyContent: 'flex-end',
                          width: '100%',
                        }}
                      >
                        {readable ? (
                          <Tooltip title={t('assistantWorkbench.files.download')}>
                            <Button
                              type="text"
                              icon={<DownloadOutlined />}
                              data-action="files-download"
                              aria-label={`${t('assistantWorkbench.files.download')} ${f.name}`}
                              loading={actions.busy === f.path}
                              onClick={() => void actions.download(f)}
                            />
                          </Tooltip>
                        ) : (
                          // 占位保持各行对齐（B11）
                          <span aria-hidden="true" style={{ width: tokens.control.height, flex: 'none' }} />
                        )}
                        <Dropdown
                          trigger={['click']}
                          disabled={menu.length === 0}
                          menu={{
                            items: menu,
                            onClick: ({ key }) => {
                              if (key === 'preview' || key === 'versions') actions.open(f)
                              else if (key === 'save') actions.saveToRecord(f)
                              else if (key === 'rename') organize.openRename(f)
                              else if (key === 'move') organize.openMove(f)
                              else if (key === 'delete') setConfirmDelete(f)
                            },
                          }}
                        >
                          <Button
                            type="text"
                            icon={<MoreOutlined />}
                            data-action="files-more"
                            aria-label={`${t('filePreview.more')} ${f.name}`}
                            style={menu.length === 0 ? { visibility: 'hidden' } : undefined}
                          />
                        </Dropdown>
                      </div>
                    )
                  },
                },
              ]}
            />
          )}
        </Space>
      </Card>
      <Modal
        open={confirmDelete !== undefined}
        title={t('assistantWorkbench.filesPage.deleteConfirm', { name: confirmDelete?.name ?? '' })}
        okText={t('assistantWorkbench.filesPage.delete')}
        okButtonProps={{ danger: true, ...({ 'data-action': 'files-delete-confirm' } as object) }}
        onOk={() => {
          const f = confirmDelete
          setConfirmDelete(undefined)
          if (f) void remove(f)
        }}
        onCancel={() => setConfirmDelete(undefined)}
        destroyOnHidden
      >
        {t('assistantWorkbench.filesPage.deleteConfirmDesc')}
      </Modal>
      <WorkspaceBrowser open={browse} onClose={() => setBrowse(false)} onOpenFile={(f) => actions.open(f)} />
      {actions.modal}
      {organize.modal}
    </div>
  )
}
