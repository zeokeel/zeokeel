import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { CommentThreads } from './Comments.tsx'
import { HistoryView } from './HistorySection.tsx'
import { SearchResults } from './SearchPage.tsx'
import { ShareList } from './ShareDialog.tsx'

const name = (id: string) => (id === 'u1' ? '张三' : id)

describe('记录页视图', () => {
  it('评论：正文纯文本、@ 提及高亮、已删除的显示占位、回复缩进', async () => {
    const html = await renderHtml(
      <CommentThreads
        threads={[
          {
            comment: {
              id: 'c1',
              author_id: 'u2',
              body: '<script>x</script> @张三',
              mentions: ['u1'],
              created_at: 't1',
            },
            replies: [{ id: 'c2', parent_id: 'c1', author_id: 'u1', body: '好', created_at: 't2', deleted: true }],
          },
        ]}
        name={name}
        canDelete={() => true}
        onReply={() => {}}
        onDelete={() => {}}
      />,
    )
    expect(html).toContain('&lt;script&gt;')
    expect(html).toMatch(/ant-typography-success[^>]*>@张三/)
    expect(html).toContain('评论已删除')
    expect(html).toContain('padding-left:32px')
  })

  it('历史：字段显示名、操作名、操作人；新建汇总为一行', async () => {
    const html = await renderHtml(
      <HistoryView
        items={[
          { id: 'h', at: '2026-12-01T00:00:00Z', actor_id: 'u1', action: 'update', changes: { amount: [null, 5] } },
          { id: 'h0', at: '2026-11-30T00:00:00Z', actor_id: 'u1', action: 'create', changes: { amount: [null, 1] } },
        ]}
        schema={{ type: 'object', properties: { amount: { type: 'integer', title: '数量' } } }}
        actorName={name}
      />,
      'en-US',
    )
    expect(html).toContain('数量')
    expect(html).toContain('Updated')
    expect(html).toContain('Created the record')
    expect(html).toContain('张三')
  })

  it('共享：类型、级别、有效期', async () => {
    const html = await renderHtml(
      <ShareList
        items={[{ subject_type: 'group', subject_id: 'g1', level: 'edit', shared_by: 'u1', created_at: 't' }]}
        name={() => '财务组'}
        onUnshare={() => {}}
      />,
    )
    expect(html).toContain('财务组')
    expect(html).toContain('可编辑')
    expect(html).toContain('长期')
  })

  it('检索：链接到记录详情，命中词标记，摘要不解释 HTML', async () => {
    const html = await renderHtml(
      <SearchResults
        app="a1"
        results={[{ object: 'o1', id: 'r1', title: '标题', snippet: '<i>x</i>【合同】', score: 1 }]}
        objectTitle={() => '对象'}
      />,
    )
    expect(html).toContain('/a/a1/objects/o1/r1')
    expect(html).toContain('<mark>合同</mark>')
    expect(html).toContain('&lt;i&gt;')
  })
})
