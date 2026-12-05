// 浏览器端到端旅程之二：真实发一轮 prompt，走完「用户消息 → 流式回答 → 工具调用 → 收尾回答 → 本轮结束」。
//
//   node tools/e2e/journey-chat.mjs      # 失败即非零退出
//   make e2e-chat                        # 同上，先 make build
//
// 模型往返怎么搭：进程内起一个只监听 127.0.0.1 的假 Messages 端点
// （tools/e2e/messages-mock.mjs，SSE 线格式与 test-support/llm-mock-server 一致），
// 用测试内假凭据把宿主指过去：
//   DEEPSEEK_BASE_URL=http://127.0.0.1:<port>   （launch environment 的 process 层，受信）
//   DEEPSEEK_API_KEY=sk-e2e-journey-fake        （credentials-local 的 env 层）
// 因此 provider「deepseek-official」在空 HOME 上也变成可路由，全程不触外网、不碰真实 key。
//
// 旅程（每一步都断言，任何一条不成立即非零退出）：
//   1. 假端点与宿主启动；模型目录把 deepseek-official 列为可路由，默认模型非空。
//   2. 首屏 → 工作区（目录选择器新建并打开，预置 hello.txt）→ 新建会话。
//   3. 输入 prompt：用户消息上屏；助手文本逐块上屏（页内 25ms 采样，至少 3 个严格变长的
//      前缀快照，且用户消息先于助手文本出现）；工具卡片出现且 state=ok（真读了 hello.txt）；
//      随后收尾文本上屏；本轮结束状态正确（aria-live「已完成」、turn-tail 出现、输入区可用）。
//   4. 模型往返证据：假端点收到的请求里，第一条 agent 请求带全部 33 个工具且含 prompt 原文；
//      工具结果请求里含 read 的 tool_result（hello.txt 的真实内容）；标题请求单独一条；
//      所有请求都打到 /v1/messages，且用的是测试假 key（证明没有真实凭据参与）。
//   5. 全程无控制台报错、无页面异常、无失败请求、无 4xx/5xx。
//
// 环境变量：ZEOKEEL_BIN / PLAYWRIGHT / PLAYWRIGHT_BROWSERS_PATH / ZEOKEEL_E2E_TMP /
//           ZEOKEEL_E2E_PORT / KEEP（同 journey-first-run.mjs）。
import { spawn } from 'node:child_process'
import net from 'node:net'
import fs from 'node:fs'
import path from 'node:path'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
import { startMessagesMock } from './messages-mock.mjs'

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')
const require = createRequire(import.meta.url)

// ---------- 断言与输出 ----------

const outcomes = []
let failures = 0

function pass(name, detail) {
  outcomes.push(name)
  console.log(`ok ${outcomes.length} - ${name}${detail === undefined ? '' : ` (${detail})`}`)
  return true
}

function fail(name, detail) {
  outcomes.push(name)
  failures++
  console.log(`not ok ${outcomes.length} - ${name}${detail === undefined ? '' : ` (${detail})`}`)
  return false
}

function check(name, condition, detail) {
  return condition ? pass(name, detail) : fail(name, detail)
}

function section(title) {
  console.log(`# ${title}`)
}

// ---------- 运行环境 ----------

const stamp = new Date().toISOString().replace(/[:.]/g, '-')
const tmpRoot = process.env.ZEOKEEL_E2E_TMP ?? path.join(repoRoot, '.local', 'e2e')
const runRoot = path.join(tmpRoot, `chat-${stamp}`)
const homeDir = path.join(runRoot, 'home')
const shotsDir = path.join(runRoot, 'shots')
const binPath = path.resolve(repoRoot, process.env.ZEOKEEL_BIN ?? path.join('.local', 'bin', 'zeokeel'))

// 浏览器目录的缺省值（同 journey-first-run.mjs）。
for (const candidate of [
  path.join(repoRoot, '.local', 'pw', 'browsers'),
  '/root/.cache/zeokeel-scratch/pw/browsers',
]) {
  if (!process.env.PLAYWRIGHT_BROWSERS_PATH && fs.existsSync(candidate)) {
    process.env.PLAYWRIGHT_BROWSERS_PATH = candidate
    break
  }
}

// /tmp 是常被占满的小 tmpfs，Chromium 的 profile 起不来；把 TMPDIR 钉到本次运行目录。
const browserTmp = path.join(runRoot, 'tmp')
process.env.TMPDIR = browserTmp

