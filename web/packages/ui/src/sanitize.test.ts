import { describe, expect, it } from 'vitest'
import { sanitizeHtml } from './sanitize.ts'

describe('sanitizeHtml（富文本编辑器载入内容前的白名单清洗；服务端仍做权威清洗，第 5.5.4 节）', () => {
  it('保留允许的标签与文本', () => {
    expect(sanitizeHtml('<p>你好<b>粗</b><i>斜</i><u>下</u></p><ul><li>一</li></ul>')).toBe(
      '<p>你好<b>粗</b><i>斜</i><u>下</u></p><ul><li>一</li></ul>',
    )
  })

  it('去掉 script / style 及其内容', () => {
    expect(sanitizeHtml('<p>a</p><script>alert(1)</script><style>p{}</style>')).toBe('<p>a</p>')
  })

  it('去掉不允许的标签但保留其文本', () => {
    expect(sanitizeHtml('<div><span>x</span><img src=x onerror=alert(1)></div>')).toBe('x')
  })

  it('去掉全部属性，链接只保留 http(s) / mailto 的 href', () => {
    expect(sanitizeHtml('<p onclick="x()" style="color:red">a</p>')).toBe('<p>a</p>')
    expect(sanitizeHtml('<a href="https://e.com/?a=1&amp;b=2" onclick="x">l</a>')).toBe(
      '<a href="https://e.com/?a=1&amp;b=2" rel="noopener noreferrer" target="_blank">l</a>',
    )
    expect(sanitizeHtml('<a href="javascript:alert(1)">l</a>')).toBe('<a>l</a>')
    expect(sanitizeHtml("<a href=' JaVaScRiPt:alert(1)'>l</a>")).toBe('<a>l</a>')
  })

  it('转义游离的尖括号与引号', () => {
    expect(sanitizeHtml('1 < 2 & 3 > 2')).toBe('1 &lt; 2 &amp; 3 &gt; 2')
  })

  it('自闭合 br 规范化；未闭合的标签补齐', () => {
    expect(sanitizeHtml('a<br/>b<br>c')).toBe('a<br>b<br>c')
    expect(sanitizeHtml('<p><b>x')).toBe('<p><b>x</b></p>')
  })

  it('注释被移除', () => {
    expect(sanitizeHtml('a<!-- <script>x</script> -->b')).toBe('ab')
  })
})
