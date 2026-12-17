import { DownloadOutlined } from '@ant-design/icons'
import type { JobItem } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { type FileGetOutput, submitDownload, useApiClient } from '@zeokeel/renderer'
import { errorText, formatFileSize } from '@zeokeel/ui'
import { App, Button, Space, Typography } from 'antd'
import { useState } from 'react'
import { type ExportDownloads, exportDownloads, saveText } from './appBundle.ts'

/** 导出结果的下载按钮：完整导出包（应用中的文件）与只含定义的文本（缺口 5，ADR-122）。 */
export function ExportDownloadView({
  downloads,
  busy,
  onFile,
  onDefinition,
}: {
  downloads: ExportDownloads
  busy?: boolean
  onFile: () => void
  onDefinition: () => void
}) {
  const { t } = useTranslation()
  return (
    <Space orientation="vertical" size="small">
      {downloads.file && (
        <Space wrap>
          <Button
            type="primary"
            size="small"
            icon={<DownloadOutlined />}
            loading={busy}
            data-action="download-export"
            onClick={onFile}
          >
            {t('appBundle.download')}
          </Button>
          <Typography.Text type="secondary">
            {t('appBundle.downloadHint')} · {formatFileSize(downloads.file.bytes, { style: 'fixed' })}
          </Typography.Text>
        </Space>
      )}
      {downloads.definition && (
        <Button size="small" icon={<DownloadOutlined />} data-action="download-definition" onClick={onDefinition}>
          {t('appBundle.downloadDefinition')}
        </Button>
      )}
    </Space>
  )
}

/** 下载导出结果：文件经 <app>.file.get 取 60 秒下载令牌后以表单提交（第 13.1.4 节）；定义文本直接在浏览器保存。 */
export function useExportDownload() {
  const client = useApiClient()
  const { message } = App.useApp()
  const { t } = useTranslation()
  const [busy, setBusy] = useState(false)
  const file = async (d: ExportDownloads) => {
    if (!d.file) return
    setBusy(true)
    try {
      const f = await client.call<FileGetOutput>(`${d.file.app}.file.get`, { fileId: d.file.fileId })
      submitDownload(f)
    } catch (e) {
      void message.error(t('appBundle.downloadFailed', { reason: errorText(t, e) }))
    } finally {
      setBusy(false)
    }
  }
  const definition = (d: ExportDownloads) => {
    if (d.definition) saveText(d.definition.name, d.definition.text)
  }
  return { busy, file, definition }
}

/** 导出任务的下载区（任务详情与任务列表中使用）。 */
export function ExportDownload({ job }: { job: JobItem }) {
  const dl = useExportDownload()
  const d = exportDownloads(job.app ?? '', job.result)
  if (!d.file && !d.definition) return null
  return (
    <ExportDownloadView
      downloads={d}
      busy={dl.busy}
      onFile={() => void dl.file(d)}
      onDefinition={() => dl.definition(d)}
    />
  )
}
