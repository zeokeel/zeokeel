// 企业机器人网页嵌入聊天页（第 23.6.3.2 节，ADR-409）：读取机器人信息、开场白、SSE 流式回答、引用、赞踩、新对话。
// 访客不登录：用浏览器本地的随机标识区分会话（存不了本地存储时只在本页有效）。
;(function () {
  'use strict'
  var Z = window.ZkEmbed
  var key = Z.parseKey(location.pathname)
  var base = '/bot/web/' + encodeURIComponent(key)
  var theme = Z.themeFrom(location.search)
  if (theme) document.documentElement.setAttribute('data-theme', theme)

  var $ = function (id) {
    return document.getElementById(id)
  }
  var app = $('app')
  var log = $('log')
  var input = $('input')
  var send = $('send')
  var form = $('form')
  var notice = $('notice')
  var restart = $('restart')
  var info = null
  var busy = false
  var turns = [] // { role, text, citations, messageId, feedback }

  // ---- 本地存储（iframe 里可能不可用）----
  var mem = {}
  function load(k) {
    try {
      return window.localStorage.getItem(k)
    } catch (e) {
      return mem[k] || null
    }
  }
  function save(k, v) {
    try {
      window.localStorage.setItem(k, v)
    } catch (e) {
      mem[k] = v
    }
  }
  function loadSession(k) {
    try {
      return JSON.parse(window.sessionStorage.getItem(k) || 'null')
    } catch (e) {
      return null
    }
  }
  function saveSession(k, v) {
    try {
      window.sessionStorage.setItem(k, JSON.stringify(v))
    } catch (e) {
      /* 忽略 */
    }
  }
  var visitorKey = 'zk-bot-visitor:' + key
  var logKey = 'zk-bot-log:' + key
  var visitor = load(visitorKey)
  if (!visitor || !/^[A-Za-z0-9-]{8,64}$/.test(visitor)) {
    visitor = Z.newVisitorId()
    save(visitorKey, visitor)
  }

  // ---- 渲染 ----
  function el(tag, cls, text) {
    var e = document.createElement(tag)
    if (cls) e.className = cls
    if (text !== undefined) e.textContent = text
    return e
  }
  function avatarText() {
    var a = info && info.avatar
    if (a) return a
    var n = (info && info.name) || '问'
    return Array.from(n)[0]
  }
  function icon(path) {
    return (
      '<svg viewBox="0 0 24 24" width="16" height="16" aria-hidden="true"><path fill="none" stroke="currentColor" stroke-width="1.8" ' +
      'stroke-linecap="round" stroke-linejoin="round" d="' + path + '"/></svg>'
    )
  }
  var UP = 'M7 10v10H4V10h3Zm0 0 4-7a2 2 0 0 1 2 2v4h5.5a2 2 0 0 1 2 2.3l-1.2 7A2 2 0 0 1 17.3 20H7'
  var DOWN = 'M7 14V4H4v10h3Zm0 0 4 7a2 2 0 0 0 2-2v-4h5.5a2 2 0 0 0 2-2.3l-1.2-7A2 2 0 0 0 17.3 4H7'

  function scrollEnd() {
    log.scrollTop = log.scrollHeight
  }

  function userRow(text) {
    var row = el('div', 'zk-row user')
    var msg = el('div', 'zk-msg')
    msg.appendChild(el('div', 'zk-bubble', text))
    row.appendChild(msg)
    return row
  }

  function botRow() {
    var row = el('div', 'zk-row bot')
    row.appendChild(el('div', 'zk-mini', avatarText()))
    var msg = el('div', 'zk-msg')
    var bubble = el('div', 'zk-bubble')
    msg.appendChild(bubble)
    row.appendChild(msg)
    return { row: row, msg: msg, bubble: bubble }
  }

  function renderCitations(msg, cites) {
    if (!cites || cites.length === 0) return
    var box = el('div', 'zk-refs')
    box.appendChild(el('span', '', '参考'))
    cites.forEach(function (c) {
      var label = c.title || '知识库页面'
      var a = el(c.url ? 'a' : 'span', 'zk-ref')
      a.textContent = label
      if (c.kbName) a.appendChild(el('small', '', '· ' + c.kbName))
      if (c.url) {
        a.href = c.url
        a.target = '_blank'
        a.rel = 'noopener noreferrer'
        a.title = label
      }
      box.appendChild(a)
    })
    msg.appendChild(box)
  }

  function renderActions(msg, turn) {
    if (!turn.messageId) return
    var bar = el('div', 'zk-actions')
    var hint = el('span', 'zk-act-hint')
    var mk = function (value, label, path) {
      var b = el('button', 'zk-act')
      b.type = 'button'
      b.setAttribute('aria-label', label)
      b.title = label
      b.innerHTML = icon(path)
      b.setAttribute('aria-pressed', String(turn.feedback === value))
      b.addEventListener('click', function () {
        var next = turn.feedback === value ? 0 : value
        rate(turn, next, bar, hint)
      })
      return b
    }
    bar.appendChild(mk(1, '有用', UP))
    bar.appendChild(mk(-1, '没用', DOWN))
    bar.appendChild(hint)
    msg.appendChild(bar)
  }

  function syncActions(bar, turn) {
    var bs = bar.querySelectorAll('.zk-act')
    bs[0].setAttribute('aria-pressed', String(turn.feedback === 1))
    bs[1].setAttribute('aria-pressed', String(turn.feedback === -1))
  }

  function rate(turn, value, bar, hint) {
    var prev = turn.feedback || 0
    turn.feedback = value
    syncActions(bar, turn)
    hint.textContent = value === 1 ? '感谢反馈' : value === -1 ? '已记录，我们会改进' : ''
    persist()
    fetch(base + '/feedback', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ visitor: visitor, messageId: turn.messageId, value: value }),
    })
      .then(function (r) {
        if (!r.ok) throw new Error(String(r.status))
      })
      .catch(function () {
        turn.feedback = prev
        syncActions(bar, turn)
        hint.textContent = '评价没有保存成功'
        persist()
      })
  }

  function addBotTurn(turn) {
    var b = botRow()
    if (turn.error) {
      b.bubble.classList.add('error')
      b.bubble.textContent = turn.text
    } else {
      b.bubble.innerHTML = Z.renderMarkdown(turn.text)
    }
    renderCitations(b.msg, turn.citations)
    renderActions(b.msg, turn)
    log.appendChild(b.row)
  }

  function greetingText() {
    if (info.greeting) return info.greeting
    return '你好，我是「' + info.name + '」，有什么问题可以直接问我。'
  }

  function renderAll() {
    log.innerHTML = ''
    addBotTurn({ role: 'assistant', text: greetingText() })
    turns.forEach(function (t) {
      if (t.role === 'user') log.appendChild(userRow(t.text))
      else addBotTurn(t)
    })
    scrollEnd()
  }

  function persist() {
    saveSession(logKey, { visitor: visitor, turns: turns.slice(-40) })
  }

  // ---- 提示与状态 ----
  var noticeTimer = 0
  function showNotice(text) {
    notice.textContent = text
    notice.hidden = !text
    clearTimeout(noticeTimer)
    if (text) noticeTimer = setTimeout(function () { notice.hidden = true }, 8000)
  }

  function setBusy(v) {
    busy = v
    log.setAttribute('aria-busy', String(v))
    updateSend()
  }

  function updateSend() {
    send.disabled = busy || input.value.trim() === ''
  }

  function block(title, text, retry) {
    app.setAttribute('data-state', 'blocked')
    $('blocked-title').textContent = title
    $('blocked-text').textContent = text
    $('blocked-retry').hidden = !retry
    $('blocked').hidden = false
    input.disabled = true
    send.disabled = true
  }

  function autosize() {
    input.style.height = 'auto'
    input.style.height = Math.min(input.scrollHeight, 160) + 'px'
  }

  // ---- 提问 ----
  function ask(text) {
    if (busy) return
    text = text.trim()
    if (!text) return
    showNotice('')
    setBusy(true)
    var userTurn = { role: 'user', text: text }
    turns.push(userTurn)
    log.appendChild(userRow(text))
    var b = botRow()
    b.bubble.innerHTML = '<span class="zk-typing" aria-label="正在思考"><i></i><i></i><i></i></span>'
    log.appendChild(b.row)
    scrollEnd()

    var acc = ''
    var frame = 0
    var finished = false
    var paint = function () {
      frame = 0
      b.bubble.innerHTML = Z.renderMarkdown(acc)
      b.bubble.classList.add('zk-caret')
      scrollEnd()
    }
    var fail = function (msg, keepQuestion) {
      if (finished) return
      finished = true
      b.row.remove()
      turns.pop()
      log.lastChild && log.lastChild.remove() // 去掉刚加的提问，问题放回输入框
      if (keepQuestion) {
        input.value = text
        autosize()
      }
      showNotice(msg)
      setBusy(false)
      persist()
    }
    var done = function (data) {
      if (finished) return
      finished = true
      if (frame) cancelAnimationFrame(frame)
      var turn = { role: 'assistant', text: data.text || acc, citations: data.citations || [], messageId: data.messageId || '' }
      turns.push(turn)
      b.bubble.classList.remove('zk-caret')
      b.bubble.innerHTML = Z.renderMarkdown(turn.text)
      renderCitations(b.msg, turn.citations)
      renderActions(b.msg, turn)
      scrollEnd()
      setBusy(false)
      persist()
    }
    var parser = Z.createSSEParser(function (event, data) {
      if (event === 'delta' && data && data.text) {
        acc += data.text
        if (!frame) frame = requestAnimationFrame(paint)
      } else if (event === 'done') {
        done(data || {})
      } else if (event === 'error') {
        // 已经有回答被打断：保留已显示的部分并附说明
        if (acc) {
          done({ text: acc + '\n\n（回答中断：' + ((data && data.message) || '请稍后再试') + '）' })
        } else {
          finished = true
          b.bubble.classList.add('error')
          b.bubble.textContent = (data && data.message) || '抱歉，暂时没能回答，请稍后再试。'
          turns.push({ role: 'assistant', text: b.bubble.textContent, error: true })
          setBusy(false)
          persist()
        }
      }
    })

    fetch(base + '/chat', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', Accept: 'text/event-stream' },
      body: JSON.stringify({ visitor: visitor, text: text }),
    })
      .then(function (r) {
        var ct = r.headers.get('Content-Type') || ''
        if (!r.ok || ct.indexOf('text/event-stream') < 0) {
          return r
            .json()
            .catch(function () {
              return null
            })
            .then(function (body) {
              if (body && (body.reason === 'off' || body.reason === 'invalid')) {
                fail('', false)
                block(body.reason === 'off' ? '暂时停用' : '链接已失效', body.message, false)
                return
              }
              fail(Z.errorText(body, r.status), true)
            })
        }
        var reader = r.body.getReader()
        var dec = new TextDecoder()
        var pump = function () {
          return reader.read().then(function (res) {
            if (res.done) {
              parser.push(dec.decode())
              if (!finished) {
                if (acc) done({ text: acc + '\n\n（回答中断，请重新提问）' })
                else fail('网络不太稳定，没有收到回答，请再问一次。', true)
              }
              return
            }
            parser.push(dec.decode(res.value, { stream: true }))
            return pump()
          })
        }
        return pump()
      })
      .catch(function () {
        if (acc) done({ text: acc + '\n\n（回答中断，请重新提问）' })
        else fail('网络不太稳定，没能发出去，请稍后再试。', true)
      })
  }

  form.addEventListener('submit', function (e) {
    e.preventDefault()
    var text = input.value
    if (!text.trim() || busy) return
    input.value = ''
    autosize()
    updateSend()
    ask(text)
  })
  input.addEventListener('keydown', function (e) {
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing && e.keyCode !== 229) {
      e.preventDefault()
      form.requestSubmit ? form.requestSubmit() : form.dispatchEvent(new Event('submit', { cancelable: true }))
    }
  })
  input.addEventListener('input', function () {
    autosize()
    updateSend()
  })
  restart.addEventListener('click', function () {
    if (busy) return
    visitor = Z.newVisitorId()
    save(visitorKey, visitor)
    turns = []
    persist()
    showNotice('')
    renderAll()
    input.focus()
  })
  $('blocked-retry').addEventListener('click', function () {
    location.reload()
  })

  // ---- 启动 ----
  function start() {
    if (!key) {
      block('链接已失效', '这个对话链接已失效，请向提供链接的网站或同事获取新的链接。', false)
      return
    }
    fetch(base + '/info', { headers: { Accept: 'application/json' } })
      .then(function (r) {
        return r
          .json()
          .catch(function () {
            return null
          })
          .then(function (body) {
            return { status: r.status, body: body }
          })
      })
      .then(function (res) {
        var b = res.body
        if (!b) {
          block('暂时无法打开', '网络不太稳定，请稍后重新加载。', true)
          return
        }
        if (b.name) {
          $('name').textContent = b.name
          document.title = b.name
        }
        $('intro').textContent = b.intro || ''
        info = b
        $('avatar').textContent = avatarText()
        if (!b.available) {
          block(b.reason === 'off' ? '暂时停用' : '链接已失效', b.message || '', false)
          return
        }
        var saved = loadSession(logKey)
        turns = saved && saved.visitor === visitor && Array.isArray(saved.turns) ? saved.turns : []
        app.setAttribute('data-state', 'ready')
        restart.hidden = false
        input.disabled = false
        renderAll()
        updateSend()
        if (window.matchMedia && window.matchMedia('(min-width: 600px)').matches) input.focus()
      })
      .catch(function () {
        block('暂时无法打开', '网络不太稳定，请稍后重新加载。', true)
      })
  }
  start()
})()
