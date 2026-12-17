import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { ExportDownloadView } from './ExportDownload.tsx'

describe('导出结果的下载按钮（缺口 5，ADR-122）', () => {
  it('完整导出包与只含定义的文件分别给出下载按钮，显示文件大小', async () => {
    const html = await renderHtml(
      <ExportDownloadView
        downloads={{
          file: { app: 'crm', fileId: 'f1', bytes: 2048 },
          definition: { name: 'crm-v3.zeokeel.json', text: '{}' },
        }}
        onFile={() => {}}
        onDefinition={() => {}}
      />,
    )
    expect(html).toContain('下载导出包')
    expect(html).toContain('2.0 KB')
    expect(html).toContain('只下载应用定义')
    expect(html).toContain('data-action="download-export"')
  })

  it('英文', async () => {
    const html = await renderHtml(
      <ExportDownloadView
        downloads={{ definition: { name: 'a.json', text: '{}' } }}
        onFile={() => {}}
        onDefinition={() => {}}
      />,
      'en-US',
    )
    expect(html).toContain('Download app definition')
    expect(html).not.toContain('data-action="download-export"')
  })
})
