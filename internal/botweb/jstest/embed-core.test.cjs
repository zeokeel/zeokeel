// 网页嵌入聊天页的纯逻辑测试（node --test internal/botweb/jstest/）。
const test = require('node:test')
const assert = require('node:assert/strict')
const core = require('../assets/embed-core.js')

test('escapeHtml 转义 HTML 特殊字符', () => {
  assert.equal(core.escapeHtml(`<a href="x">&'</a>`), '&lt;a href=&quot;x&quot;&gt;&amp;&#39;&lt;/a&gt;')
})

test('renderMarkdown：段落、粗体、斜体、行内代码、换行', () => {
  assert.equal(core.renderMarkdown('你好 **世界** 和 *斜体* 与 `x<y`\n第二行'), '<p>你好 <strong>世界</strong> 和 <em>斜体</em> 与 <code>x&lt;y</code><br>第二行</p>')
})

test('renderMarkdown：标题、列表、引用、代码块', () => {
  const html = core.renderMarkdown('## 年假\n\n- 满 1 年 5 天\n- 满 10 年 10 天\n\n1. 第一步\n2. 第二步\n\n> 注意\n\n```\n<b>code</b>\n```')
  assert.equal(
    html,
    '<h4>年假</h4><ul><li>满 1 年 5 天</li><li>满 10 年 10 天</li></ul><ol><li>第一步</li><li>第二步</li></ol>' +
      '<blockquote><p>注意</p></blockquote><pre><code>&lt;b&gt;code&lt;/b&gt;</code></pre>',
  )
})

test('renderMarkdown：表格', () => {
  const html = core.renderMarkdown('| 工龄 | 天数 |\n| --- | --- |\n| 1 年 | 5 |\n| 10 年 | 10 |')
  assert.equal(html, '<div class="zk-table"><table><thead><tr><th>工龄</th><th>天数</th></tr></thead><tbody><tr><td>1 年</td><td>5</td></tr><tr><td>10 年</td><td>10</td></tr></tbody></table></div>')
})

test('renderMarkdown：只允许 http(s) 链接，新窗口打开', () => {
  assert.equal(
    core.renderMarkdown('见[制度](https://a.example/x?a=1&b=2)和[坏的](javascript:alert(1))'),
    '<p>见<a href="https://a.example/x?a=1&amp;b=2" target="_blank" rel="noopener noreferrer">制度</a>和坏的</p>',
  )
  assert.equal(
    core.renderMarkdown('网址 https://a.example/p 结束'),
    '<p>网址 <a href="https://a.example/p" target="_blank" rel="noopener noreferrer">https://a.example/p</a> 结束</p>',
  )
})

test('renderMarkdown：不会注入 HTML', () => {
  const html = core.renderMarkdown('<img src=x onerror=alert(1)> **<script>**')
  assert.ok(!html.includes('<img') && !html.includes('<script'), html)
})

test('renderMarkdown：流式中途未闭合的代码块也能显示', () => {
  assert.equal(core.renderMarkdown('```\nline1'), '<pre><code>line1</code></pre>')
})

test('SSE 解析：跨块拼接、注释行、多事件', () => {
  const got = []
  const p = core.createSSEParser((event, data) => got.push([event, data]))
  p.push('event: delta\ndata: {"text":"你')
  p.push('好"}\n\n: ping\n\nevent: done\r\ndata: {"text":"你好","citations":[]}\r\n\r\n')
  assert.deepEqual(got, [
    ['delta', { text: '你好' }],
    ['done', { text: '你好', citations: [] }],
  ])
})

test('访问密钥与主题参数', () => {
  assert.equal(core.parseKey('/bot/web/AbC-_123'), 'AbC-_123')
  assert.equal(core.parseKey('/bot/web/AbC/'), 'AbC')
  assert.equal(core.parseKey('/other'), '')
  assert.equal(core.themeFrom('?theme=dark'), 'dark')
  assert.equal(core.themeFrom('?theme=light&x=1'), 'light')
  assert.equal(core.themeFrom('?theme=red'), '')
})

test('访客标识：格式合法且每次不同', () => {
  const a = core.newVisitorId()
  const b = core.newVisitorId()
  assert.match(a, /^v-[0-9a-f]{20}$/)
  assert.notEqual(a, b)
})

test('错误文字：接口返回 message 时用它，否则用通用提示', () => {
  assert.equal(core.errorText({ message: '提问太频繁了' }, 429), '提问太频繁了')
  assert.equal(core.errorText(null, 500), '网络不太稳定，没能发出去，请稍后再试。')
})
