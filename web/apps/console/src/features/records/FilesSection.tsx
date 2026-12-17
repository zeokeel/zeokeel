import { useQueries } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import {
  type FieldMeta,
  type FileGetOutput,
  fileIdsOf,
  previewKind,
  previewUrl,
  submitDownload,
  useApiClient,
} from '@zeokeel/renderer'
import { formatFileSize } from '@zeokeel/ui'
import { Button, Image, List, Modal, Space, Typography } from 'antd'
import { useState } from 'react'
import { useAction } from '../../shared/useAction.ts'

/** 附件区（第 13.1.4、13.1.5 节）：file.get 取元数据与 60 秒下载令牌；下载用 POST 表单，图片与 PDF 可预览。 */
export function FilesSection({
  app,
  fields,
  record,
}: {
  app: string
  fields: FieldMeta[]
  record: Record<string, unknown>
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const { run } = useAction()
  const [preview, setPreview] = useState<{ name: string; kind: 'image' | 'pdf'; url: string } | null>(null)
  const files = fields.flatMap((f) => fileIdsOf(record[f.name]).map((id) => ({ field: f, id })))
  const metas = useQueries({
    queries: files.map((f) => ({
      queryKey: [app, 'file.get', f.id],
      staleTime: 50_000,
      queryFn: () => client.call<FileGetOutput>(`${app}.file.get`, { fileId: f.id }),
    })),
  })
  if (files.length === 0) return <Typography.Text type="secondary">{t('files.none')}</Typography.Text>
  // 令牌只有 60 秒：每次操作重新调用 file.get
  const fresh = (id: string) => client.call<FileGetOutput>(`${app}.file.get`, { fileId: id })
  return (
    <>
      <List
        size="small"
        dataSource={files.map((f, i) => ({ ...f, meta: metas[i]?.data }))}
        renderItem={({ field, id, meta }) => {
          const kind = meta ? previewKind(meta.mime) : undefined
          return (
            <List.Item
              key={`${field.name}/${id}`}
              actions={[
                ...(kind
                  ? [
                      <Button
                        key="p"
                        size="small"
                        onClick={() =>
                          void run(async () => {
                            const f = await fresh(id)
                            setPreview({ name: f.name, kind, url: previewUrl(f.downloadUrl, f.downloadToken) })
                          })
                        }
                      >
                        {t('files.preview')}
                      </Button>,
                    ]
                  : []),
                <Button key="d" size="small" onClick={() => void run(async () => submitDownload(await fresh(id)))}>
                  {t('files.download')}
                </Button>,
              ]}
            >
              <Space>
                <Typography.Text type="secondary">{field.title}</Typography.Text>
                <Typography.Text>{meta?.name ?? id}</Typography.Text>
                {meta && (
                  <Typography.Text type="secondary">{formatFileSize(meta.size, { style: 'fixed' })}</Typography.Text>
                )}
              </Space>
            </List.Item>
          )
        }}
      />
      <Modal
        open={preview !== null}
        title={preview ? t('files.previewTitle', { name: preview.name }) : ''}
        footer={null}
        width={900}
        onCancel={() => setPreview(null)}
        destroyOnHidden
      >
        {preview?.kind === 'image' && (
          <Image src={preview.url} alt={preview.name} preview={false} style={{ maxWidth: '100%' }} />
        )}
        {preview?.kind === 'pdf' && (
          <iframe title={preview.name} src={preview.url} style={{ width: '100%', height: '70vh', border: 0 }} />
        )}
      </Modal>
    </>
  )
}
