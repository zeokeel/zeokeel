// 资料（第 22.2 节）：导入过的资料、处理状态（待整理 / 已整理 / 失败原因）、查看文字、下载原文件、删除。

import { CloudUploadOutlined, DeleteOutlined, DownloadOutlined, FileTextOutlined } from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { deleteKbSource, getKbSource, KB_LIST_KEY, type KbSource, kbKey, listKbSources } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, downloadBlob, EmptyState, ErrorState, errorText, StatusTag, tokens } from '@zeokeel/ui'
import { App, Button, Skeleton, Table } from 'antd'
import { useState } from 'react'
import { useDateTime } from '../../../shared/datetime.ts'
import { idem } from '../../../shared/useAction.ts'
import { KbSourceText } from './KbBrowse.tsx'
import { fileSizeText, sourceTone } from './kbLogic.ts'

export function KbSourcesTab({ kbId, onImport }: { kbId: string; onImport: () => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const fmt = useDateTime()
  const { message, modal } = App.useApp()
  const [viewing, setViewing] = useState<string>()
  const q = useQuery({
    queryKey: ['platform.kb.source.list', kbId],
    queryFn: ({ signal }) => listKbSources(client, kbId, { signal }),
    refetchInterval: (query) => ((query.state.data?.items ?? []).some((s) => s.status === 'pending') ? 5000 : false),
  })
  const del = (s: KbSource) =>
    modal.confirm({
      title: t('knowledgeBase.source.deleteConfirm', { title: s.title }),
      content: t('knowledgeBase.source.deleteHint'),
      okText: t('knowledgeBase.source.delete'),
      okButtonProps: { danger: true, 'data-action': 'kb-source-delete-ok' } as never,
      onOk: async () => {
        try {
          await deleteKbSource(client, s.id, idem())
          void message.success(t('knowledgeBase.source.deleted'))
          void qc.invalidateQueries({ queryKey: ['platform.kb.source.list', kbId] })
          void qc.invalidateQueries({ queryKey: kbKey(kbId) })
          void qc.invalidateQueries({ queryKey: KB_LIST_KEY })
        } catch (e) {
          void message.error(errorText(t, e))
        }
      },
    })
  const download = async (s: KbSource) => {
    try {
      const r = await getKbSource(client, s.id, true)
      const bin = atob(r.contentBase64 ?? '')
      const bytes = Uint8Array.from(bin, (c) => c.charCodeAt(0))
      downloadBlob(r.fileName || `${r.title}.txt`, new Blob([bytes], { type: r.mime || 'application/octet-stream' }))
    } catch (e) {
      void message.error(errorText(t, e))
    }
  }
  if (q.isPending) return <Skeleton active />
  if (q.isError) return <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  if (q.data.items.length === 0)
    return (
      <EmptyState
        illustration="inbox"
        title={t('knowledgeBase.source.empty')}
        description={t('knowledgeBase.source.emptyHint')}
        action={
          <Button type="primary" icon={<CloudUploadOutlined />} onClick={onImport}>
            {t('knowledgeBase.source.import')}
          </Button>
        }
      />
    )
  return (
    <>
      <Table<KbSource>
        data-zk="kb-sources"
        rowKey="id"
        size="middle"
        pagination={false}
        scroll={{ x: 640 }}
        dataSource={q.data.items}
        columns={[
          {
            title: t('knowledgeBase.source.colTitle'),
            key: 'title',
            render: (_, s) => (
              <div style={{ minWidth: 0 }}>
                <div style={{ fontWeight: tokens.font.weight.medium }}>{s.title}</div>
                <div style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textTertiary') }}>
                  {[
                    s.fileName,
                    s.bytes ? fileSizeText(s.bytes) : '',
                    s.chars ? t('knowledgeBase.source.chars', { count: s.chars }) : '',
                  ]
                    .filter(Boolean)
                    .join(' · ')}
                </div>
                {s.status === 'failed' && s.error && (
                  <div
                    data-zk="kb-source-error"
                    style={{ fontSize: tokens.font.size.xs, color: cssVar('color.error') }}
                  >
                    {s.error}
                  </div>
                )}
              </div>
            ),
          },
          {
            title: t('knowledgeBase.source.colStatus'),
            key: 'status',
            width: 110,
            render: (_, s) => (
              <StatusTag tone={sourceTone(s.status)} label={t(`knowledgeBase.source.status.${s.status}`)} />
            ),
          },
          {
            title: t('knowledgeBase.source.colImporter'),
            key: 'by',
            width: 110,
            render: (_, s) => s.importerName || '—',
          },
          { title: t('knowledgeBase.source.colTime'), key: 'at', width: 160, render: (_, s) => fmt(s.importedAt) },
          {
            key: 'ops',
            width: 120,
            render: (_, s) => (
              <div style={{ display: 'flex', gap: tokens.space[1] }}>
                {s.chars > 0 && (
                  <Button
                    size="small"
                    type="text"
                    icon={<FileTextOutlined />}
                    aria-label={t('knowledgeBase.source.view')}
                    title={t('knowledgeBase.source.view')}
                    onClick={() => setViewing(s.id)}
                  />
                )}
                {s.kind === 'file' && (
                  <Button
                    size="small"
                    type="text"
                    icon={<DownloadOutlined />}
                    aria-label={t('knowledgeBase.source.download')}
                    title={t('knowledgeBase.source.download')}
                    onClick={() => void download(s)}
                  />
                )}
                <Button
                  size="small"
                  type="text"
                  danger
                  icon={<DeleteOutlined />}
                  aria-label={t('knowledgeBase.source.delete')}
                  title={t('knowledgeBase.source.delete')}
                  data-action="kb-source-delete"
                  onClick={() => del(s)}
                />
              </div>
            ),
          },
        ]}
      />
      {viewing && <KbSourceText id={viewing} onClose={() => setViewing(undefined)} />}
    </>
  )
}
