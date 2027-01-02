import { createI18n, I18nextProvider } from '@zeokeel/i18n'
import type { ReactNode } from 'react'
import { renderToString } from 'react-dom/server'
import { beforeAll, describe, expect, it } from 'vitest'
import { ZkNavigationProvider } from '../components/nav.tsx'
import { Markdown } from './Markdown.tsx'

let i18n: Awaited<ReturnType<typeof createI18n>>
// 渲染耗时断言放进夜间性能门禁（ZEOKEEL_PERF=1），避免占用 PR 快速门禁和受并发 CPU 抖动影响。
const perfIt =
  (globalThis as { process?: { env?: Record<string, string | undefined> } }).process?.env?.ZEOKEEL_PERF === '1'
    ? it
    : it.skip
beforeAll(async () => {
  i18n = await createI18n('zh-CN')
})

function html(node: ReactNode): string {
  return renderToString(<I18nextProvider i18n={i18n}>{node}</I18nextProvider>)
}

function stripTags(h: string): string {
  let out = ''
  let i = 0
  while (i < h.length) {
    const lt = h.indexOf('<', i)
    if (lt < 0) {
      out += h.slice(i)
      break
    }
    out += h.slice(i, lt)
    const gt = h.indexOf('>', lt + 1)
    if (gt < 0) {
      out += h.slice(lt)
      break
    }
    i = gt + 1
  }
  return out
}

/** 去掉标签后的文字（近似 textContent）。 */
const textOf = (h: string) =>
  stripTags(h)
    .replaceAll('&lt;', '<')
    .replaceAll('&gt;', '>')
    .replaceAll('&quot;', '"')
    .replaceAll('&#x27;', "'")
    .replaceAll('&amp;', '&')

