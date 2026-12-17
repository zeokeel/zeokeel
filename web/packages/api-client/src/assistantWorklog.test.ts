import { describe, expect, it } from 'vitest'
import { worklogPlainText } from './assistantWorklog.ts'

// 工作日志显示（U7，ADR-367）：旧日志里的 Markdown 记号在显示时去掉
describe('worklogPlainText', () => {
  it('去掉标题、表格、粗体、代码与链接记号，保留文字与每行的时间', () => {
    const raw =
      '00:46 用 Markdown 回答：一个二级标题 → ## 水果对比 | 名称 | 颜色 | | --- | --- | | 苹果 | 红色 | ```python fruits = 1\n' +
      '05:07 统计质数 → 已生成：**`1到100质数统计报告.md`** **结论：** 见 [报告](/assistant/files?path=a.md)'
    const out = worklogPlainText(raw)
    for (const bad of ['##', '|', '**', '`', '---', '](']) expect(out).not.toContain(bad)
    expect(out).toContain('00:46 用 Markdown 回答：一个二级标题 → 水果对比 名称 颜色 苹果 红色 python fruits = 1')
    expect(out).toContain('05:07 统计质数 → 已生成：1到100质数统计报告.md 结论： 见 报告')
  })
  it('普通文字不变', () => {
    expect(worklogPlainText('09:00 查客户 → 一共 3 个（A、B、C）')).toBe('09:00 查客户 → 一共 3 个（A、B、C）')
  })
})