function playwrightPath() {
  const candidates = [
    process.env.PLAYWRIGHT,
    path.join(repoRoot, '.local', 'pw', 'node_modules', 'playwright'),
    '/root/.cache/zeokeel-scratch/pw/node_modules/playwright',
  ].filter(Boolean)
  for (const candidate of candidates) {
    try {
      return require.resolve(candidate)
    } catch {
      // 试下一个候选
    }
  }
  fatal('找不到 playwright：设置 PLAYWRIGHT=<playwright 包目录>（当前候选：' + candidates.join(', ') + '）')
}

function fatal(message) {
  console.error(`journey-chat: ${message}`)
  process.exit(2)
}

function freePort() {
  return new Promise((resolve, reject) => {
    const server = net.createServer()
    server.once('error', reject)
    server.listen(0, '127.0.0.1', () => {
      const { port } = server.address()
      server.close(() => resolve(port))
    })
  })
}

const sleep = ms => new Promise(resolve => setTimeout(resolve, ms))

async function until(what, probe, timeoutMs = 30000, intervalMs = 100) {
  const deadline = Date.now() + timeoutMs
  for (;;) {
    const value = await probe()
    if (value) return value
    if (Date.now() > deadline) throw new Error(`等待超时（${timeoutMs}ms）：${what}`)
    await sleep(intervalMs)
  }
}

// ---------- 模态处理（有界轮询，不固定 sleep） ----------
//
// 首屏会先弹「预览版说明」（主按钮「继续」），空凭据时紧跟「开始使用」；两者的遮罩全屏且
// pointer-events:auto，会把后续点击全部拦掉，出现时刻（t≈3s）又晚于首屏断言。所以不能一次性
// count() 取样 + 固定 sleep，必须「出现就处理、有界轮询到 dialogs 与 masks 都为 0 且保持安静」。
// 只处理已知模态：目录选择器、设置页等也是 role=dialog，不能被误关。

const MODAL_DIALOG = '[role="dialog"][aria-modal="true"]'
const MODAL_MASK = '[role="presentation"]:has(> [role="dialog"][aria-modal="true"]) > [aria-hidden="true"]'

const KNOWN_MODALS = [
  { name: '预览版说明', title: /预览版说明|Preview Notice/, primary: /^继续$|^Continue$/, close: /^关闭$|^Close$/ },
  { name: '开始使用', title: /^开始使用$|^Get started$/, primary: null, close: /^关闭$|^Close$/ },
]

async function modalState(page) {
  return page.evaluate(
    selectors => ({
      dialogs: [...document.querySelectorAll(selectors.dialog)].map(node => ({
        title: (node.querySelector('h2')?.textContent ?? node.getAttribute('aria-label') ?? '').trim(),
      })),
      masks: document.querySelectorAll(selectors.mask).length,
    }),
    { dialog: MODAL_DIALOG, mask: MODAL_MASK },
  )
}

function describeModalState(state) {
  const titles = state.dialogs.map(dialog => JSON.stringify(dialog.title)).join(' / ')
  return `dialogs=${state.dialogs.length}${titles === '' ? '' : `（${titles}）`} masks=${state.masks}`
}

function knownTopModal(state) {
  const top = state.dialogs.at(-1)
  if (top === undefined) return null
  return KNOWN_MODALS.find(modal => modal.title.test(top.title)) ?? null
}

async function clickTopDialogButton(page, pattern) {
  const button = page.getByRole('dialog').last().getByRole('button', { name: pattern }).first()
  try {
    if ((await button.count()) === 0) return false
    if (await button.isDisabled()) return false
    await button.click({ timeout: 5000 })
    return true
  } catch {
    return false
  }
}

