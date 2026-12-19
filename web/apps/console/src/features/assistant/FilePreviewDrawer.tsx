import {
  DiffOutlined,
  DownloadOutlined,
  FileWordOutlined,
  HistoryOutlined,
  MoreOutlined,
  PrinterOutlined,
} from '@ant-design/icons'
import { keepPreviousData, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  canExportDocx,
  diffAssistantFile,
  exportAssistantFile,
  exportedDownload,
  type FileChange,
  type FilePreview,
  type FileVersion,
  fileVersionSourceKey,
  listAssistantFileVersions,
  previewAssistantFile,
  requestAssistantDownload,
  restoreAssistantFileVersion,
  startBrowserDownload,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import {
  ConfirmButton,
  cssVar,
  EmptyState,
  ErrorState,
  errorText,
  FilePreviewBody,
  hairline,
  printPreview,
  px,
  StatusTag,
  tokens,
  UnifiedDiffView,
  useMediaQuery,
} from '@zeokeel/ui'
import { Alert, App, Badge, Button, Drawer, Dropdown, List, Skeleton, Space } from 'antd'
import { type ReactNode, useEffect, useState } from 'react'
import { useDateTime } from '../../shared/datetime.ts'
import { idem } from '../../shared/useAction.ts'
import { FILES_KEY } from './useAssistantThread.ts'
import { formatBytes } from './workbench.ts'

/** 预览侧栏要打开的文件（对话文件卡、右侧面板、工作区目录树、我的文件）。 */
export interface PreviewTarget {
  path: string
  name: string
  /** 本对话中的改动标记与写文件步骤的差异（ADR-348）。 */
  change?: FileChange | undefined
  diffs?: string[] | undefined
}

export const PREVIEW_KEY = ['platform.assistant.file.preview'] as const
export const VERSIONS_KEY = ['platform.assistant.file.versions'] as const

type Panel = 'preview' | 'versions' | 'changes'

export function ChangeTag({ change }: { change: FileChange | undefined }) {
  const { t } = useTranslation()
  if (!change) return null
  const label =
    change === 'created'
      ? t('filePreview.changeCreated')
      : change === 'modified'
        ? t('filePreview.changeModified')
        : t('filePreview.changeChanged')
  return (
    <StatusTag data-zk="file-change-tag" data-change={change} tone={change === 'created' ? 'success' : 'processing'}>
      {label}
    </StatusTag>
  )
}

/**
 * 文件预览侧栏（第 21.11.6～21.11.8 节，ADR-347～350）：桌面为右侧抽屉，窄屏占满宽度。
 * 顶部：文件名、大小与修改时间、改动标记；操作：下载、历史版本、导出 Word（Markdown）、打印 / 存为 PDF、查看改动、保存到记录。
 */
export function FilePreviewDrawer({
  target,
  onClose,
  onSaveTo,
}: {
  target: PreviewTarget | undefined
  onClose: () => void
  onSaveTo?: ((t: PreviewTarget) => void) | undefined
}) {
  const { t } = useTranslation()
  const narrow = !useMediaQuery(`(min-width: ${px(tokens.breakpoint.narrow)})`)
  return (
    <Drawer
      open={target !== undefined}
      onClose={onClose}
      placement="right"
      size={
        narrow ? '100%' : Math.min(880, Math.round((typeof window === 'undefined' ? 1222 : window.innerWidth) * 0.72))
      }
      destroyOnHidden
      closable={{ 'aria-label': t('filePreview.close') }}
      title={null}
      styles={{
        // 关闭按钮叠在标题行右侧（标题行已留出位置），不单独占一行
        header: {
          position: 'absolute',
          top: 0,
          insetInlineEnd: 0,
          zIndex: 1,
          padding: tokens.space[3],
          borderBottom: 0,
          background: 'transparent',
        },
        body: { padding: 0, display: 'flex', flexDirection: 'column', minHeight: 0 },
      }}
      data-zk="file-preview-drawer"
    >
      {target && <PreviewPane key={target.path} target={target} onSaveTo={onSaveTo} />}
    </Drawer>
  )
}

function PreviewPane({
  target,
  onSaveTo,
}: {
  target: PreviewTarget
  onSaveTo?: ((t: PreviewTarget) => void) | undefined
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const dt = useDateTime()
  const { message } = App.useApp()
  const [panel, setPanel] = useState<Panel>('preview')
  const [version, setVersion] = useState<FileVersion | undefined>()
  const [sheet, setSheet] = useState<string | undefined>()
  const [offset, setOffset] = useState(0)
  const [busy, setBusy] = useState<'download' | 'export' | 'restore' | undefined>()
  const path = target.path

  const q = useQuery({
    queryKey: [...PREVIEW_KEY, path, version?.id ?? '', sheet ?? '', offset],
    queryFn: ({ signal }) =>
      previewAssistantFile(
        client,
        {
          path,
          ...(version ? { versionId: version.id } : {}),
          ...(sheet ? { sheet } : {}),
          ...(offset ? { offset } : {}),
        },
        { signal },
      ),
    placeholderData: keepPreviousData,
    retry: false,
  })
  const versions = useQuery({
    queryKey: [...VERSIONS_KEY, path],
    queryFn: ({ signal }) => listAssistantFileVersions(client, path, { signal }),
    retry: false,
  })
  const hasDiffs = (target.diffs?.length ?? 0) > 0
  const diff = useQuery({
    queryKey: ['platform.assistant.file.diff', path],
    enabled: panel === 'changes' && !hasDiffs,
    queryFn: ({ signal }) => diffAssistantFile(client, path, undefined, { signal }),
    retry: false,
  })
  // 换表时回到第一页
  // biome-ignore lint/correctness/useExhaustiveDependencies: 换表时回到第一页
  useEffect(() => setOffset(0), [sheet])

  const preview: FilePreview | undefined = q.data
  const deleted = versions.data?.exists === false
  const versionCount = versions.data?.items.length ?? 0
  const name = target.name

  const download = async () => {
    setBusy('download')
    try {
      const d = await requestAssistantDownload(client, { path })
      startBrowserDownload(d.url, d.name)
    } catch (e) {
      void message.error(`${t('assistantWorkbench.files.failed')}：${errorText(t, e)}`)
    } finally {
      setBusy(undefined)
    }
  }
  const exportWord = async () => {
    setBusy('export')
    try {
      const out = await exportAssistantFile(client, path, idem())
      void message.success(t('filePreview.exported', { name: out.name }))
      void qc.invalidateQueries({ queryKey: FILES_KEY })
      void qc.invalidateQueries({ queryKey: [...PREVIEW_KEY, out.path] })
      void qc.invalidateQueries({ queryKey: [...VERSIONS_KEY, out.path] })
      // 导出结果直接带下载地址（B11）：不再另调下载接口，一次点击只记一条审计
      const d = exportedDownload(out) ?? (await requestAssistantDownload(client, { path: out.path }))
      startBrowserDownload(d.url, d.name)
    } catch (e) {
      void message.error(`${t('filePreview.exportFailed')}：${errorText(t, e)}`)
    } finally {
      setBusy(undefined)
    }
  }
  const restore = async (v: FileVersion) => {
    setBusy('restore')
    try {
      await restoreAssistantFileVersion(client, path, v.id, idem())
      void message.success(t('filePreview.restored'))
      setVersion(undefined)
      setPanel('preview')
      void qc.invalidateQueries({ queryKey: FILES_KEY })
      void qc.invalidateQueries({ queryKey: [...PREVIEW_KEY, path] })
      void qc.invalidateQueries({ queryKey: [...VERSIONS_KEY, path] })
      void qc.invalidateQueries({ queryKey: ['platform.assistant.file.diff', path] })
    } catch (e) {
      void message.error(`${t('filePreview.restoreFailed')}：${errorText(t, e)}`)
    } finally {
      setBusy(undefined)
    }
  }
  const printable =
    panel === 'preview' && !!preview && ['html', 'markdown', 'text', 'table', 'slides'].includes(preview.kind)
  const canChanges = hasDiffs || target.change === 'modified' || target.change === 'changed' || versionCount > 1

  const moreItems = [
    ...(canChanges ? [{ key: 'changes', icon: <DiffOutlined />, label: t('filePreview.viewChanges') }] : []),
    ...(printable ? [{ key: 'print', icon: <PrinterOutlined />, label: t('filePreview.print') }] : []),
    ...(onSaveTo && !deleted ? [{ key: 'save', label: t('filePreview.saveTo') }] : []),
  ]

  const header = (
    <div
      style={{
        display: 'flex',
        alignItems: 'flex-start',
        gap: tokens.space[3],
        padding: `${tokens.space[3]}px ${tokens.space[5]}px`,
        paddingInlineEnd: tokens.space[8] + tokens.space[4],
        borderBottom: hairline(cssVar('color.split')),
        flexWrap: 'wrap',
      }}
    >
      <div style={{ flex: 1, flexBasis: 240, minWidth: 0 }}>
        <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2], minWidth: 0 }}>
          <h2
            data-zk="file-preview-title"
            title={path}
            style={{
              margin: 0,
              fontSize: tokens.font.size.lg,
              fontWeight: tokens.font.weight.semibold,
              overflow: 'hidden',
              textOverflow: 'ellipsis',
              whiteSpace: 'nowrap',
            }}
          >
            {name}
          </h2>
          <ChangeTag change={target.change} />
        </div>
        <div style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textTertiary'), marginTop: tokens.space[1] }}>
          {preview && !version
            ? t('filePreview.meta', { size: formatBytes(preview.bytes), time: dt(preview.modifiedAt) })
            : path}
        </div>
      </div>
      <Space size={tokens.space[1]} wrap>
        {!deleted && (
          <Button
            icon={<DownloadOutlined />}
            data-action="file-preview-download"
            loading={busy === 'download'}
            onClick={() => void download()}
          >
            {t('filePreview.download')}
          </Button>
        )}
        {versionCount > 0 && (
          <Badge count={versionCount} size="small" color={cssVar('color.textTertiary')} offset={[-4, 4]}>
            <Button
              icon={<HistoryOutlined />}
              data-action="file-preview-versions"
              type={panel === 'versions' ? 'primary' : 'default'}
              ghost={panel === 'versions'}
              onClick={() => setPanel(panel === 'versions' ? 'preview' : 'versions')}
            >
              {t('filePreview.versions')}
            </Button>
          </Badge>
        )}
        {canExportDocx(name) && !deleted && (
          <Button
            icon={<FileWordOutlined />}
            data-action="file-preview-export"
            loading={busy === 'export'}
            onClick={() => void exportWord()}
          >
            {t('filePreview.exportWord')}
          </Button>
        )}
        {moreItems.length > 0 && (
          <Dropdown
            trigger={['click']}
            menu={{
              items: moreItems,
              onClick: ({ key }) => {
                if (key === 'changes') setPanel('changes')
                else if (key === 'print') {
                  void message.info(t('filePreview.printHint'))
                  printPreview()
                } else if (key === 'save') onSaveTo?.(target)
              },
            }}
          >
            <Button icon={<MoreOutlined />} aria-label={t('filePreview.more')} data-action="file-preview-more" />
          </Dropdown>
        )}
      </Space>
    </div>
  )

  let body: ReactNode
  if (panel === 'versions') {
    body = (
      <VersionList
        loading={versions.isPending}
        error={versions.isError ? versions.error : undefined}
        items={versions.data?.items ?? []}
        selected={version?.id}
        onRetry={() => void versions.refetch()}
        onPick={(v) => {
          setVersion(v.current ? undefined : v)
          setSheet(undefined)
          setPanel('preview')
        }}
      />
    )
  } else if (panel === 'changes') {
    body = (
      <div style={{ padding: tokens.space[5] }} data-zk="file-preview-changes">
        <div style={{ marginBottom: tokens.space[3] }}>
          <Button size="small" onClick={() => setPanel('preview')} data-action="file-preview-back">
            {t('filePreview.preview')}
          </Button>
        </div>
        {hasDiffs ? (
          (target.diffs ?? []).map((d, i) => (
            // biome-ignore lint/suspicious/noArrayIndexKey: 差异按发生顺序
            <div key={i} style={{ marginBottom: tokens.space[4] }}>
              <UnifiedDiffView diff={d} />
            </div>
          ))
        ) : diff.isPending ? (
          <Skeleton active />
        ) : diff.isError ? (
          <ErrorState error={diff.error} onRetry={() => void diff.refetch()} />
        ) : diff.data?.diff ? (
          <>
            <p style={{ color: cssVar('color.textTertiary'), fontSize: tokens.font.size.base - 1 }}>
              {diff.data.from && t('filePreview.changesFrom', { time: dt(diff.data.from.createdAt) })}
              {' · '}
              {t('filePreview.changesStat', { added: diff.data.added, removed: diff.data.removed })}
            </p>
            <UnifiedDiffView diff={diff.data.diff} />
          </>
        ) : (
          <EmptyState size="inline" title={t('filePreview.changesEmpty')} />
        )}
      </div>
    )
  } else {
    body = (
      <div style={{ display: 'flex', flexDirection: 'column', flex: 1, minHeight: 0 }}>
        {version && (
          <Alert
            type="info"
            showIcon
            banner
            data-zk="file-preview-version-banner"
            title={t('filePreview.viewingVersion', { time: dt(version.createdAt) })}
            action={
              <Space>
                <ConfirmButton
                  size="small"
                  type="primary"
                  loading={busy === 'restore'}
                  data-action="file-preview-restore"
                  confirm={{
                    title: t('filePreview.restoreConfirm', { time: dt(version.createdAt) }),
                    description: t('filePreview.restoreConfirmDesc'),
                  }}
                  onConfirm={() => void restore(version)}
                >
                  {t('filePreview.restore')}
                </ConfirmButton>
                {!deleted && (
                  <Button size="small" onClick={() => setVersion(undefined)} data-action="file-preview-current">
                    {t('filePreview.backToCurrent')}
                  </Button>
                )}
              </Space>
            }
          />
        )}
        {deleted && !version && <Alert type="warning" showIcon banner title={t('filePreview.fileDeletedHint')} />}
        <div
          className="zk-print-area"
          data-zk="file-preview-content"
          style={{
            flex: 1,
            minHeight: 0,
            overflow: 'auto',
            padding: tokens.space[5],
            background: cssVar('color.bgLayout'),
          }}
        >
          {q.isPending ? (
            <div role="status" aria-label={t('filePreview.loading')}>
              <Skeleton active paragraph={{ rows: 8 }} />
            </div>
          ) : q.isError && !deleted ? (
            <ErrorState error={q.error} onRetry={() => void q.refetch()} />
          ) : q.isError && deleted ? (
            <EmptyState
              size="inline"
              title={t('filePreview.fileDeletedHint')}
              action={<Button onClick={() => setPanel('versions')}>{t('filePreview.versions')}</Button>}
            />
          ) : preview ? (
            <FilePreviewBody
              preview={preview}
              busy={q.isFetching}
              onSheet={(s) => setSheet(s)}
              onOffset={(o) => setOffset(o)}
              fallbackAction={
                !deleted && (
                  <Button type="primary" icon={<DownloadOutlined />} onClick={() => void download()}>
                    {t('filePreview.download')}
                  </Button>
                )
              }
            />
          ) : null}
        </div>
      </div>
    )
  }
  return (
    <div style={{ display: 'flex', flexDirection: 'column', height: '100%', minHeight: 0 }} data-path={path}>
      {header}
      {body}
    </div>
  )
}

