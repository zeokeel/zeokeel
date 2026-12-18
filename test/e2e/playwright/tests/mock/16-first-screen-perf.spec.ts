// 首屏性能（第 12.2 节）：
// 1. 首页累计布局偏移（CLS）< 0.05。第八轮取消工作台（ADR-440）后登录后的首页是 AI 首页：各接口以不同延迟返回
//    （模拟真实网络中的先后顺序），用 PerformanceObserver 收集 layout-shift（不计用户输入后 500ms 内的偏移），数据全部到齐后断言。
//    曾经的缺陷：工作台身份与应用列表返回后 "快速新建" 区块才插入（CLS 0.12–0.14）；AI 首页因此顶部对齐、后到的区块只在下方展开。
// 2. 首屏只下载登录页需要的脚本；登录后 AI 首页用同一份入口脚本，设计器、DSL 编辑器（Monaco）、图表等重型块按需加载。
import type { Page, Request } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

/** 各能力的响应延迟（毫秒）：身份、能力、应用列表、模板、AI 状态依次返回，覆盖 "先显示骨架、后补数据" 的每个阶段。 */
const DELAYS: Array<[RegExp, number]> = [
  [/\/api\/call\/platform\.user\.me$/, 150],
  [/\/api\/capabilities/, 300],
  [/\/api\/call\/platform\.app\.list$/, 500],
  [/\/api\/call\/platform\.ui\.preferences\.get$/, 650],
  [/\/api\/call\/[^/]+\.approval\.list_tasks$/, 800],
  [/\/api\/call\/platform\.template\.list$/, 950],
  [/\/api\/call\/platform\.assistant\.status$/, 1100],
  [/\/api\/call\/platform\.system\.status$/, 1250],
  [/\/api\/call\/platform\.todo\.count$/, 700],
  [/\/api\/call\/platform\.me\.pending$/, 900],
  [/\/api\/call\/platform\.assistant\.conversation\.list$/, 1000],
]

async function slowBackend(page: Page): Promise<void> {
  await page.route(/\/api\/(call|capabilities)/, async (route) => {
    const url = route.request().url().split('?')[0] ?? ''
    const ms = DELAYS.find(([re]) => re.test(url))?.[1] ?? 200
    await new Promise((r) => setTimeout(r, ms))
    await route.fallback()
  })
}

/** 开始收集 layout-shift（在待办条落定后调用，focus 后续数据块是否推动布局）。 */
async function observeCls(page: Page): Promise<void> {
  await page.evaluate(() => {
    const w = window as unknown as { __cls: number; __shifts: Array<{ value: number; nodes: string[] }> }
    w.__cls = 0
    w.__shifts = []
    new PerformanceObserver((list) => {
      for (const e of list.getEntries() as Array<
        PerformanceEntry & { value: number; hadRecentInput: boolean; sources?: Array<{ node?: Node | null }> }
      >) {
        if (e.hadRecentInput) continue
        w.__cls += e.value
        w.__shifts.push({
          value: e.value,
          nodes: (e.sources ?? []).map((s) => {
            const el = s.node instanceof Element ? s.node : s.node?.parentElement
            return el ? `${el.tagName.toLowerCase()}.${[...el.classList].join('.')}` : '?'
          }),
        })
      }
    }).observe({ type: 'layout-shift' })
  })
}

