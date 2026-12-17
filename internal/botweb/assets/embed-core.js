// 企业机器人网页嵌入：纯逻辑（Markdown 渲染、SSE 解析、访客标识），浏览器里挂在 window.ZkEmbed，Node 测试里 require。
// 第 23.6.3.2 节，ADR-409。不依赖任何第三方库。
;(function (root, factory) {
  if (typeof module === 'object' && module.exports) module.exports = factory()
  else root.ZkEmbed = factory()
})(typeof self !== 'undefined' ? self : this, function () {
  'use strict'

  function escapeHtml(s) {
    return String(s)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#39;')
  }

  function safeUrl(u) {
    return /^https?:\/\//i.test(u) ? u : ''
  }

  function anchor(href, text) {
    return '<a href="' + escapeHtml(href) + '" target="_blank" rel="noopener noreferrer">' + text + '</a>'
  }

  // 行内：代码、链接、自动链接、粗体、斜体。先转义再加标记，不会注入 HTML。
  function inline(src) {
    var parts = String(src).split('`')
    if (parts.length % 2 === 0) {
      parts[parts.length - 2] += '`' + parts[parts.length - 1]
      parts.pop()
    }
    var out = ''
    for (var i = 0; i < parts.length; i++) {
      out += i % 2 === 1 ? '<code>' + escapeHtml(parts[i]) + '</code>' : inlineText(parts[i])
    }
    return out
  }

  function inlineText(raw) {
    var keep = []
    var hold = function (html) {
      keep.push(html)
      return '\u0000' + (keep.length - 1) + '\u0000'
    }
    // 先在原文上取出 Markdown 链接与裸网址，避免转义后的 &amp; 干扰
    var s = raw.replace(/\[([^\]\n]+)\]\(\s*<?((?:[^()\s<>]|\([^()\s]*\))+)>?\s*\)/g, function (_, text, url) {
      var u = safeUrl(url)
      return u ? hold(anchor(u, inlineMarks(escapeHtml(text)))) : hold(inlineMarks(escapeHtml(text)))
    })
    s = s.replace(/https?:\/\/[^\s<>"'\u0000）】」，。；！？]+/g, function (url) {
      var tail = ''
      var m = /[.,;:!?)]+$/.exec(url)
      if (m) {
        tail = m[0]
        url = url.slice(0, -tail.length)
      }
      return hold(anchor(url, escapeHtml(url))) + tail
    })
    s = inlineMarks(escapeHtml(s))
    return s.replace(/\u0000(\d+)\u0000/g, function (_, n) {
      return keep[Number(n)]
    })
  }

  function inlineMarks(s) {
    return s
      .replace(/\*\*([^*\n]+?)\*\*/g, '<strong>$1</strong>')
      .replace(/__([^_\n]+?)__/g, '<strong>$1</strong>')
      .replace(/~~([^~\n]+?)~~/g, '<del>$1</del>')
      .replace(/(^|[^\w*])\*([^*\s](?:[^*\n]*?[^*\s])?)\*(?!\*)/g, '$1<em>$2</em>')
  }

  var reFence = /^\s{0,3}(```+|~~~+)/
  var reHeading = /^\s{0,3}(#{1,6})\s+(.*?)\s*#*\s*$/
  var reUl = /^\s*[-*+]\s+(.*)$/
  var reOl = /^\s*\d{1,9}[.)]\s+(.*)$/
  var reQuote = /^\s{0,3}>\s?(.*)$/
  var reHr = /^\s{0,3}([-*_])(\s*\1){2,}\s*$/
  var reTableSep = /^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$/

  function cells(line) {
    var s = line.trim()
    if (s.charAt(0) === '|') s = s.slice(1)
    if (s.charAt(s.length - 1) === '|') s = s.slice(0, -1)
    return s.split('|').map(function (c) {
      return c.trim()
    })
  }

  function isBlockStart(line, next) {
    return (
      reFence.test(line) ||
      reHeading.test(line) ||
      reUl.test(line) ||
      reOl.test(line) ||
      reQuote.test(line) ||
      reHr.test(line) ||
      (line.indexOf('|') >= 0 && next !== undefined && reTableSep.test(next) && next.indexOf('-') >= 0)
    )
  }

  /** 把回答（Markdown 子集）渲染成安全的 HTML。 */
  function renderMarkdown(md) {
    var lines = String(md || '')
      .replace(/\r\n?/g, '\n')
      .split('\n')
    var out = ''
    var i = 0
    while (i < lines.length) {
      var line = lines[i]
      var m
      if (line.trim() === '') {
        i++
        continue
      }
      if ((m = reFence.exec(line))) {
        var fence = m[1]
        var code = []
        for (i++; i < lines.length; i++) {
          if (lines[i].trim().indexOf(fence.slice(0, 3)) === 0 && lines[i].trim().replace(new RegExp('\\' + fence.charAt(0), 'g'), '') === '') {
            i++
            break
          }
          code.push(lines[i])
        }
        out += '<pre><code>' + escapeHtml(code.join('\n')) + '</code></pre>'
        continue
      }
      if (line.indexOf('|') >= 0 && i + 1 < lines.length && reTableSep.test(lines[i + 1]) && lines[i + 1].indexOf('-') >= 0) {
        var head = cells(line)
        var t = '<div class="zk-table"><table><thead><tr>'
        head.forEach(function (c) {
          t += '<th>' + inline(c) + '</th>'
        })
        t += '</tr></thead><tbody>'
        for (i += 2; i < lines.length && lines[i].indexOf('|') >= 0 && lines[i].trim() !== ''; i++) {
          t += '<tr>'
          cells(lines[i]).forEach(function (c) {
            t += '<td>' + inline(c) + '</td>'
          })
          t += '</tr>'
        }
        out += t + '</tbody></table></div>'
        continue
      }
      if (reHr.test(line)) {
        out += '<hr>'
        i++
        continue
      }
      if ((m = reHeading.exec(line))) {
        var tag = m[1].length <= 2 ? 'h4' : 'h5'
        out += '<' + tag + '>' + inline(m[2]) + '</' + tag + '>'
        i++
        continue
      }
      if (reQuote.test(line)) {
        var q = []
        while (i < lines.length && (m = reQuote.exec(lines[i]))) {
          q.push(m[1])
          i++
        }
        out += '<blockquote>' + renderMarkdown(q.join('\n')) + '</blockquote>'
        continue
      }
      if (reUl.test(line) || reOl.test(line)) {
        var ordered = !reUl.test(line)
        var re = ordered ? reOl : reUl
        var items = ''
        while (i < lines.length && (m = re.exec(lines[i]))) {
          var item = m[1].replace(/^\[([ xX])\]\s+/, function (_, x) {
            return x === ' ' ? '☐ ' : '☑ '
          })
          items += '<li>' + inline(item) + '</li>'
          i++
        }
        out += ordered ? '<ol>' + items + '</ol>' : '<ul>' + items + '</ul>'
        continue
      }
      var para = []
      while (i < lines.length && lines[i].trim() !== '' && (para.length === 0 || !isBlockStart(lines[i], lines[i + 1]))) {
        para.push(lines[i].trim())
        i++
      }
      out += '<p>' + para.map(inline).join('<br>') + '</p>'
    }
    return out
  }

  /** SSE 解析器：push 收到的文字块，每个完整事件回调 onEvent(event, data)。 */
  function createSSEParser(onEvent) {
    var buf = ''
    return {
      push: function (chunk) {
        buf += String(chunk).replace(/\r\n?/g, '\n')
        var idx
        while ((idx = buf.indexOf('\n\n')) >= 0) {
          var block = buf.slice(0, idx)
          buf = buf.slice(idx + 2)
          var event = 'message'
          var data = []
          block.split('\n').forEach(function (l) {
            if (l.indexOf('event:') === 0) event = l.slice(6).trim()
            else if (l.indexOf('data:') === 0) data.push(l.slice(5).replace(/^ /, ''))
          })
          if (data.length === 0) continue
          var parsed
          try {
            parsed = JSON.parse(data.join('\n'))
          } catch (e) {
            continue
          }
          onEvent(event, parsed)
        }
      },
    }
  }

  function parseKey(pathname) {
    var m = /^\/bot\/web\/([A-Za-z0-9_-]+)\/?$/.exec(String(pathname || ''))
    return m ? m[1] : ''
  }

  function themeFrom(search) {
    var m = /[?&]theme=(dark|light)(?:&|$)/.exec(String(search || ''))
    return m ? m[1] : ''
  }

  function newVisitorId() {
    var bytes = new Uint8Array(10)
    var c = typeof crypto !== 'undefined' ? crypto : null
    if (c && c.getRandomValues) c.getRandomValues(bytes)
    else for (var i = 0; i < bytes.length; i++) bytes[i] = Math.floor(Math.random() * 256)
    var hex = ''
    for (var j = 0; j < bytes.length; j++) hex += (bytes[j] < 16 ? '0' : '') + bytes[j].toString(16)
    return 'v-' + hex
  }

  function errorText(body, status) {
    if (body && typeof body.message === 'string' && body.message) return body.message
    return '网络不太稳定，没能发出去，请稍后再试。'
  }

  return {
    escapeHtml: escapeHtml,
    renderMarkdown: renderMarkdown,
    createSSEParser: createSSEParser,
    parseKey: parseKey,
    themeFrom: themeFrom,
    newVisitorId: newVisitorId,
    errorText: errorText,
  }
})
