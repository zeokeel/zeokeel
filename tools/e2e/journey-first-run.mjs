// 浏览器端到端旅程：空 HOME 起真实宿主，用真实 Chromium 走完首次使用流程。
//
//   node tools/e2e/journey-first-run.mjs          # 失败即非零退出
//   make e2e-journey                              # 同上，先 make build
//
// 旅程（每一步都断言，任何一条不成立即非零退出）：
//   1. 首屏：令牌登录 → 200 + __DSH_BOOT__；侧边栏/空状态渲染；无控制台报错、无页面异常、
//      无失败请求、无 4xx/5xx 关键请求。
//   1b. 首屏模态：t≈3s 才弹的「预览版说明」与紧随其后的「开始使用」逐一处理（主按钮/关闭/Esc），
//      有界轮询到 dialogs==0 && masks==0 才继续——两个模态的遮罩全屏且 pointer-events:auto，
//      一次性 count() 取样会漏掉它们并把后续点击全部拦死（发布门槛曾因此必红）。
//   2. 工作区：在目录选择器里新建文件夹并打开 → 成为工作区，输入区出现。
//   3. 新建会话 + 输入 prompt：composer 是 contenteditable[role=textbox]；空文本时发送键禁用，
//      输入后可用且文本进得去。空 HOME 无凭据（session/modelCatalog.routableProviders 为空），
//      所以只断言 UI 就绪、不发真实请求——模型缺失的提示与目录事实一致。
//   4. 远程登录面（匿名）：/pairing/client.js 200 + text/javascript + mountPairing；
//      /?login=qr 200 + <dsh-device-pairing> + ./pairing/client.js，且在浏览器里升级成真实元素；
//      匿名 / 是 Remote 自己的 401 文档。
//   5. 交付路由（ui-deliverables）：/api/present.host 200 且形状合规；
//      /api/changes.summary 缺坐标 400、未知会话 404；无 cookie 时 401。
//   6. 插件页：pluginManager/listPlugins 与 pluginInventory/list 都 200 且 ok:true，
//      页面渲染出内置插件配置/实验性插件/带 data:URL 图标的包卡片；刷新会重新拉取；
//      页面里不出现「包元信息错误」（图标缺陷回归位）。
//   7. 设置页：账号菜单 → 设置，渲染各分区与版本；远程连接分区显示本机登录链接与配对申请。
//
// 环境变量：
//   ZEOKEEL_BIN               宿主可执行文件（默认 <repo>/.local/bin/zeokeel）
//   PLAYWRIGHT                playwright 包目录（默认 /root/.cache/zeokeel-scratch/pw/node_modules/playwright）
//   PLAYWRIGHT_BROWSERS_PATH  浏览器目录（默认 /root/.cache/zeokeel-scratch/pw/browsers）
//   ZEOKEEL_E2E_TMP           临时根目录（默认 <repo>/.local/e2e）
//   ZEOKEEL_E2E_PORT          指定端口（默认自动挑空闲端口）
//   KEEP=1                    保留临时 HOME 与截图
//   （TMPDIR 会被重定向到本次运行目录：/tmp 是常被占满的小 tmpfs，Chromium 起不来）
import { spawn } from 'node:child_process'
import net from 'node:net'
import fs from 'node:fs'
import path from 'node:path'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'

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
const runRoot = path.join(tmpRoot, `run-${stamp}`)
const homeDir = path.join(runRoot, 'home')
const shotsDir = path.join(runRoot, 'shots')
const binPath = path.resolve(
  repoRoot,
  process.env.ZEOKEEL_BIN ?? path.join('.local', 'bin', 'zeokeel'),
)

// 浏览器目录的缺省值：本机把 playwright 装在外置缓存里，显式给一个默认省得每次 export。
for (const candidate of [
  path.join(repoRoot, '.local', 'pw', 'browsers'),
  '/root/.cache/zeokeel-scratch/pw/browsers',
]) {
  if (!process.env.PLAYWRIGHT_BROWSERS_PATH && fs.existsSync(candidate)) {
    process.env.PLAYWRIGHT_BROWSERS_PATH = candidate
    break
  }
}

