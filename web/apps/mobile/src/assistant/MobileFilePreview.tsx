import { keepPreviousData, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  canExportDocx,
  exportAssistantFile,
  type FileVersion,
  listAssistantFileVersions,
  previewAssistantFile,
  requestAssistantDownload,
  restoreAssistantFileVersion,
  startBrowserDownload,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { errorText, FilePreviewBody, tokens, useDateTimeFormat } from '@zeokeel/ui'
import { Button, Dialog, List, NoticeBar, Popup, Toast } from 'antd-mobile'
import { useState } from 'react'
import { useSearchParams } from 'react-router'
import { idem } from '../client.ts'
import { ErrorView, Loading, Page } from '../layout/Page.tsx'

/** 手机端预览页地址（basename /m 之内）。 */
export function filePreviewHref(path: string): string {
  return `/assistant/files/view?path=${encodeURIComponent(path)}`
}

/** /m/assistant/files/view?path=…：手机上的文件预览全屏页（第 21.11.6 节，ADR-347）。 */
export function MobileFilePreviewPage() {
  const [sp] = useSearchParams()
  const path = sp.get('path') ?? ''
  return <MobileFilePreviewView path={path} />
}

export function MobileFilePreviewView({ path }: { path: string }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const fmt = useDateTimeFormat()
  const [version, setVersion] = useState<FileVersion | undefined>()
  const [sheet, setSheet] = useState<string | undefined>()
  const [offset, setOffset] = useState(0)
  const [showVersions, setShowVersions] = useState(false)
  const name = path.split('/').at(-1) ?? path
  const q = useQuery({
    queryKey: ['platform.assistant.file.preview', path, version?.id ?? '', sheet ?? '', offset],
    enabled: path !== '',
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
    queryKey: ['platform.assistant.file.versions', path],
    enabled: path !== '',
    queryFn: ({ signal }) => listAssistantFileVersions(client, path, { signal }),
    retry: false,
  })
  const deleted = versions.data?.exists === false
  const download = async () => {
    try {
      const d = await requestAssistantDownload(client, { path })
      startBrowserDownload(d.url, d.name)
    } catch (e) {
      Toast.show({ icon: 'fail', content: `${t('assistantFiles.downloadFailed')}：${errorText(t, e)}` })
    }
  }
  const exportWord = async () => {
    try {
      const out = await exportAssistantFile(client, path, idem())
      Toast.show({ icon: 'success', content: t('filePreview.exported', { name: out.name }) })
      void qc.invalidateQueries({ queryKey: ['platform.assistant.file.list'] })
      const d = await requestAssistantDownload(client, { path: out.path })
      startBrowserDownload(d.url, d.name)
    } catch (e) {
      Toast.show({ icon: 'fail', content: `${t('filePreview.exportFailed')}：${errorText(t, e)}` })
    }
  }
  const restore = async (v: FileVersion) => {
    const ok = await Dialog.confirm({
      title: t('filePreview.restoreConfirm', { time: fmt.dateTime(v.createdAt) }),
      content: t('filePreview.restoreConfirmDesc'),
    })
    if (!ok) return
    try {
      await restoreAssistantFileVersion(client, path, v.id, idem())
      Toast.show({ icon: 'success', content: t('filePreview.restored') })
      setVersion(undefined)
      void qc.invalidateQueries({ queryKey: ['platform.assistant.file.preview', path] })
      void qc.invalidateQueries({ queryKey: ['platform.assistant.file.versions', path] })
      void qc.invalidateQueries({ queryKey: ['platform.assistant.file.list'] })
    } catch (e) {
      Toast.show({ icon: 'fail', content: `${t('filePreview.restoreFailed')}：${errorText(t, e)}` })
    }
  }
  const items = versions.data?.items ?? []
  const p = q.data
  return (
    <Page title={<span data-zk="m-preview-title">{name}</span>}>
      <div data-zk="m-file-preview" style={{ display: 'flex', flexDirection: 'column', minHeight: '100%' }}>
        <div className="m-pad" style={{ display: 'flex', gap: tokens.space[2], flexWrap: 'wrap', paddingBottom: 0 }}>
          {!deleted && (
            <Button size="small" data-action="m-preview-download" onClick={() => void download()}>
              {t('filePreview.download')}
            </Button>
          )}
          {items.length > 0 && (
            <Button size="small" data-action="m-preview-versions" onClick={() => setShowVersions(true)}>
              {t('filePreview.versions')}（{items.length}）
            </Button>
          )}
          {canExportDocx(name) && !deleted && p?.kind === 'markdown' && (
            <Button size="small" data-action="m-preview-export" onClick={() => void exportWord()}>
              {t('filePreview.exportWord')}
            </Button>
          )}
        </div>
        {version && (
          <NoticeBar
            color="info"
            wrap
            data-zk="m-preview-version"
            content={t('filePreview.viewingVersion', { time: fmt.dateTime(version.createdAt) })}
            extra={
              <span style={{ display: 'inline-flex', gap: tokens.space[2] }}>
                <Button
                  size="mini"
                  color="primary"
                  data-action="m-preview-restore"
                  onClick={() => void restore(version)}
                >
                  {t('filePreview.restore')}
                </Button>
                {!deleted && (
                  <Button size="mini" onClick={() => setVersion(undefined)}>
                    {t('filePreview.backToCurrent')}
                  </Button>
                )}
              </span>
            }
          />
        )}
        {deleted && !version && <NoticeBar color="alert" wrap content={t('filePreview.fileDeletedHint')} />}
        <div className="m-pad" style={{ flex: 1, minHeight: 0, overflow: 'auto' }}>
          {q.isPending && path !== '' ? (
            <Loading />
          ) : q.isError ? (
            <ErrorView error={q.error} onRetry={() => void q.refetch()} />
          ) : p ? (
            <FilePreviewBody
              preview={p}
              busy={q.isFetching}
              onSheet={(s) => {
                setSheet(s)
                setOffset(0)
              }}
              onOffset={setOffset}
              fallbackAction={
                !deleted && (
                  <Button color="primary" onClick={() => void download()}>
                    {t('filePreview.download')}
                  </Button>
                )
              }
            />
          ) : null}
        </div>
      </div>
      <Popup
        visible={showVersions}
        onMaskClick={() => setShowVersions(false)}
        onClose={() => setShowVersions(false)}
        bodyStyle={{ maxHeight: '70vh', overflowY: 'auto', borderTopLeftRadius: 12, borderTopRightRadius: 12 }}
      >
        <List header={t('filePreview.versionsTitle')} data-zk="m-file-versions">
          {items.map((v) => (
            <List.Item
              key={v.id}
              arrow
              data-zk="m-file-version"
              description={t(`filePreview.versionSource_${v.source}`, { defaultValue: t('filePreview.versions') })}
              extra={v.current ? t('filePreview.versionCurrent') : undefined}
              onClick={() => {
                setVersion(v.current ? undefined : v)
                setSheet(undefined)
                setOffset(0)
                setShowVersions(false)
              }}
            >
              {fmt.dateTime(v.createdAt)}
            </List.Item>
          ))}
        </List>
      </Popup>
    </Page>
  )
}