function VersionList({
  loading,
  error,
  items,
  selected,
  onPick,
  onRetry,
}: {
  loading: boolean
  error: unknown
  items: FileVersion[]
  selected: string | undefined
  onPick: (v: FileVersion) => void
  onRetry: () => void
}) {
  const { t } = useTranslation()
  const dt = useDateTime()
  if (loading) return <Skeleton active style={{ padding: tokens.space[5] }} />
  if (error) return <ErrorState error={error} onRetry={onRetry} />
  if (items.length === 0)
    return (
      <div style={{ padding: tokens.space[5] }}>
        <EmptyState size="inline" title={t('filePreview.versionsEmpty')} />
      </div>
    )
  return (
    <div style={{ padding: `${tokens.space[3]}px ${tokens.space[5]}px`, overflow: 'auto' }} data-zk="file-versions">
      <List
        dataSource={items}
        renderItem={(v, i) => (
          <List.Item
            key={v.id}
            data-zk="file-version"
            data-version={v.id}
            style={{
              cursor: 'pointer',
              paddingInline: tokens.space[3],
              borderRadius: tokens.radius.control,
              background: v.id === selected ? cssVar('color.primaryBgSubtle') : undefined,
            }}
            onClick={() => onPick(v)}
            actions={[
              <Button key="view" type="link" size="small" data-action="file-version-view">
                {t('filePreview.preview')}
              </Button>,
            ]}
          >
            <List.Item.Meta
              title={
                <Space size={tokens.space[2]}>
                  <span>{dt(v.createdAt)}</span>
                  {v.current && <StatusTag tone="accent">{t('filePreview.versionCurrent')}</StatusTag>}
                </Space>
              }
              description={
                <span>
                  {t(fileVersionSourceKey(items, i), { defaultValue: t('filePreview.versions') })} ·{' '}
                  {formatBytes(v.bytes)}
                </span>
              }
            />
          </List.Item>
        )}
      />
    </div>
  )
}