// /tmp 是常被占满的 5.8G tmpfs（HANDOFF §4），Chromium 的临时 profile 放不下就会
// 直接起不来。把本进程与浏览器的 TMPDIR 都钉到本次运行目录（在仓库盘上）。
const browserTmp = path.join(runRoot, 'tmp')
process.env.TMPDIR = browserTmp

function playwrightPath() {
  const configured = process.env.PLAYWRIGHT
  const candidates = [
    configured,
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
  fatal(
    '找不到 playwright：设置 PLAYWRIGHT=<playwright 包目录>（当前候选：' +
      candidates.join(', ') +
      '）',
  )
}

function fatal(message) {
  console.error(`journey: ${message}`)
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

// 等待一个条件，超时即抛错（每一步都有明确超时，避免挂死）。
async function until(what, probe, timeoutMs = 20000, intervalMs = 200) {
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
// 首屏会先后弹两个产品模态：「预览版说明」（主按钮「继续」）与「开始使用」（登录 / 添加 API Key
// 提示，只能关闭）。两者的遮罩都是全屏且 pointer-events:auto，会把后续所有点击拦掉；而它们出现的
// 时刻（实测 t≈3s，晚于首屏断言）本身不确定，所以不能用一次性 count() 取样 + 固定 sleep，
// 必须「出现就处理、轮询到 dialogs 与 masks 都为 0 才继续」。
//
// 产品模态的 DOM（client-ui-primitives 的 Modal，portal 到 body）：
//   div[role=presentation] > div[aria-hidden=true].mask + div[role=dialog][aria-modal=true].dialog
// 只处理下面这张表里的已知模态：目录选择器、设置页等也是 role=dialog，不能被误关。

const MODAL_DIALOG = '[role="dialog"][aria-modal="true"]'
const MODAL_MASK = '[role="presentation"]:has(> [role="dialog"][aria-modal="true"]) > [aria-hidden="true"]'

// 已知模态：标题（中/英）、主按钮、关闭按钮。primary 为 null 表示只能关（不替用户配置凭据）。
const KNOWN_MODALS = [
  { name: '预览版说明', title: /预览版说明|Preview Notice/, primary: /^继续$|^Continue$/, close: /^关闭$|^Close$/ },
  { name: '开始使用', title: /^开始使用$|^Get started$/, primary: null, close: /^关闭$|^Close$/ },
]

// 读一次模态状态：对话框（最上层在最后）与遮罩数。两者都为 0 才算「没有模态」。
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

// 最上层（DOM 最后）的对话框若属于已知模态，返回它的定义；否则 null（非已知模态一律不碰）。
function knownTopModal(state) {
  const top = state.dialogs.at(-1)
  if (top === undefined) return null
  return KNOWN_MODALS.find(modal => modal.title.test(top.title)) ?? null
}

// 在最上层对话框里按可访问名点按钮；找不到/禁用/点击失败都返回 false（交给 Esc 兜底）。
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

// 有界轮询处理首屏已知模态（主按钮 → 关闭按钮 → Esc），直到「安静」为止。
//
// 为什么不能一见空就收工：模态是链式弹出的——「预览版说明」点掉后约 0.2–0.4s 才弹「开始使用」，
// 中间有一小段 dialogs/masks 全为空。所以要求「连续 quietMs 内每次采样都是 dialogs=0 且 masks=0」
// 才算处理完；期间出现的每个已知模态都记进 handled（调用方据此断言"真的弹过且关掉了"）。
// 超时抛错（模态关不掉是产品问题，不该被脚本吞掉）；非已知模态（目录选择器等）不碰，立即返回。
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
      // 同一个模态刚点过主按钮就还在（例如「继续」要先落盘确认状态）：只轮询，不重复点、也不 Esc。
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

// 断言当下没有已知模态、也没有遮罩挡着（后续点击的前置条件）。
async function assertNoKnownModals(page) {
  const state = await modalState(page)
  return { ok: state.dialogs.length === 0 && state.masks === 0, detail: describeModalState(state) }
}

// ---------- 宿主进程 ----------

function startHost(port) {
  const child = spawn(binPath, ['web', '--port', String(port), '--no-open'], {
    cwd: repoRoot,
    env: {
      ...process.env,
      HOME: homeDir,
      TMPDIR: browserTmp,
      XDG_CACHE_HOME: path.join(homeDir, '.cache'),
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

// ---------- HTTP 辅助（Node fetch，带/不带会话 cookie） ----------

async function loginCookie(loginUrl) {
  const response = await fetch(loginUrl, { redirect: 'manual' })
  if (response.status !== 303) {
    throw new Error(`令牌登录应 303，实际 ${response.status}`)
  }
  const setCookie = response.headers.getSetCookie?.() ?? []
  const raw = setCookie.length > 0 ? setCookie[0] : response.headers.get('set-cookie')
  if (!raw) throw new Error('令牌登录没有下发会话 cookie')
  return raw.split(';')[0]
}

async function get(url, cookie) {
  const response = await fetch(url, cookie ? { headers: { cookie } } : {})
  const text = await response.text()
  return { status: response.status, type: response.headers.get('content-type') ?? '', text }
}

// 一条 Remote 一元调用（`POST /api/<namespace>/<method>`，信封见 client/connection）。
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
  if (!fs.existsSync(binPath)) {
    fatal(`找不到宿主可执行文件 ${binPath}；先 make build，或用 ZEOKEEL_BIN 指定`)
  }
  fs.mkdirSync(homeDir, { recursive: true })
  fs.mkdirSync(browserTmp, { recursive: true })
  fs.mkdirSync(shotsDir, { recursive: true })

  const port = Number(process.env.ZEOKEEL_E2E_PORT ?? (await freePort()))
  const host = startHost(port)
  const baseUrl = `http://127.0.0.1:${port}`
  let browser
  const shot = async (page, name) => {
    if (!page) return
    try {
      await page.screenshot({ path: path.join(shotsDir, `${name}.png`), fullPage: false })
    } catch {
      // 截图只是证据，不影响结论
    }
  }

  try {
    section('0. 启动')
    const loginUrl = await waitForLoginUrl(host)
    check('宿主在空 HOME 上启动并打印带令牌的登录地址', loginUrl.startsWith(baseUrl), loginUrl.replace(/token=.*/, 'token=<redacted>'))
    const cookie = await loginCookie(loginUrl)
    check('令牌登录下发会话 cookie', typeof cookie === 'string' && cookie.length > 0)

    const { chromium } = require(playwrightPath())
    browser = await chromium.launch({
      env: { ...process.env, TMPDIR: browserTmp },
      args: ['--disable-dev-shm-usage'],
    })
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

    // ---- 1. 首屏 ----
    section('1. 首屏')
    const boot = await page.goto(loginUrl, { waitUntil: 'domcontentloaded' })
    check('首屏 HTTP 200', boot?.status() === 200, `status ${boot?.status()}`)
    const html = await page.content()
    check('首屏带 __DSH_BOOT__ 注入', html.includes('__DSH_BOOT__'))
    const newSession = page.getByRole('button', { name: /新建会话|New session/ })
    await newSession.first().waitFor({ state: 'visible' })
    check('侧边栏渲染新建会话', (await newSession.count()) >= 1)
    check('侧边栏渲染插件入口', (await page.getByRole('button', { name: /^插件$|^Plugins$/ }).count()) >= 1)
    check(
      '空状态提示选择工作区',
      (await page.getByText(/选择一个工作区开始|Select a workspace to start/).count()) >= 1,
    )
    check('首屏标题是产品名', (await page.title()).includes('DeepSeek Harness'), await page.title())
    await shot(page, '01-boot')
    const bootConsoleErrors = consoleErrors.length
    check('首屏无控制台报错', bootConsoleErrors === 0, consoleErrors.join(' | ').slice(0, 400))

    // ---- 1b. 首屏已知模态（预览版说明 → 开始使用）----
    // 两个模态的遮罩是全屏 pointer-events:auto：不处理掉，后续任何点击都会被拦。
    section('1b. 首屏已知模态')
    const bootModals = await settleKnownModals(page, '首屏')
    const handledModals = bootModals.handled.map(entry => entry.name)
    const handledDetail = bootModals.handled.map(entry => `${entry.name}→${entry.action}`).join('，') || '无'
    console.log(`# 首屏模态处理：${handledDetail}；收尾 ${describeModalState(bootModals.state)}`)
    check(
      '首屏弹出「预览版说明」模态并关闭',
      handledModals.includes('预览版说明') && bootModals.state.dialogs.length === 0 && bootModals.state.masks === 0,
      handledDetail,
    )
    check(
      '首屏弹出「开始使用」模态并关闭',
      handledModals.includes('开始使用') && bootModals.state.dialogs.length === 0 && bootModals.state.masks === 0,
      handledDetail,
    )
    check(
      '首屏模态收尾后没有残留对话框与遮罩',
      bootModals.quiet && bootModals.state.dialogs.length === 0 && bootModals.state.masks === 0,
      describeModalState(bootModals.state),
    )

    // ---- 2. 工作区 ----
    section('2. 工作区（目录选择器）')
    // 点击的前置条件：已知模态都不在场（万一又冒出来，这里会重新处理并断言）。
    const beforeWorkspace = await settleKnownModals(page, '进入工作区之前', { timeoutMs: 10000, quietMs: 500 })
    check(
      '进入工作区步骤前没有模态遮挡',
      beforeWorkspace.state.dialogs.length === 0 && beforeWorkspace.state.masks === 0,
      describeModalState(beforeWorkspace.state),
    )
    await page.getByRole('button', { name: /添加工作区|Add workspace/ }).first().click()
    const picker = page.getByText(/选择工作区目录|Select workspace directory/)
    await picker.first().waitFor({ state: 'visible' })
    pass('目录选择器打开')
    await page.getByRole('button', { name: /新建文件夹|New folder/ }).first().click()
    const folderName = page.getByLabel(/文件夹名称|Folder name/)
    await folderName.waitFor({ state: 'visible' })
    await folderName.fill('e2e-workspace')
    await page.getByRole('button', { name: /^创建$|^Create$/ }).first().click()
    await until(
      '新文件夹出现在列表',
      async () => (await page.getByText('e2e-workspace', { exact: true }).count()) > 0,
      15000,
    )
    pass('新建文件夹进入列表', 'e2e-workspace')
    await page.getByText('e2e-workspace', { exact: true }).first().click()
    await page.getByRole('button', { name: /^打开$|^Open$/ }).first().click()
    const workspaceChip = page.getByRole('button', { name: /选择工作区|Select workspace/ })
    await until(
      '工作区成为当前工作区',
      async () => ((await workspaceChip.first().innerText().catch(() => '')).includes('e2e-workspace') ? true : false),
      20000,
    )
    pass('工作区创建并成为当前工作区', 'e2e-workspace')
    const composer = page.locator('[contenteditable="true"][role="textbox"]')
    await composer.first().waitFor({ state: 'visible' })
    check(
      '输入区就绪（placeholder 文案）',
      /描述你想要构建的内容|Describe what you want to build/.test(
        (await composer.first().getAttribute('aria-label')) ?? '',
      ),
    )

    // ---- 3. 新建会话 + prompt ----
    section('3. 新建会话与 prompt 输入')
    await newSession.last().click()
    await composer.first().waitFor({ state: 'visible' })
    const sendButton = page.getByRole('button', { name: /发送消息|Send message/ })
    check('空输入时发送键禁用', await sendButton.first().isDisabled())
    const prompt = '端到端回归：请回复 OK'
    await composer.first().click()
    await composer.first().type(prompt)
    const typed = await composer.first().innerText()
    check('prompt 进入输入区', typed.includes(prompt), JSON.stringify(typed.slice(0, 60)))
    check('输入后发送键可用', !(await sendButton.first().isDisabled()))
    check(
      '未配置模型时显示选择模型提示',
      (await page.getByRole('button', { name: /请选择模型|Choose a model/ }).count()) >= 1,
    )
    const catalog = await rpc(baseUrl, cookie, 'session/modelCatalog')
    const routable = catalog.body?.result?.ok === true ? catalog.body.result.value.routableProviders : null
    check(
      '空 HOME 的模型目录没有可路由提供方（因此不发真实请求）',
      Array.isArray(routable) && routable.length === 0,
      JSON.stringify(routable),
    )
    check(
      '模型目录形状合规',
      catalog.status === 200 &&
        typeof catalog.body?.result?.value?.default?.provider === 'string' &&
        Array.isArray(catalog.body?.result?.value?.groups) &&
        Array.isArray(catalog.body?.result?.value?.failures),
    )
    await shot(page, '03-session')

    // ---- 4. 远程登录面（匿名） ----
    section('4. 远程登录面')
    const pairing = await get(`${baseUrl}/pairing/client.js`)
    check('GET /pairing/client.js 200', pairing.status === 200, `status ${pairing.status}`)
    check(
      '/pairing/client.js 是 JS',
      pairing.type.startsWith('text/javascript'),
      pairing.type,
    )
    check('/pairing/client.js 定义 mountPairing', pairing.text.includes('function mountPairing('))
    check('/pairing/client.js 注册自定义元素', pairing.text.includes('customElements.define'))

    const qrPage = await get(`${baseUrl}/?login=qr`)
    check('匿名 GET /?login=qr 200', qrPage.status === 200, `status ${qrPage.status}`)
    check('qr 页是 HTML', qrPage.type.includes('text/html'), qrPage.type)
    check('qr 页带 <dsh-device-pairing>', qrPage.text.includes('<dsh-device-pairing'))
    check('qr 页加载 ./pairing/client.js', qrPage.text.includes('./pairing/client.js'))

    const anonymousRoot = await get(`${baseUrl}/`)
    check('匿名 GET / 是 401 文档', anonymousRoot.status === 401, `status ${anonymousRoot.status}`)
    check(
      '匿名 401 文档是 Remote 自己的连接页',
      !anonymousRoot.text.includes('__DSH_BOOT__') && anonymousRoot.text.includes('id="title"'),
    )

    // 浏览器里再走一遍：二维码面必须把自定义元素升级成真实内容。
    const qrContext = await browser.newContext({ viewport: { width: 900, height: 800 }, locale: 'zh-CN' })
    const qrPageObject = await qrContext.newPage()
    const qrErrors = []
    const qrBad = []
    qrPageObject.on('console', message => {
      if (message.type() === 'error') qrErrors.push(message.text())
    })
    qrPageObject.on('pageerror', error => qrErrors.push(String(error)))
    qrPageObject.on('response', response => {
      if (response.status() >= 400) qrBad.push(`${response.status()} ${response.url()}`)
    })
    await qrPageObject.goto(`${baseUrl}/?login=qr`, { waitUntil: 'domcontentloaded' })
    const pairingElement = qrPageObject.locator('dsh-device-pairing').first()
    await pairingElement.waitFor({ state: 'attached' })
    const pairingText = (await pairingElement.innerText().catch(() => '')).trim()
    check('二维码面在浏览器里渲染出内容', pairingText.length > 0, JSON.stringify(pairingText.slice(0, 60)))
    check('二维码面无控制台报错', qrErrors.length === 0, qrErrors.join(' | ').slice(0, 300))
    check('二维码面无 4xx/5xx 请求', qrBad.length === 0, qrBad.join(' | ').slice(0, 300))
    await shot(qrPageObject, '04-qr-login')
    await qrContext.close()

    // ---- 5. 交付路由 ----
    section('5. ui-deliverables 路由')
    const presentHost = await get(`${baseUrl}/api/present.host`, cookie)
    check('GET /api/present.host 200', presentHost.status === 200, `status ${presentHost.status}`)
    let presentedHost
    try {
      presentedHost = JSON.parse(presentHost.text)
    } catch {
      presentedHost = undefined
    }
    check(
      '/api/present.host 形状合规（name/available/fileManager）',
      typeof presentedHost?.name === 'string' &&
        presentedHost.name.length > 0 &&
        typeof presentedHost.available === 'boolean' &&
        (presentedHost.fileManager === null ||
          ['finder', 'explorer', 'directory'].includes(presentedHost.fileManager)),
      presentHost.text.slice(0, 120),
    )
    const noCoords = await get(`${baseUrl}/api/changes.summary`, cookie)
    check('GET /api/changes.summary 缺坐标 400', noCoords.status === 400, `status ${noCoords.status}`)
    check(
      '缺坐标的回答是 DSH 文案',
      noCoords.text === 'Invalid change summary coordinates.',
      JSON.stringify(noCoords.text.slice(0, 80)),
    )
    const unknownSession = await get(`${baseUrl}/api/changes.summary?sessionId=e2e-missing&seq=1`, cookie)
    check(
      'GET /api/changes.summary 未知会话 404',
      unknownSession.status === 404 && unknownSession.text === 'Change summary unavailable.',
      `status ${unknownSession.status} ${JSON.stringify(unknownSession.text.slice(0, 60))}`,
    )
    const anonymousPresent = await get(`${baseUrl}/api/present.host`)
    check('未登录 GET /api/present.host 401', anonymousPresent.status === 401, `status ${anonymousPresent.status}`)

    // ---- 6. 插件页 ----
    section('6. 插件页')
    const rpcCalls = []
    page.on('response', async response => {
      const url = response.url()
      for (const method of ['pluginManager/listPlugins', 'pluginInventory/list']) {
        if (url.includes(`/api/${method}`)) {
          let body
          try {
            body = JSON.parse(await response.text())
          } catch {
            body = undefined
          }
          rpcCalls.push({ method, status: response.status(), body })
        }
      }
    })
    await page.getByRole('button', { name: /^插件$|^Plugins$/ }).first().click()
    await page.getByText(/内置插件配置|Built-in plugin configuration/).first().waitFor({ state: 'visible' })
    pass('插件页渲染内置插件配置')
    check('插件页渲染实验性插件分区', (await page.getByText(/实验性插件|Experimental plugins/).count()) >= 1)
    const listPlugins = await until(
      'pluginManager/listPlugins 返回',
      () => rpcCalls.find(call => call.method === 'pluginManager/listPlugins'),
      20000,
    )
    const inventory = await until(
      'pluginInventory/list 返回',
      () => rpcCalls.find(call => call.method === 'pluginInventory/list'),
      20000,
    )
    check(
      'pluginManager/listPlugins 200 且 ok',
      listPlugins.status === 200 && listPlugins.body?.result?.ok === true,
      `status ${listPlugins.status}`,
    )
    const pluginRows = listPlugins.body?.result?.value
    check(
      'listPlugins 返回插件行数组',
      Array.isArray(pluginRows) &&
        pluginRows.length > 0 &&
        pluginRows.every(row => typeof row.entryId === 'string' && typeof row.moduleName === 'string'),
      `${Array.isArray(pluginRows) ? pluginRows.length : 'n/a'} 行`,
    )
    check(
      'pluginInventory/list 200 且 entries 非空',
      inventory.status === 200 &&
        inventory.body?.result?.ok === true &&
        Array.isArray(inventory.body.result.value?.entries) &&
        inventory.body.result.value.entries.length > 0,
      `${inventory.body?.result?.value?.entries?.length ?? 'n/a'} 条`,
    )
    const directPlugins = await rpc(baseUrl, cookie, 'pluginManager/listPlugins')
    check(
      '直呼 /api/pluginManager/listPlugins 形状合规',
      directPlugins.status === 200 &&
        directPlugins.body?.result?.ok === true &&
        Array.isArray(directPlugins.body.result.value) &&
        directPlugins.body.result.value.some(row => row.fiberPhase === 'active'),
    )
    const directInventory = await rpc(baseUrl, cookie, 'pluginInventory/list')
    check(
      '直呼 /api/pluginInventory/list 形状合规',
      directInventory.status === 200 &&
        directInventory.body?.result?.ok === true &&
        Array.isArray(directInventory.body?.result?.value?.entries),
    )
    const pluginText = await page.locator('body').innerText()
    check(
      '插件页渲染元信息标题与简介',
      /连接器|Connectors/.test(pluginText) && /实验性|Experimental/.test(pluginText),
    )
    check(
      '插件页不出现包元信息错误',
      !/包元信息错误|Plugin metadata for/.test(pluginText),
      pluginText.match(/(包元信息错误|Plugin metadata for)[^\n]{0,120}/)?.[0] ?? '',
    )
    const iconSources = await page.evaluate(() =>
      [...document.querySelectorAll('img')].map(image => image.getAttribute('src') ?? ''),
    )
    check(
      '插件卡片图标以 data: URL 渲染',
      iconSources.some(source => source.startsWith('data:image/svg+xml;base64,')),
      `${iconSources.length} 张图`,
    )
    await shot(page, '06-plugins')
    const listCallsBeforeRefresh = rpcCalls.filter(call => call.method === 'pluginManager/listPlugins').length
    await page.getByRole('button', { name: /^刷新$|^Refresh$/ }).first().click()
    await until(
      '刷新重新拉取 listPlugins',
      () =>
        rpcCalls.filter(call => call.method === 'pluginManager/listPlugins').length >
        listCallsBeforeRefresh,
      20000,
    )
    pass('刷新重新拉取插件列表')

    // ---- 7. 设置页 ----
    section('7. 设置页')
    await page.getByRole('button', { name: /账号菜单|Account menu/ }).first().click()
    await page.getByText(/^设置$|^Settings$/).last().click()
    await page.getByText(/通用设置|General/).first().waitFor({ state: 'visible' })
    pass('设置页打开')
    const settingsText = await page.locator('body').innerText()
    for (const tab of [/模型|Models/, /插件管理|Plugin management/, /Agent 预设|Agent presets/, /远程连接|Remote connection/]) {
      check(`设置页有分区 ${tab}`, tab.test(settingsText))
    }
    check('设置页显示版本 0.2.3-alpha.3', settingsText.includes('0.2.3-alpha.3'))
    await page.getByText(/^远程连接$|^Remote connection$/).last().click()
    await until(
      '远程连接分区渲染登录链接',
      async () => {
        const text = await page.locator('body').innerText()
        return /token=[A-Za-z0-9_-]{8,}/.test(text) && /配对申请|Pairing request/.test(text)
      },
      20000,
    )
    pass('远程连接分区显示登录链接与配对申请')
    await shot(page, '07-settings')
    const closeSettings = page.getByRole('button', { name: /^关闭$|^Close$/ })
    if ((await closeSettings.count()) > 0) {
      await closeSettings.last().click()
      // 关设置页也走有界轮询：等到遮罩（若有）真的消失，而不是固定 sleep 一下就当关好了。
      await until(
        '设置页关闭后没有遮挡遮罩',
        async () => (await assertNoKnownModals(page)).ok,
        15000,
        100,
      )
    }

    // ---- 8. 全旅程无错误 ----
    section('8. 全旅程健康度')
    check('全程无控制台报错', consoleErrors.length === 0, consoleErrors.join(' | ').slice(0, 600))
    check('全程无未捕获页面异常', pageErrors.length === 0, pageErrors.join(' | ').slice(0, 600))
    check('全程无失败请求', requestFailures.length === 0, requestFailures.join(' | ').slice(0, 600))
    check('全程无 4xx/5xx 关键请求', badResponses.length === 0, badResponses.join(' | ').slice(0, 600))
  } finally {
    if (browser) await browser.close().catch(() => {})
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
  console.error(`journey: ${error?.stack ?? error}`)
  process.exit(1)
})