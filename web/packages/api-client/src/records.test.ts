import { describe, expect, it } from 'vitest'
import type { CommentItem } from './admin.ts'
import { commentSegments, mentionsIn, threadComments } from './records.ts'

const c = (id: string, parent_id?: string): CommentItem => ({
  id,
  body: id,
  author_id: 'u1',
  created_at: '2026-12-10T10:00:00Z',
  ...(parent_id ? { parent_id } : {}),
})

describe('记录评论的纯逻辑', () => {
  it('mentionsIn：只保留正文中仍出现 @姓名 的已选用户，去重', () => {
    const picked = [
      { id: 'u1', name: '张三' },
      { id: 'u2', name: '李四' },
      { id: 'u1', name: '张三' },
    ]
    expect(mentionsIn('请 @张三 看一下', picked)).toEqual(['u1'])
    expect(mentionsIn('@张三 @李四', picked)).toEqual(['u1', 'u2'])
    expect(mentionsIn('张三', picked)).toEqual([])
  })

  it('commentSegments：按提及的姓名切分正文，长名字优先，其余按纯文本', () => {
    expect(commentSegments('hi @张三 <b>', ['张三'])).toEqual([
      { text: 'hi ' },
      { text: '@张三', mention: true },
      { text: ' <b>' },
    ])
    expect(commentSegments('@张三丰 和 @张三', ['张三', '张三丰'])).toEqual([
      { text: '@张三丰', mention: true },
      { text: ' 和 ' },
      { text: '@张三', mention: true },
    ])
    expect(commentSegments('无提及', [])).toEqual([{ text: '无提及' }])
  })

  it('threadComments：一层回复挂到父评论下，保持时间顺序；父评论不在时作为顶层', () => {
    const t = threadComments([c('1'), c('2', '1'), c('3'), c('4', '1'), c('5', 'missing')])
    expect(t.map((x) => [x.comment.id, x.replies.map((r) => r.id)])).toEqual([
      ['1', ['2', '4']],
      ['3', []],
      ['5', []],
    ])
  })
})