for (const role of ['admin', 'sales1'] as const) {
  test(`AI 首页（${role}）：数据陆续返回时累计布局偏移 < 0.05 @mock`, async ({ page, context, backend, loginAs }) => {
    await installAssistant(backend, context)
    backend.on('platform.ui.preferences.get', () => ({
      preferences: { recent: [{ app: 'crm', env: 'prod', title: '客户关系管理', at: new Date().toISOString() }] },
    }))
    await loginAs(role)
    await page.setViewportSize({ width: 1440, height: 900 })
    await slowBackend(page)
    await page.goto('/')
    await expect(page).toHaveURL(/\/assistant$/)
    // 先等外壳、输入框与待办条落定，再开始统计后续区块（下一步 / 最近）造成的偏移；
    // 用输入框位置直接校验“后到数据不推动输入框”，避免把首次 CSS/外壳装配误差算进回归。
    await expect(page.locator('[data-zk="assistant-empty"]')).toBeVisible()
    await expect(page.locator('[data-zk="home-todo"]:not([data-state="loading"])')).toBeVisible()
    // 字体加载会改变行高/输入框位置；在记录基线前等字体就绪，避免把字体切换误判为数据到达造成的布局偏移。
    await page.evaluate(async () => {
      await document.fonts.ready
    })
    const composerBefore = await page.locator('[data-zk="assistant-composer"]').boundingBox()
    await observeCls(page)
    await expect(page.locator('[data-zk="home-recent"]')).toBeVisible()
    await page.waitForLoadState('networkidle')
    // 最后一个响应之后再等两帧，确保布局已稳定、观察者已收到全部条目
    await page.evaluate(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))))
    const { cls, shifts } = await page.evaluate(() => {
      const w = window as unknown as { __cls: number; __shifts: Array<{ value: number; nodes: string[] }> }
      return { cls: w.__cls, shifts: w.__shifts }
    })
    test.info().annotations.push({ type: 'cls', description: cls.toFixed(4) })
    const composerAfter = await page.locator('[data-zk="assistant-composer"]').boundingBox()
    expect(composerAfter?.y).toBeCloseTo(composerBefore?.y ?? -1, 0)
    expect(cls, `布局偏移：${JSON.stringify(shifts)}`).toBeLessThan(0.05)
  })
}

/** 打开页面并统计下载的脚本字节数（未压缩；静态服务器不做 gzip）。 */
async function scriptBytes(page: Page, open: () => Promise<void>): Promise<{ total: number; files: string[] }> {
  const pending: Array<Promise<[string, number]>> = []
  const onFinished = (req: Request) => {
    if (req.resourceType() !== 'script') return
    pending.push(
      (async (): Promise<[string, number]> => {
        const res = await req.response()
        const body = res ? await res.body().catch(() => Buffer.alloc(0)) : Buffer.alloc(0)
        return [new URL(req.url()).pathname, body.length]
      })(),
    )
  }
  page.on('requestfinished', onFinished)
  await open()
  await page.waitForLoadState('networkidle')
  page.off('requestfinished', onFinished)
  const got = await Promise.all(pending)
  return { total: got.reduce((n, [, b]) => n + b, 0), files: got.map(([f, b]) => `${f} ${b}`) }
}

// 首屏脚本预算（未压缩）：拆分前入口单文件 4.39 MB，拆分后约 1.78 MB。预算留有余量，防止重型依赖被静态引用拉回入口。
const FIRST_SCREEN_BUDGET = 2_000_000
// AI 首页（入口 + AI 工作台模块 + 页面文案）的脚本总量上限：取消工作台前同一页面的实测值，只许减少（ADR-440）。
const AI_HOME_BUDGET = 3_434_184
// 首屏不得出现的重型模块（按需加载的块名）
const HEAVY = /editor\.api|monaco|yaml\.worker|editor\.worker|echarts|xyflow|ModelingPage|DslPage|StudioLayout/
const ENTRY = /^\/assets\/index-[^/]+\.js /

test('首屏：登录页只下载首屏脚本；登录后 AI 首页复用同一入口，重型页面按需加载 @mock', async ({
  page,
  context,
  loginAs,
  backend,
}) => {
  backend.session = undefined
  const login = await scriptBytes(page, async () => {
    await page.goto('/login')
    await expect(page.getByRole('button', { name: /登\s*录/ })).toBeVisible()
  })
  test.info().annotations.push({ type: 'login-js-bytes', description: String(login.total) })
  expect(login.total, `登录页脚本：\n${login.files.join('\n')}`).toBeLessThan(FIRST_SCREEN_BUDGET)
  expect(login.files.filter((f) => HEAVY.test(f))).toEqual([])

  // 取消工作台（ADR-440）：/ 跳到 AI 首页，界面全部在按需模块中；入口脚本与登录页是同一份
  await installAssistant(backend, context)
  await loginAs('admin')
  const home = await scriptBytes(page, async () => {
    await page.goto('/')
    await expect(page).toHaveURL(/\/assistant$/)
    await expect(page.locator('[data-zk="home-todo"]')).toBeVisible()
  })
  test.info().annotations.push({ type: 'ai-home-js-bytes', description: String(home.total) })
  const entry = home.files.filter((f) => ENTRY.test(f))
  expect(entry).toEqual(login.files.filter((f) => ENTRY.test(f)))
  expect(home.files.filter((f) => HEAVY.test(f))).toEqual([])
  expect(home.total, `AI 首页脚本：\n${home.files.join('\n')}`).toBeLessThanOrEqual(AI_HOME_BUDGET)
})