// 有界轮询处理首屏已知模态（主按钮 → 关闭按钮 → Esc），直到连续 quietMs 内都为空才返回。
// 模态是链式弹出的（「预览版说明」关掉后 ~0.2–0.4s 才弹下一个），所以「一见空就收工」会漏掉第二个。
async function settleKnownModals(page, phase, options = {}) {
  const timeoutMs = options.timeoutMs ?? 60000
  const quietMs = options.quietMs ?? 2000
  const handled = []
  const actedAt = new Map()
  const deadline = Date.now() + timeoutMs
  let quietSince = null
  for (;;) {
    const state = await modalState(page)
    if (state.dialogs.length === 0 && state.masks === 0) {
      quietSince ??= Date.now()
      if (Date.now() - quietSince >= quietMs) return { handled, state, quiet: true }
    } else {
      quietSince = null
      const known = knownTopModal(state)
      if (known === null) return { handled, state, quiet: false }
      // 刚点过主按钮但模态还在（例如「继续」要先落盘确认）：只轮询，不重复点、也不 Esc。
      const acting = Date.now() - (actedAt.get(known.name) ?? 0) < 3000
      if (!acting) {
        let action = 'Escape'
        for (const pattern of [known.primary, known.close].filter(Boolean)) {
          if (await clickTopDialogButton(page, pattern)) {
            action = `点击 ${pattern.source}`
            break
          }
        }
        if (action === 'Escape') await page.keyboard.press('Escape')
        handled.push({ name: known.name, action })
        actedAt.set(known.name, Date.now())
      }
    }
    if (Date.now() > deadline) {
      throw new Error(
        `等待超时（${timeoutMs}ms）：${phase} 的模态没有处理干净（${describeModalState(state)}；` +
          `已处理：${handled.map(entry => `${entry.name}→${entry.action}`).join('，') || '无'}）`,
      )
    }
    await sleep(100) // 轮询间隔（不是同步等待）
  }
}

// ---------- 宿主进程 ----------

// 测试内假凭据：绝不使用环境里可能存在的真实 key。
const fakeKey = 'sk-e2e-journey-fake'