describe('Markdown（助理回答受限渲染，ADR-267）', () => {
  it('标题压低一级显示，段落保留软换行', () => {
    const h = html(<Markdown text={'# 本周概况\n### 细节\n第一行\n第二行'} />)
    expect(h).toContain('data-zk="markdown"')
    expect(h).toMatch(/<h2[^>]*>本周概况<\/h2>/)
    expect(h).toMatch(/<h4[^>]*>细节<\/h4>/)
    expect(h).toMatch(/<p[^>]*>第一行\n第二行<\/p>/)
  })

  it('粗体、斜体、删除线、行内代码', () => {
    const h = html(<Markdown text={'**粗** *斜* ~~删~~ `code`'} />)
    expect(h).toContain('<strong>粗</strong>')
    expect(h).toContain('<em>斜</em>')
    expect(h).toContain('<del>删</del>')
    expect(h).toMatch(/<code[^>]*>code<\/code>/)
  })

  it('围栏代码块：等宽、可横向滚动、带复制按钮；未闭合也渲染', () => {
    const h = html(<Markdown text={'```sql\nselect 1\n```'} />)
    expect(h).toContain('data-zk="md-code"')
    expect(h).toMatch(/<pre[^>]*overflow-x:auto[^>]*><code[^>]*>.*select.*1.*<\/code><\/pre>/)
    expect(h).toContain('data-action="md-code-copy"')
    expect(h).toContain('复制')
    expect(h).toContain('sql')
    const open = html(<Markdown text={'```\n**半截'} />)
    expect(open).toContain('data-zk="md-code"')
    expect(open).toContain('**半截')
  })

  it('列表：有序起始号、嵌套、只读任务列表', () => {
    const h = html(<Markdown text={'3. 三\n4. 四\n\n- 甲\n  - 甲一\n- [x] 已办\n- [ ] 待办'} />)
    expect(h).toMatch(/<ol[^>]*start="3"/)
    expect(h).toMatch(/<ul[^>]*>.*<ul/s)
    expect(h).toMatch(/<input[^>]*type="checkbox"[^>]*disabled=""[^>]*checked=""/)
    expect((h.match(/type="checkbox"/g) ?? []).length).toBe(2)
  })

  it('引用、分割线', () => {
    const h = html(<Markdown text={'> 提醒\n\n---'} />)
    expect(h).toMatch(/<blockquote[^>]*>.*提醒.*<\/blockquote>/s)
    expect(h).toContain('<hr')
  })

  it('链接：外链新窗口 noopener noreferrer；站内链接单页导航；mailto；其他协议只显示文字', () => {
    const h = html(
      <ZkNavigationProvider navigate={() => {}}>
        <Markdown
          text={
            '[文档](https://x.cn/d) [客户](/a/crm/objects/customer) [信](mailto:a@b.cn) [坏](javascript:alert(1)) https://y.cn/z'
          }
        />
      </ZkNavigationProvider>,
    )
    expect(h).toMatch(/<a[^>]*href="https:\/\/x.cn\/d"[^>]*target="_blank"[^>]*rel="noopener noreferrer"/)
    expect(h).toMatch(/<a[^>]*href="\/a\/crm\/objects\/customer"/)
    expect(h).toMatch(/<a[^>]*href="mailto:a@b.cn"/)
    expect(h).toMatch(/<a[^>]*href="https:\/\/y.cn\/z"/)
    expect(h).not.toContain('javascript:')
    expect(textOf(h)).toContain('坏')
  })

  it('外部图片只保留链接（CSP 不允许外链）；同源图片默认不加载，可按需显示', () => {
    const external = html(<Markdown text={'![架构图](https://x.cn/a.png)'} />)
    expect(external).not.toContain('<img')
    expect(external).not.toContain('data-action="md-image-toggle"')
    expect(external).toMatch(/<a[^>]*href="https:\/\/x.cn\/a.png"[^>]*>[^<]*架构图/)
    const local = html(<Markdown text={'![本地图表](/agent/files/mock-chart-token)'} />)
    expect(local).not.toContain('<img')
    expect(local).toContain('data-action="md-image-toggle"')
    expect(local).toContain('显示图片')
    const bad = html(<Markdown text={'![坏图](javascript:alert(1))'} />)
    expect(bad).not.toContain('data-action="md-image-toggle"')
  })

  it('表格：沿用 answer-table 选择器，窄屏横向滚动，单元格行内语法', () => {
    const h = html(<Markdown text={'| 区域 | 金额 |\n| :-- | --: |\n| **华东** | 1 |'} />)
    expect(h).toMatch(/data-zk="answer-table"[^>]*overflow-x:auto/)
    expect(h).toContain('<table')
    expect(h).toContain('<strong>华东</strong>')
    expect(h).toMatch(/<td[^>]*text-align:right[^>]*>1<\/td>/)
  })

  it('宽表格：单元格不折行，表格按内容宽度横向滚动，不被容器压成逐字换行', () => {
    const head =
      '| 区域 | 负责人 | 收入 | 同比 | 毛利率 | 回款周期 | 风险 | 备注 |\n| --- | --- | --- | --- | --- | --- | --- | --- |\n'
    const row = '| 华东大区 | 张销售 | 1,280.50 | +22.4% | 31.2% | 46 | 中 | 华东精密扩容，预计下月回款 |\n'
    const h = html(<Markdown text={`${head}${row}`} />)
    expect(h).toMatch(/<table[^>]*width:max-content/)
    expect(h).toMatch(/<table[^>]*min-width:100%/)
    expect(h).toMatch(/<td[^>]*white-space:nowrap/)
    expect(h).toContain('<th')
    expect(h).toContain('华东大区')
  })

  it('XSS：原始 HTML、事件属性、危险协议都按文字显示', () => {
    const src =
      '<script>alert(1)</script>\n\n<img src=x onerror=alert(1)>\n\n[x](javascript:alert(1)) <a href="javascript:1">y</a>'
    const h = html(<Markdown text={src} />)
    expect(h).not.toContain('<script')
    expect(h).not.toContain('<img')
    expect(h).not.toMatch(/<a[^>]*javascript/)
    expect(h).not.toMatch(/<[^>]*\sonerror=/)
    expect(textOf(h)).toContain('<script>alert(1)</script>')
    expect(textOf(h)).toContain('<img src=x onerror=alert(1)>')
  })

  it('tail 接在最后一段文字后面（流式光标）', () => {
    const h = html(<Markdown text={'第一段\n\n第二段'} tail={<span data-zk="caret" />} />)
    expect(h).toMatch(/第二段<span data-zk="caret"><\/span><\/p>/)
    const code = html(<Markdown text={'```\nx'} tail={<span data-zk="caret" />} />)
    expect(code).toContain('data-zk="caret"')
  })

  it('textContent 保留原文文字', () => {
    const h = html(<Markdown text={'已整理并发送给法务（共 12 份合同）。'} />)
    expect(textOf(h)).toBe('已整理并发送给法务（共 12 份合同）。')
  })

  perfIt('约 20KB 的长回答渲染（预热后）在 2500ms 内：防止退化（实测本机空闲约数十毫秒）', () => {
    const chunk =
      '## 小节\n\n一段**说明** https://x.cn/a `code`。\n\n- 一\n- [x] 二\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n```js\nconst a = 1\n```\n\n'
    const md = chunk.repeat(Math.ceil(20000 / chunk.length))
    html(<Markdown text={md} />) // 预热
    // CI 共享 runner 上 turbo 会并发跑多个包，单次采样可能被 CPU 调度抖动放大；
    // 连续跑 3 次取最好成绩，阈值仍远高于正常耗时（数十毫秒），量级退化会被拦住。
    const samples = Array.from({ length: 3 }, () => {
      const t0 = performance.now()
      html(<Markdown text={md} />)
      return performance.now() - t0
    })
    expect(Math.min(...samples)).toBeLessThan(2500)
  })
})
