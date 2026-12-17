import { describe, expect, it } from 'vitest'
import {
  compileTone,
  defaultPage,
  fileSizeText,
  grantKey,
  kbHumanText,
  mergeGrant,
  sourceTone,
  tidyKbContent,
} from './kbLogic.ts'

describe('知识库界面逻辑（ADR-355～358）', () => {
  it('整理状态与资料状态的色调', () => {
    expect(compileTone('running')).toBe('processing')
    expect(compileTone('queued')).toBe('processing')
    expect(compileTone('failed')).toBe('error')
    expect(compileTone('done')).toBe('success')
    expect(compileTone('')).toBe('neutral')
    expect(sourceTone('pending')).toBe('warning')
    expect(sourceTone('compiled')).toBe('success')
    expect(sourceTone('failed')).toBe('error')
  })

  it('默认打开总览页，没有总览时打开第一页，没有页面时为空', () => {
    expect(
      defaultPage([
        { path: 'a', title: 'A' },
        { path: 'index', title: '总览' },
      ]),
    ).toBe('index')
    expect(
      defaultPage([
        { path: 'b/c', title: 'C' },
        { path: 'a', title: 'A' },
      ]),
    ).toBe('a')
    expect(defaultPage([])).toBeUndefined()
  })

  it('授权去重：全员授权只保留一条，同一对象不重复', () => {
    const list = mergeGrant([{ type: 'user', id: 'u1', name: '张三' }], { type: 'user', id: 'u1' })
    expect(list).toHaveLength(1)
    expect(mergeGrant(list, { type: 'all' }).map(grantKey)).toEqual(['user:u1', 'all'])
    expect(mergeGrant([{ type: 'all' }], { type: 'all' })).toHaveLength(1)
  })

  it('文件大小', () => {
    expect(fileSizeText(512)).toBe('512 B')
    expect(fileSizeText(2048)).toBe('2 KB')
    expect(fileSizeText(3.5 * 1024 * 1024)).toBe('3.5 MB')
  })
})

describe('知识库正文整理（U11，ADR-370）', () => {
  it('正文开头的 H1 与页面标题相同就去掉（标题已在页头显示）', () => {
    expect(tidyKbContent('# 财务制度知识库 · 总览\n\n正文', '财务制度知识库 · 总览')).toBe('正文')
    expect(tidyKbContent('\n#  财务制度知识库  ·  总览 \n正文', '财务制度知识库 · 总览')).toBe('正文')
    // 不同的标题、二级标题保留
    expect(tidyKbContent('# 别的标题\n正文', '总览')).toBe('# 别的标题\n正文')
    expect(tidyKbContent('## 总览\n正文', '总览')).toBe('## 总览\n正文')
    // 只去掉开头那一个
    expect(tidyKbContent('正文\n# 总览', '总览')).toBe('正文\n# 总览')
  })

  it('"交通标准：[[差旅/交通标准]]" 这类链接文字与前缀重复时只保留链接', () => {
    expect(tidyKbContent('- 交通标准：[[差旅/交通标准]]', 'x')).toBe('- [[差旅/交通标准]]')
    expect(tidyKbContent('- 伙食补助: [[差旅/伙食补助|伙食补助]]', 'x')).toBe('- [[差旅/伙食补助|伙食补助]]')
    expect(tidyKbContent('* 交通标准：[[差旅/交通标准（高铁与飞机舱位）]]', 'x')).toBe(
      '* [[差旅/交通标准（高铁与飞机舱位）]]',
    )
    // 前缀是说明文字、不是重复：保留
    expect(tidyKbContent('- 制度总览：[[差旅/差旅费用报销制度总览]]', 'x')).toBe(
      '- 制度总览：[[差旅/差旅费用报销制度总览]]',
    )
    expect(tidyKbContent('- [[差旅/出差审批]]：出差前 OA 申请', 'x')).toBe('- [[差旅/出差审批]]：出差前 OA 申请')
    // 代码块里的内容不改
    expect(tidyKbContent('```\n- 交通标准：[[差旅/交通标准]]\n```', 'x')).toBe(
      '```\n- 交通标准：[[差旅/交通标准]]\n```',
    )
  })

  it('整理摘要与过程里的内部路径换成业务说法', () => {
    expect(kbHumanText('另外新建了总览页 index。')).toBe('另外新建了总览页。')
    expect(kbHumanText('更新总览页（index）')).toBe('更新总览页')
    expect(kbHumanText('合并到 index')).toBe('合并到 总览页')
    expect(kbHumanText('阅读页面「index」')).toBe('阅读页面「总览页」')
    expect(kbHumanText('indexed 的数据')).toBe('indexed 的数据')
  })
})
