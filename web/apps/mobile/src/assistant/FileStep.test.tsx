import type { assistantThread } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { MobileFileDetail, MobileFileStepTitle } from './FileStep.tsx'

type ChatEntry = assistantThread.ChatEntry
const tool = (over: Partial<ChatEntry>): ChatEntry => ({
  id: 'tool:t1:c1',
  kind: 'tool',
  taskId: 't1',
  callId: 'c1',
  ...over,
})

describe('手机端文件步骤（ADR-314）', () => {
  it('读取与修改显示业务化标题；修改可展开差异', async () => {
    expect(
      await renderHtml(
        <MobileFileStepTitle
          entry={tool({
            title: '读取 a',
            file: { op: 'read', name: '源码.yaml', startLine: 1, endLine: 2000, totalLines: 2368 },
          })}
        />,
      ),
    ).toContain('读取 源码.yaml（第 1–2000 行，共 2368 行）')
    const e = tool({
      file: { op: 'edit', name: '报告.md', added: 1, removed: 1, diff: '--- a/r.md\n+++ b/r.md\n-旧\n+新' },
    })
    expect(await renderHtml(<MobileFileStepTitle entry={e} />)).toContain('修改了 报告.md（+1 / −1 行）')
    const html = await renderHtml(<MobileFileDetail entry={e} />)
    expect(html).toContain('查看改动')
    expect(html).toContain('m-diff-add')
    expect(html).not.toContain('r.md')
  })

  it('非文件步骤：标题原样，无详情', async () => {
    expect(await renderHtml(<MobileFileStepTitle entry={tool({ title: '查询客户' })} />)).toContain('查询客户')
    expect(await renderHtml(<MobileFileDetail entry={tool({ title: '查询客户' })} />)).toBe('')
  })
})