function startHost(port, baseURL) {
  const child = spawn(binPath, ['web', '--port', String(port), '--no-open'], {
    cwd: repoRoot,
    env: {
      ...process.env,
      HOME: homeDir,
      TMPDIR: browserTmp,
      XDG_CACHE_HOME: path.join(homeDir, '.cache'),
      DEEPSEEK_BASE_URL: baseURL,
      DEEPSEEK_API_KEY: fakeKey,
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  let output = ''
  const collect = chunk => {
    output += chunk.toString('utf8')
  }
  child.stdout.on('data', collect)
  child.stderr.on('data', collect)
  const exited = new Promise(resolve => child.once('exit', (code, signal) => resolve({ code, signal })))
  return { child, output: () => output, exited }
}

async function waitForLoginUrl(host, timeoutMs = 90000) {
  try {
    return await until(
      '宿主打印登录地址',
      () => {
        const match = host.output().match(/https?:\/\/\S+?\/\?token=[A-Za-z0-9_-]+/)
        return match ? match[0] : null
      },
      timeoutMs,
      100,
    )
  } catch (error) {
    throw new Error(`${error.message}\n宿主输出：\n${host.output()}`)
  }
}

async function loginCookie(loginUrl) {
  const response = await fetch(loginUrl, { redirect: 'manual' })
  if (response.status !== 303) throw new Error(`令牌登录应 303，实际 ${response.status}`)
  const setCookie = response.headers.getSetCookie?.() ?? []
  const raw = setCookie.length > 0 ? setCookie[0] : response.headers.get('set-cookie')
  if (!raw) throw new Error('令牌登录没有下发会话 cookie')
  return raw.split(';')[0]
}

async function rpc(baseUrl, cookie, method, args = {}) {
  const response = await fetch(`${baseUrl}/api/${method}`, {
    method: 'POST',
    headers: { 'content-type': 'application/json', cookie },
    body: JSON.stringify({ type: 'client-request', rpcId: `e2e-${method}`, method, payload: { args } }),
  })
  const text = await response.text()
  let body
  try {
    body = JSON.parse(text)
  } catch {
    body = undefined
  }
  return { status: response.status, body, text }
}

// ---------- 主流程 ----------

async function main() {
  if (!fs.existsSync(binPath)) fatal(`找不到宿主可执行文件 ${binPath}；先 make build，或用 ZEOKEEL_BIN 指定`)
  fs.mkdirSync(homeDir, { recursive: true })
  fs.mkdirSync(browserTmp, { recursive: true })
  fs.mkdirSync(shotsDir, { recursive: true })

  const prompt = '端到端回归：读一下工作区里的 hello.txt 再总结'
  const helloContent = 'hello from zeokeel e2e chat journey'
  const titleText = 'E2E 一轮对话'
  const firstText = '先看一眼工作区里的 hello.txt，然后回答。'
  const finalText = '已经读到 hello.txt 的内容了，本轮到此结束。'

  // 假端点：先起服务，toolFilePath 等目录选择器建好工作区后再 configure。
  const mock = await startMessagesMock({
    chunkSize: 2,
    chunkDelayMs: 90,
    toolFilePath: path.join(homeDir, 'pending.txt'),
    firstText,
    finalText,
    titleText,
  })

  const port = Number(process.env.ZEOKEEL_E2E_PORT ?? (await freePort()))
  const host = startHost(port, mock.baseURL)
  const baseUrl = `http://127.0.0.1:${port}`
  let browser
  let collected = []
  const shot = async (page, name) => {
    if (!page) return
    try {
      await page.screenshot({ path: path.join(shotsDir, `${name}.png`), fullPage: false })
    } catch {
      // 截图只是证据，不影响结论
    }
  }

  try {
    section('0. 假模型端点与宿主启动')
    check('假 Messages 端点只监听回环地址', mock.baseURL.startsWith('http://127.0.0.1:'), mock.baseURL)
    const loginUrl = await waitForLoginUrl(host)
    check(
      '宿主在空 HOME 上启动并打印带令牌的登录地址',
      loginUrl.startsWith(baseUrl),
      loginUrl.replace(/token=.*/, 'token=<redacted>'),
    )
    const cookie = await loginCookie(loginUrl)
    check('令牌登录下发会话 cookie', typeof cookie === 'string' && cookie.length > 0)

    // ---- 1. 模型目录：假凭据 + 回环端点让 provider 可路由 ----
    section('1. 模型目录（模型往返的前置）')
    const catalog = await rpc(baseUrl, cookie, 'session/modelCatalog')
    const catalogValue = catalog.body?.result?.ok === true ? catalog.body.result.value : undefined
    check('session/modelCatalog 200 且 ok', catalog.status === 200 && catalog.body?.result?.ok === true, `status ${catalog.status}`)
    check(
      '假 key + 回环 baseURL 让 deepseek-official 可路由',
      Array.isArray(catalogValue?.routableProviders) && catalogValue.routableProviders.includes('deepseek-official'),
      JSON.stringify(catalogValue?.routableProviders),
    )
    check(
      '目录默认 provider/model 非空',
      typeof catalogValue?.default?.provider === 'string' &&
        catalogValue.default.provider.length > 0 &&
        typeof catalogValue?.default?.model === 'string' &&
        catalogValue.default.model.length > 0,
      JSON.stringify(catalogValue?.default),
    )
    check('目录 failures 为空', Array.isArray(catalogValue?.failures) && catalogValue.failures.length === 0)

    const { chromium } = require(playwrightPath())
    browser = await chromium.launch({ env: { ...process.env, TMPDIR: browserTmp }, args: ['--disable-dev-shm-usage'] })
    const context = await browser.newContext({ viewport: { width: 1400, height: 900 }, locale: 'zh-CN' })
    const consoleErrors = []
    const pageErrors = []
    const requestFailures = []
    const badResponses = []
    const page = await context.newPage()
    page.setDefaultTimeout(20000)
    page.on('console', message => {
      if (message.type() === 'error') consoleErrors.push(message.text())
    })
    page.on('pageerror', error => pageErrors.push(String(error)))
    page.on('requestfailed', request => {
      requestFailures.push(`${request.url()} ${request.failure()?.errorText ?? ''}`)
    })
    page.on('response', response => {
      if (response.status() >= 400) badResponses.push(`${response.status()} ${response.url()}`)
    })

    // ---- 2. 首屏 → 工作区 → 会话 ----
    section('2. 首屏、工作区与会话')
    const boot = await page.goto(loginUrl, { waitUntil: 'domcontentloaded' })
    check('首屏 HTTP 200', boot?.status() === 200, `status ${boot?.status()}`)
    const newSession = page.getByRole('button', { name: /新建会话|New session/ })
    await newSession.first().waitFor({ state: 'visible' })
    pass('侧边栏渲染新建会话')
    // 首屏模态（预览版说明 →（空凭据时）开始使用）：有界轮询处理到 dialogs/masks 归零再往下点。
    const bootModals = await settleKnownModals(page, '首屏')
    const handledModals = bootModals.handled.map(entry => `${entry.name}→${entry.action}`).join('，') || '无'
    console.log(`# 首屏模态处理：${handledModals}；收尾 ${describeModalState(bootModals.state)}`)
    check(
      '首屏模态处理完（dialogs=0 且 masks=0，没有遮罩拦后续点击）',
      bootModals.quiet && bootModals.state.dialogs.length === 0 && bootModals.state.masks === 0,
      `处理：${handledModals}；收尾 ${describeModalState(bootModals.state)}`,
    )

    await page.getByRole('button', { name: /添加工作区|Add workspace/ }).first().click()
    await page.getByText(/选择工作区目录|Select workspace directory/).first().waitFor({ state: 'visible' })
    pass('目录选择器打开')
    await page.getByRole('button', { name: /新建文件夹|New folder/ }).first().click()
    await page.getByLabel(/文件夹名称|Folder name/).fill('e2e-chat-workspace')
    await page.getByRole('button', { name: /^创建$|^Create$/ }).first().click()
    await until('新文件夹出现在列表', async () => (await page.getByText('e2e-chat-workspace', { exact: true }).count()) > 0, 15000)
    await page.getByText('e2e-chat-workspace', { exact: true }).first().click()
    await page.getByRole('button', { name: /^打开$|^Open$/ }).first().click()
    const workspaceChip = page.getByRole('button', { name: /选择工作区|Select workspace/ })
    await until(
      '工作区成为当前工作区',
      async () =>
        ((await workspaceChip.first().innerText().catch(() => '')).includes('e2e-chat-workspace') ? true : false),
      20000,
    )
    pass('工作区创建并成为当前工作区', 'e2e-chat-workspace')

    // 工作区真实目录：把 hello.txt 放进去，并让假端点用这个绝对路径发 tool_use。
    const workspaceDirs = []
    ;(function walk(dir) {
      let entries = []
      try {
        entries = fs.readdirSync(dir, { withFileTypes: true })
      } catch {
        return
      }
      for (const entry of entries) {
        if (!entry.isDirectory()) continue
        const full = path.join(dir, entry.name)
        if (entry.name === 'e2e-chat-workspace') workspaceDirs.push(full)
        else if (!entry.name.startsWith('.')) walk(full)
      }
    })(homeDir)
    const workspaceDir = workspaceDirs[0]
    check('在磁盘上找到工作区目录', Boolean(workspaceDir), workspaceDir ?? '未找到')
    const helloPath = path.join(workspaceDir ?? homeDir, 'hello.txt')
    fs.writeFileSync(helloPath, helloContent + '\n')
    mock.configure({ toolFilePath: helloPath })
    check('工作区里预置了 hello.txt', fs.readFileSync(helloPath, 'utf8').includes(helloContent))

    const composer = page.locator('[contenteditable="true"][role="textbox"]').first()
    await composer.waitFor({ state: 'visible' })
    await newSession.last().click()
    await composer.first().waitFor({ state: 'visible' })
    pass('输入区就绪')

    // ---- 3. 真实一轮 prompt ----
    section('3. 浏览器里发一轮 prompt')
    const sendButton = page.getByRole('button', { name: /发送消息|Send message/ })
    check('空输入时发送键禁用', await sendButton.first().isDisabled())
    await composer.first().click()
    await composer.first().type(prompt)
    check('prompt 进入输入区', (await composer.first().innerText()).includes(prompt))
    check('输入后发送键可用', !(await sendButton.first().isDisabled()))

    // 页内采样器：25ms 一拍记录 body.innerText，供「逐块上屏」判定（不依赖 Playwright 往返）。
    await page.evaluate(() => {
      window.__zkSamples = []
      window.__zkTimer = setInterval(() => {
        window.__zkSamples.push(document.body.innerText)
      }, 25)
    })
    const sentAt = mock.requests.length
    await sendButton.first().click()

    const userNode = page.locator('[data-chat-flow-kind="user"]').last()
    await userNode.waitFor({ state: 'visible' })
    check('用户消息上屏', (await userNode.innerText()).includes(prompt), JSON.stringify((await userNode.innerText()).slice(0, 80)))

    const assistantText = page.locator('[data-chat-flow-kind="assistant-step"][data-chat-group-part="response"]').first()
    await assistantText.waitFor({ state: 'visible' })
    await until(
      '助手流式文本开始出现',
      async () => (await assistantText.innerText().catch(() => '')).trim().length > 0,
      30000,
    )

    const toolCall = page.locator('[data-chat-flow-kind="tool-call"] [data-tool="read"]').first()
    await toolCall.waitFor({ state: 'visible', timeout: 30000 })
    // 卡片先以「正在准备调用」上屏，工具参数（文件名）随后才到；一次性取样会在
    // 参数流式到达前读到空文案，所以在同一个卡片上轮询到「文件名已上屏」为止
    // （有界 30s，断言的事实不变：read 卡片的文案里必须有 hello.txt）。
    let toolCardText = ''
    try {
      await until(
        '工具卡片渲染（read）',
        async () => {
          toolCardText = await toolCall.innerText().catch(() => '')
          return toolCardText.includes('hello.txt')
        },
        30000,
      )
    } catch {
      // 超时即按下面这条 check 记失败，不中断后续断言（与改前一致）。
    }
    check('工具卡片渲染（read）', toolCardText.includes('hello.txt'), JSON.stringify(toolCardText.slice(0, 120)))

    // 本轮结束状态：aria-live 宣布「已完成」，turn-tail 出现，输入区恢复可用。
    const turnStatus = page.locator('[data-chat-flow-kind="turn-process"] [role="status"]').first()
    await until(
      '本轮结束状态为已完成',
      async () => (await turnStatus.innerText().catch(() => '')).trim() === '已完成',
      60000,
    )
    pass('本轮结束状态正确', '已完成')
    check('turn-tail 出现（本轮结束 UI）', (await page.locator('[data-turn-tail]').count()) >= 1)
    // 本轮结束后输入区接受新一轮输入：键入文本时发送键重新可用（空输入时它是禁用的）。
    await composer.first().click()
    await composer.first().type('x')
    await until('结束后输入区复原（键入后发送键可用）', async () => !(await sendButton.first().isDisabled()), 20000)
    pass('结束后输入区复原（键入后发送键可用）')
    await composer.first().press('Backspace')
    check(
      '结束后侧边栏不再是「进行中」',
      !/进行中/.test(await page.locator('body').innerText()),
    )

    const collectedRaw = await page.evaluate(() => {
      clearInterval(window.__zkTimer)
      return window.__zkSamples
    })
    collected = Array.isArray(collectedRaw) ? collectedRaw : []

    // 收尾文本与整轮断言
    check(
      '工具卡片状态 ok（真读到了 hello.txt）',
      (await page.locator('[data-tool="read"][data-state="ok"]').count()) >= 1,
    )
    check('助手收尾文本上屏', (await page.locator('body').innerText()).includes(finalText))
    const toolViewTexts = await page
      .locator('[data-chat-flow-kind="tool-call"] [data-tool="read"]')
      .evaluateAll(elements => elements.map(element => element.textContent))
      .catch(() => [])
    check(
      '工具卡片带文件名',
      toolViewTexts.some(text => /hello\.txt/.test(text)),
      JSON.stringify(toolViewTexts.map(text => text.slice(0, 60))),
    )
    await shot(page, '03-chat-turn')

    // ---- 4. 流式与顺序（用页内采样判定）----
    section('4. 流式上屏与顺序')
    const userFirst = collected.findIndex(text => text.includes(prompt))
    const assistantFirst = collected.findIndex(text => text.includes('先看一眼'))
    check('采样里看到用户消息先于助手文本', userFirst >= 0 && assistantFirst >= 0 && userFirst <= assistantFirst, `user@${userFirst} assistant@${assistantFirst}`)

    const prefixes = []
    for (const text of collected) {
      const at = text.indexOf('先看一眼')
      if (at < 0) continue
      const line = text.slice(at).split('\n')[0]
      if (line && firstText.startsWith(line) && !prefixes.includes(line)) prefixes.push(line)
    }
    const growing = prefixes.filter((line, index) =>
      index === 0 ? line.length > 0 : line.length > prefixes[index - 1].length,
    )
    check(
      '助手文本逐块上屏（≥3 个严格变长的前缀快照）',
      growing.length >= 3 && growing[growing.length - 1] === firstText,
      `${growing.length} 个快照：${JSON.stringify(growing.slice(0, 4))}`,
    )
    check(
      '流式期间有进行中状态',
      collected.some(text => /进行中|深度求索中/.test(text)),
    )
    check('结束后采样里出现已完成', collected.some(text => text.includes('已完成')))
    check('助手文本最终与脚本一致', (await assistantText.innerText()).replace(/\s+/g, ' ').trim().includes(firstText))

    // ---- 5. 模型往返证据（假端点一侧）----
    section('5. 模型往返证据')
    const turnRequests = mock.requests.slice(sentAt)
    check('假端点收到了模型请求', turnRequests.length >= 2, `${turnRequests.length} 条`)
    check(
      '所有请求都打到 /v1/messages',
      turnRequests.every(record => record.path === '/v1/messages'),
      JSON.stringify(turnRequests.map(record => record.path)),
    )
    check(
      '所有请求都带测试假 key（没有真实凭据参与）',
      turnRequests.every(record => record.headers['x-api-key'] === fakeKey || record.headers.authorization === `Bearer ${fakeKey}`),
      JSON.stringify(turnRequests.map(record => record.headers['x-api-key'] ?? record.headers.authorization)),
    )
    const agentRequests = turnRequests.filter(record => Array.isArray(record.body?.tools) && record.body.tools.length > 0)
    check('第一条 agent 请求带完整工具表', agentRequests.length >= 1 && agentRequests[0].body.tools.length >= 20, `${agentRequests[0]?.body?.tools?.length ?? 0} 个工具`)
    check(
      '第一条 agent 请求里含 prompt 原文（证明往返真的发出去了）',
      JSON.stringify(agentRequests[0]?.body ?? {}).includes(prompt),
    )
    const toolResultRequests = agentRequests.filter(record => JSON.stringify(record.body.messages ?? '').includes('tool_result'))
    check(
      '工具结果回传给模型（含 hello.txt 真实内容）',
      toolResultRequests.length >= 1 && JSON.stringify(toolResultRequests[0].body.messages).includes(helloContent),
    )
    const titleRequests = turnRequests.filter(record => {
      const system = typeof record.body?.system === 'string' ? record.body.system : JSON.stringify(record.body?.system ?? '')
      return /Create a concise title/i.test(system)
    })
    check('标题生成另有一条模型往返', titleRequests.length >= 1, `${titleRequests.length} 条`)
    await until('侧边栏显示生成的标题', async () => (await page.locator('body').innerText()).includes(titleText), 20000)
    pass('会话标题上屏（标题往返生效）', titleText)

    // ---- 6. 全程健康度 ----
    section('6. 全旅程健康度')
    check('全程无控制台报错', consoleErrors.length === 0, consoleErrors.join(' | ').slice(0, 500))
    check('全程无未捕获页面异常', pageErrors.length === 0, pageErrors.join(' | ').slice(0, 500))
    check('全程无失败请求', requestFailures.length === 0, requestFailures.join(' | ').slice(0, 500))
    check('全程无 4xx/5xx 关键请求', badResponses.length === 0, badResponses.join(' | ').slice(0, 500))

    // 证据落盘（KEEP=1 时保留现场，另存一份 JSON 供报告引用）。
    const evidence = {
      prompt,
      catalog: { routableProviders: catalogValue?.routableProviders, default: catalogValue?.default },
      streamingSnapshots: growing,
      sampleCount: collected.length,
      modelRoundTrips: turnRequests.map(record => ({
        path: record.path,
        model: record.body?.model,
        tools: Array.isArray(record.body?.tools) ? record.body.tools.length : 0,
        messages: Array.isArray(record.body?.messages) ? record.body.messages.length : 0,
        hasToolResult: JSON.stringify(record.body?.messages ?? '').includes('tool_result'),
        hasPrompt: JSON.stringify(record.body ?? {}).includes(prompt),
        keyIsFake: record.headers['x-api-key'] === fakeKey,
      })),
      finalAnswer: finalText,
      turnStatus: '已完成',
    }
    fs.writeFileSync(path.join(runRoot, 'evidence.json'), JSON.stringify(evidence, null, 2))
  } finally {
    if (browser) await browser.close().catch(() => {})
    await mock.close()
    host.child.kill('SIGTERM')
    const timer = setTimeout(() => host.child.kill('SIGKILL'), 5000)
    await host.exited
    clearTimeout(timer)
    if (failures === 0 && process.env.KEEP !== '1') {
      fs.rmSync(runRoot, { recursive: true, force: true })
    } else {
      console.log(`# 现场保留在 ${runRoot}`)
    }
  }

  console.log(`1..${outcomes.length}`)
  if (failures > 0) {
    console.log(`# 失败 ${failures} 项`)
    process.exit(1)
  }
  console.log(`# 全绿 ${outcomes.length} 项`)
}

main().catch(error => {
  console.error(`journey-chat: ${error?.stack ?? error}`)
  process.exit(1)
})