// 模板库截图生成（第 14.8.1 节、第 19 章 ADR-026）：不是测试用例，是可重复运行的生成脚本。
//
//   cd test/e2e/playwright && ZEOKEEL_E2E_BIN=<zeokeel 二进制> pnpm shots
//
// globalSetup 起一个独立部署（PG 19 容器 + zeokeel serve）；也可用 ZEOKEEL_E2E_BASE_URL 指向已有部署（需要平台管理员
// ZEOKEEL_E2E_ADMIN_USER / ZEOKEEL_E2E_ADMIN_PASSWORD）。SHOTS_ONLY=crm,oa 只生成部分模板。
//
// 每个模板：以 stage: published + testEnv 新建应用 → 测试版写入 samples/ 示例数据（perObject: 1，不补规则生成的记录；示例数据
// 只写入测试版，第 6.20.5 节）→ 以管理员身份把这些记录逐条用正式版的 <obj>.create 写入正式版（引用换成正式版 ID）→ 在正式版按
// 状态机把记录推进到不同状态（需审批的步骤由代审批人批准，部分停在待审批，审批中心才有内容）→ 打开 template.yaml 中每个截图位
// 的 page（相对正式版站点 /a/<app>/）→ 1280×800 PNG 写入被忽略的 web/apps/console/public/template-shots/<name>/（生成物不入库）。
// 页面出现错误页、错误提示、空状态或 "测试版" 标记时报错（截图必须是有内容的正式版业务界面，ADR-026）。
import { mkdirSync, readFileSync, statSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import type { Page } from '@playwright/test'
import { eventually, expect, type Reply, Session, realTest as test } from '../../support/real.ts'

const repoRoot = resolve(fileURLToPath(new URL('../../../../../', import.meta.url)))
const outRoot = join(repoRoot, 'web/apps/console/public/template-shots')
const MAX_BYTES = 200 * 1024
/** 每条记录最多推进的步数：第 i 条示例记录推进 i % (MAX_STEPS + 1) 步，使看板各列都有卡片。 */
const MAX_STEPS = 4
const TEST = { 'ZeoKeel-Env': 'test' }
/** 复制到正式版时不写的系统列（第 5.5.5 节）。 */
const SYSTEM = new Set([
  'id',
  'row_version',
  'created_at',
  'updated_at',
  'created_by',
  'updated_by',
  'owner_id',
  'deleted_at',
])
const BOSS = { username: 'shots_boss', displayName: '王经理', password: 'shots-boss-password-1' }
/** 视为 "退回 / 终止" 的流转（推进时不选）。 */
const NEGATIVE = /reject|lose|lost|cancel|void|withdraw|terminate|reopen|return|revoke|fail|blacklist|back|suspend|hold/

type Rec = Record<string, unknown> & { id: string; row_version: number }
interface Transition {
  name: string
  title?: string
  from: string[]
  to: string
  requiredFields?: string[]
}
interface Prop {
  type?: string | string[]
  format?: string
  oneOf?: Array<{ const: unknown }>
  enum?: unknown[]
  minimum?: number
  items?: Prop
  readOnly?: boolean
  'x-zeokeel-type'?: string
  'x-zeokeel-ref'?: { object: string }
  'x-zeokeel-formula'?: string
  'x-zeokeel-rollup'?: unknown
}
interface ObjectInfo {
  schema: { properties: Record<string, Prop> }
  stateMachine?: { field: string; initial: string; transitions: Transition[] }
}
interface TemplateItem {
  name: string
  title: string
  screenshots: Array<{ file: string; caption: string; page?: string }>
}
interface Task {
  taskId: string
  recordId: string
  status: string
}

const only = (process.env.SHOTS_ONLY ?? '')
  .split(',')
  .map((s) => s.trim())
  .filter(Boolean)
const sleep = (ms: number) => new Promise((ok) => setTimeout(ok, ms))
const today = () => new Intl.DateTimeFormat('en-CA', { timeZone: 'Asia/Shanghai' }).format(new Date())
const PDF = Buffer.from('%PDF-1.4\n1 0 obj<<>>endobj\ntrailer<<>>\n%%EOF\n')

/** 会话的全部调用（含 must / confirmAndCall）在限流（rate_limited）时按 retryAfterMs 等待后重试。 */
function patient(s: Session): Session {
  const call = s.call.bind(s)
  s.call = async (cap, args) => {
    for (let i = 0; ; i++) {
      const r = await call(cap, args)
      if (r.body.code !== 'rate_limited' || i >= 50) return r
      await sleep(Number(r.body.retryAfterMs ?? 200) + 50)
    }
  }
  return s
}

function ok(r: Reply, what: string): Record<string, unknown> {
  expect(r.status, `${what}: ${JSON.stringify(r.body)}`).toBe(200)
  return r.body
}

/** 一个模板应用在某个环境（测试版 / 正式版）中的操作。 */
class EnvApp {
  private uploads = new Map<string, string>()
  /** 记录 ID → 还要推进的步数（第 i 条记录共 i % (MAX_STEPS + 1) 步）。 */
  private left = new Map<string, number>()
  constructor(
    readonly s: Session,
    readonly boss: Session,
    readonly key: string,
    readonly me: string,
    readonly env: 'test' | 'prod',
  ) {}

  /** 调用本环境的能力（默认以管理员身份）；限流（rate_limited）时按 retryAfterMs 等待后重试。 */
  async call(cap: string, args: Record<string, unknown> = {}, as: Session = this.s): Promise<Reply> {
    for (let i = 0; ; i++) {
      const r = await as.ctx.post(`/api/call/${this.key}.${cap}`, {
        data: args,
        headers: this.env === 'test' ? TEST : {},
      })
      const body = (await r.json().catch(() => ({}))) as Record<string, unknown>
      if (body.code !== 'rate_limited' || i >= 50) return { status: r.status(), body }
      await sleep(Number(body.retryAfterMs ?? 200) + 50)
    }
  }

  async records(object: string, limit = 100): Promise<Rec[]> {
    const r = ok(
      await this.call(`${object}.query`, { limit, sort: [{ field: 'created_at', dir: 'asc' }] }),
      `${object}.query`,
    )
    return r.items as Rec[]
  }

  /** 需要确认的能力（第 10.6.3 节）；确认后执行被限流（高风险操作的频率限制）时稍后整体重试。 */
  async confirm(cap: string, args: Record<string, unknown>): Promise<void> {
    for (let i = 0; ; i++) {
      const r = await this.call(cap, args)
      if (r.status === 200) return
      expect(r.status, `${cap}: ${JSON.stringify(r.body)}`).toBe(428)
      const res = await this.s.must('platform.confirmation.decide', { id: r.body.confirmationId, decision: 'approve' })
      if (res.status === 'executed') return
      const limited = (res.error as { code?: string } | undefined)?.code === 'rate_limited'
      expect(limited && i < 30, `${cap}: ${JSON.stringify(res)}`).toBe(true)
      await sleep(2000)
    }
  }

  /** 经理与管理员名下的全部待办（本环境）。 */
  async tasks(): Promise<Array<Task & { as: Session }>> {
    const out: Array<Task & { as: Session }> = []
    for (const as of [this.boss, this.s]) {
      let cursor: string | undefined
      do {
        const args = { status: 'pending', limit: 200, ...(cursor ? { cursor } : {}) }
        const r = await this.call('approval.list_tasks', args, as)
        if (r.status !== 200) break
        out.push(...((r.body.items as Task[]) ?? []).map((t) => ({ ...t, as })))
        cursor = r.body.hasMore ? String(r.body.nextCursor) : undefined
      } while (cursor)
    }
    return out
  }

  /** 按字段类型补一个合理的值（流转的 requiredFields 中记录上还没有的字段）。 */
  async valueFor(object: string, field: string, p: Prop): Promise<unknown> {
    const xt = p['x-zeokeel-type']
    if (xt === 'file' || xt === 'multifile') {
      let id = this.uploads.get(`${object}.${field}`)
      if (!id) {
        const up = ok(
          await this.call('file.upload', {
            object,
            field,
            name: '附件.pdf',
            size: PDF.length,
            mime: 'application/pdf',
            contentBase64: PDF.toString('base64'),
          }),
          'file.upload',
        )
        id = String(up.fileId)
        this.uploads.set(`${object}.${field}`, id)
      }
      return xt === 'multifile' ? [id] : id
    }
    if (xt === 'user') return this.me
    if (p['x-zeokeel-ref']) return (await this.records(p['x-zeokeel-ref'].object, 1))[0]?.id
    if (p.oneOf?.length) return p.oneOf[0]?.const
    if (p.enum?.length) return p.enum[0]
    if (p.format === 'date') return today()
    if (p.format === 'date-time') return new Date().toISOString()
    if (xt === 'money') return '1000.00'
    const t = Array.isArray(p.type) ? p.type.find((x) => x !== 'null') : p.type
    if (t === 'number' || t === 'integer') return Math.max(1, p.minimum ?? 1)
    if (t === 'boolean') return true
    if (t === 'array') return [await this.valueFor(object, field, p.items ?? {})]
    return '按示例流程处理'
  }

  /**
   * 把对象的示例记录推进到不同状态：按层推进（每层所有记录各走一次流转，之后统一等待流程与审批），第 i 条记录走
   * i % (MAX_STEPS + 1) 次流转。流转进入审批时：还要继续走的记录由审批人逐级批准（不计步数），恰好走完的记录停在待审批，
   * 审批中心因此有待办。
   */
  /**
   * plan 为全部记录定好推进步数：第 i 条记录 i % (MAX_STEPS + 1) 步；引用了其他记录的子记录至少推进到与父记录相同的步数，
   * 使跨对象的守卫能满足（如候选人 "确认入职" 要求其 Offer 已接受、合同 "履约完成" 要求款项已收付）。
   */
  async plan(objects: Record<string, ObjectInfo>): Promise<void> {
    for (const name of refOrder(objects)) {
      const info = objects[name]
      if (!info?.stateMachine) continue
      const refs = Object.entries(info.schema.properties)
        .filter(([, p]) => p['x-zeokeel-ref'])
        .map(([f]) => f)
      for (const [i, r] of (await this.records(name)).entries()) {
        let n = i % (MAX_STEPS + 1)
        for (const f of refs) n = Math.max(n, this.left.get(String(r[f] ?? '')) ?? 0)
        this.left.set(r.id, n)
      }
    }
  }

  async advance(object: string, info: ObjectInfo): Promise<void> {
    const sm = info.stateMachine
    if (!sm) return
    const recs = await this.records(object)
    // 每条记录剩余的步数（跨轮次保留：守卫依赖其他对象时，下一轮再推进）
    for (const [i, r] of recs.entries()) if (!this.left.has(r.id)) this.left.set(r.id, i % (MAX_STEPS + 1))
    const left = (id: string) => this.left.get(id) ?? 0
    for (let level = 1; level <= MAX_STEPS; level++) {
      const tasks = await this.tasks()
      const current = new Map((await this.records(object)).map((r) => [r.id, r]))
      let acted = false
      for (const r of recs) {
        const cur = current.get(r.id)
        if (!cur || left(r.id) <= 0 || tasks.some((t) => t.recordId === r.id)) continue
        const state = String(cur[sm.field] ?? '')
        // 原地流转（如 "改派"：assigned → assigned）不推进状态：放在最后（正式版写入时自动化可能已把记录推进一步）
        const usable = sm.transitions
          .filter((t) => t.from.includes(state) || t.from.includes('*'))
          .sort((a, b) => Number(a.to === state) - Number(b.to === state))
        // 只走 "前进" 的流转（驳回、输单、作废等留给真实使用）；记录上缺的必填字段按类型补齐
        for (const t of usable.filter((x) => !NEGATIVE.test(x.name))) {
          const args: Record<string, unknown> = { id: cur.id, row_version: cur.row_version }
          for (const f of t.requiredFields ?? []) {
            const v = cur[f]
            if (v === undefined || v === null || v === '' || (Array.isArray(v) && v.length === 0)) {
              args[f] = await this.valueFor(object, f, info.schema.properties[f] ?? {})
            }
          }
          const res = await this.call(`${object}.${t.name}`, args)
          if (res.status === 200) {
            acted = true
            this.left.set(r.id, left(r.id) - 1)
            break
          }
          console.log(`  ${this.key}.${object}.${t.name}（${state}）未执行：${JSON.stringify(res.body).slice(0, 200)}`)
        }
      }
      if (!acted) break
      await this.settle()
      // 逐级批准还要继续推进的记录（多级审批每轮批一级）
      for (let round = 0; round < 6; round++) {
        const more = (await this.tasks()).filter((t) => left(t.recordId) > 0)
        if (more.length === 0) break
        for (const t of more) {
          const res = await this.call(
            'approval.decide',
            { taskId: t.taskId, decision: 'approve', comment: '同意' },
            t.as,
          )
          if (res.status !== 200) console.log(`  ${this.key} 审批未通过：${JSON.stringify(res.body).slice(0, 200)}`)
        }
        await this.settle()
      }
    }
  }

  /** 等待流程与审批落定（异步执行的流转、自动化、审批任务的生成）。 */
  async settle(): Promise<void> {
    let last = ''
    for (let i = 0; i < 20; i++) {
      await sleep(750)
      const r = await this.call('flow.list', { limit: 50 })
      const items = (r.body.items as Array<{ status: string }> | undefined) ?? []
      const running = items.filter((x) => x.status === 'running' || x.status === 'pending').length
      const sig = `${running}:${(await this.tasks()).length}`
      if (running === 0 && sig === last) return
      last = sig
    }
  }
}

/**
 * 组织：经理 shots_boss 是管理员的直属上级与部门负责人。经理在每个测试版中绑定全部业务角色（成为测试成员），
 * 按上级、部门负责人与角色解析的审批人都是经理（同 test/e2e 的模板主流程用例）；审批中心截图以经理身份打开。
 */
async function ensureOrg(admin: Session, baseURL: string): Promise<{ me: string; bossId: string; boss: Session }> {
  const me = await admin.must('platform.user.me')
  const list = await admin.must('platform.user.list', { query: BOSS.username })
  let bossId = (list.items as Array<{ id: string; username: string }>).find((u) => u.username === BOSS.username)?.id
  if (!bossId) {
    bossId = String((await admin.confirmAndCall('platform.user.create', BOSS)).id)
    const dept = await admin.confirmAndCall('platform.department.create', { name: '综合管理部', leaderId: bossId })
    await admin.confirmAndCall('platform.user.update', {
      id: me.id,
      managerId: bossId,
      departments: [{ id: dept.id, title: '主管' }],
    })
  }
  return { me: String(me.id), bossId, boss: patient(await Session.login(baseURL, BOSS.username, BOSS.password)) }
}

/** 经理在正式版中绑定全部业务角色。 */
async function bindBoss(app: EnvApp, bossId: string): Promise<void> {
  // 应用能力在快照就绪后异步注册：等 role.list 可用
  let r: Reply = { status: 0, body: {} }
  await eventually(`${app.key} 能力已注册（${app.env}）`, 60_000, async () => {
    r = await app.call('role.list', {})
    return r.status === 200
  })
  const roles = r.body.roles as Array<{ name: string }>
  for (const r of roles) {
    if (r.name !== 'admin') await app.confirm('role.bind', { role: r.name, subjectType: 'user', subjectId: bossId })
  }
}

/** 从模板新建已发布并带测试版的应用，返回应用 key（重复运行时丢弃上次的应用；已删除的 key 不能复用，顺延为 <模板>2、<模板>3 …）。 */
async function createApp(admin: Session, tp: TemplateItem): Promise<string> {
  let key = tp.name
  for (let n = 2; ; n++) {
    const got = await admin.call('platform.app.get', { key })
    if (got.status === 404) break
    if (got.body.status !== 'deleted') await admin.must('platform.app.discard', { key }) // ADR-029：无需人工确认
    key = `${tp.name}${n}`
  }
  await admin.confirmAndCall('platform.app.create', {
    key,
    name: tp.title,
    template: tp.name,
    stage: 'published',
    testEnv: true,
  })
  await eventually(`应用 ${key} 与测试版就绪`, 180_000, async () => {
    const r = await admin.call('platform.app.get', { key })
    return r.body.status === 'active' && r.body.testEnvStatus === 'ready'
  })
  return key
}

/** 测试版写入示例数据（只写 samples/）；有跳过的记录时报错（示例数据应全部可写入）。 */
async function seed(app: EnvApp, admin: Session): Promise<void> {
  const job = ok(await admin.call(`${app.key}.testenv.seed`, { perObject: 1 }), 'testenv.seed')
  let result: Record<string, unknown> = {}
  await eventually(`${app.key} 示例数据`, 180_000, async () => {
    const j = await admin.call('platform.job.get', { id: job.jobId })
    if (['failed', 'dead', 'cancelled'].includes(String(j.body.status)))
      throw new Error(`示例数据失败：${JSON.stringify(j.body)}`)
    result = (j.body.result as Record<string, unknown>) ?? {}
    return j.body.status === 'succeeded'
  })
  const skipped = Object.entries((result.skipped as Record<string, number>) ?? {}).filter(([, n]) => n > 0)
  expect(skipped, `${app.key} 示例数据有跳过的记录：${JSON.stringify(result.errors)}`).toEqual([])
}

/** 打开页面、等待数据加载完成；返回首屏中的问题（错误页、错误提示、空状态、空日历、测试版标记），没有问题时为空。 */
async function open(page: Page, url: string): Promise<string[]> {
  await page.goto(url)
  await page.waitForLoadState('networkidle')
  await expect(page.locator('.ant-skeleton')).toHaveCount(0, { timeout: 20_000 })
  await expect(page.locator('.ant-spin-spinning')).toHaveCount(0, { timeout: 20_000 })
  await page.mouse.move(0, 0)
  await page.waitForTimeout(600) // 图表动画
  const inView = (selector: string) =>
    page
      .locator(selector)
      .evaluateAll((els) => els.filter((e) => e.getBoundingClientRect().top < window.innerHeight).length)
  const problems: string[] = []
  if ((await page.getByText('Unexpected Application Error').count()) > 0) problems.push('错误页')
  if ((await page.locator('[data-zk="env-banner"]').count()) > 0 || (await page.getByText('测试版').count()) > 0)
    problems.push('测试版标记')
  const errs = await inView('.ant-result-error, .ant-alert-error, .ant-message-error, [data-state="error"]')
  if (errs > 0) problems.push(`${errs} 个错误提示`)
  const empties = await inView('.ant-empty, [data-state="empty"]')
  if (empties > 0) problems.push(`${empties} 个空状态`)
  // 日历：显示范围内至少有一个事件；仪表盘指标不能是 "—"（没有数据）
  if ((await page.locator('[data-day]').count()) > 0 && (await page.locator('[data-day] button').count()) === 0)
    problems.push('日历中没有事件')
  const blank = await page.locator('[data-widget="metric"] .ant-statistic-content').filter({ hasText: /^—$/ }).count()
  if (blank > 0) problems.push(`${blank} 个指标没有数据`)
  return problems
}

test.describe.configure({ mode: 'serial' })

test('模板库截图 @shots', async ({ baseURL, page }) => {
  test.setTimeout(60 * 60_000)
  const admin = patient(
    await Session.login(
      baseURL ?? '',
      process.env.ZEOKEEL_E2E_ADMIN_USER ?? 'admin',
      process.env.ZEOKEEL_E2E_ADMIN_PASSWORD ?? '',
    ),
  )
  const org = await ensureOrg(admin, baseURL ?? '')
  const all = (await admin.must('platform.template.list')).items as TemplateItem[]
  const tps = all.filter((t) => only.length === 0 || only.includes(t.name))
  expect(tps.length, '没有要生成的模板').toBeGreaterThan(0)
  const errors: string[] = []
  page.on('pageerror', (e) => errors.push(`${page.url()}：${e.message}`))

  const problems: string[] = []
  for (const tp of tps) {
    try {
      await generate(page, admin, org, tp, problems)
    } catch (e) {
      problems.push(`${tp.name}：${e instanceof Error ? e.message : String(e)}`)
    }
  }
  expect(problems, '截图问题').toEqual([])
  expect(errors, '页面脚本错误').toEqual([])
})

/** 生成一个模板的全部截图；内容问题记入 problems（截图照常写出，便于查看）。 */
async function generate(
  page: Page,
  admin: Session,
  org: Awaited<ReturnType<typeof ensureOrg>>,
  tp: TemplateItem,
  problems: string[],
): Promise<void> {
  console.log(`[shots] ${tp.name}：新建应用与示例数据`)
  const key = await createApp(admin, tp)
  const trial = new EnvApp(admin, org.boss, key, org.me, 'test')
  const app = new EnvApp(admin, org.boss, key, org.me, 'prod')
  await bindBoss(app, org.bossId)
  await seed(trial, admin)
  const manifest = ok(await app.call('ui.manifest', {}), 'ui.manifest')
  const objects = manifest.objects as Record<string, ObjectInfo>
  await copyToProd(trial, app, objects)
  await app.settle()
  // 推进两轮：流转守卫常依赖其他对象的状态（如候选人 "确认入职" 要求 Offer 已接受），第一轮推进其他对象后再补走
  await app.plan(objects)
  for (let round = 0; round < 2; round++) {
    for (const [name, info] of Object.entries(objects)) await app.advance(name, info)
  }

  // 截图位以仓库中的 template.yaml 为准（platform.template.list 不返回 page；生成脚本总在仓库中运行）
  const shots = shotPages(tp.name)
  expect(shots.size, `${tp.name}/template.yaml 没有带 page 的截图位`).toBe(tp.screenshots.length)
  for (const [file, p] of shots) {
    let path = p
    if (path.endsWith('/:first')) {
      const object = path.split('/')[1] ?? ''
      const first = (await app.records(object, 1))[0]
      expect(first, `${tp.name}.${object} 没有记录`).toBeTruthy()
      path = path.replace(':first', String(first?.id))
    }
    const url = `/a/${encodeURIComponent(key)}/${path}`
    // 审批中心以审批人（经理）身份打开，其余页面以管理员身份
    await page.context().clearCookies()
    await page.context().addCookies(await (path === 'approvals' ? org.boss : admin).cookies())
    const found = await open(page, url)
    const out = join(outRoot, tp.name, file)
    mkdirSync(dirname(out), { recursive: true })
    await page.screenshot({ path: out, animations: 'disabled', caret: 'hide' })
    const size = statSync(out).size
    console.log(
      `[shots]   ${file} ← ${url}（${Math.round(size / 1024)} KiB）${found.length ? `：${found.join('、')}` : ''}`,
    )
    for (const f of found) problems.push(`${tp.name}/${file}（${url}）：${f}`)
    if (size > MAX_BYTES) problems.push(`${tp.name}/${file}：${size} 字节，超过 200 KiB`)
  }
}

/** 字段引用的对象（ref / multiref）。 */
const refObject = (p: Prop): string | undefined => p['x-zeokeel-ref']?.object ?? p.items?.['x-zeokeel-ref']?.object

/** 对象按引用依赖排序：被引用的对象在前（自引用与环中的引用在写入后补齐）。 */
function refOrder(objects: Record<string, ObjectInfo>): string[] {
  const out: string[] = []
  const state = new Map<string, 'visiting' | 'done'>()
  const visit = (name: string) => {
    const info = objects[name]
    if (state.has(name) || !info) return
    state.set(name, 'visiting')
    for (const p of Object.values(info.schema.properties)) {
      const t = refObject(p)
      if (t && t !== name) visit(t)
    }
    state.set(name, 'done')
    out.push(name)
  }
  for (const name of Object.keys(objects)) visit(name)
  return out
}

/** 引用值（ID 或 {id, title}）→ ID。 */
const refId = (v: unknown): string =>
  typeof v === 'object' && v !== null && 'id' in v ? String((v as { id: unknown }).id) : String(v)

/**
 * 把测试版的示例记录逐条写入正式版（以管理员身份调用正式版的 <obj>.create，与真实录入相同）：按引用依赖与写入顺序，
 * 引用换成正式版记录 ID；附件、计算字段、只读字段、状态字段与系统列不写。引用目标尚未写入（自引用、环）时先不写，最后补齐。
 */
async function copyToProd(from: EnvApp, to: EnvApp, objects: Record<string, ObjectInfo>): Promise<void> {
  const ids = new Map<string, string>()
  const later: Array<{ object: string; id: string; field: string; value: unknown; multi: boolean }> = []
  for (const name of refOrder(objects)) {
    const info = objects[name]
    if (!info) continue
    const smField = info.stateMachine?.field
    let n = 0
    for (const r of await from.records(name, 100)) {
      const args: Record<string, unknown> = {}
      const pending: typeof later = []
      for (const [f, p] of Object.entries(info.schema.properties)) {
        const xt = p['x-zeokeel-type']
        if (f === smField || SYSTEM.has(f) || p.readOnly || p['x-zeokeel-formula'] || p['x-zeokeel-rollup']) continue
        if (xt === 'file' || xt === 'multifile' || xt === 'autonumber') continue
        const v = r[f]
        if (v === undefined || v === null || v === '' || (Array.isArray(v) && v.length === 0)) continue
        if (refObject(p)) {
          const multi = Array.isArray(v)
          const src = (multi ? v : [v]).map(refId)
          const mapped = src.map((x) => ids.get(x))
          if (mapped.every((x) => x !== undefined)) args[f] = multi ? mapped : mapped[0]
          else pending.push({ object: name, id: '', field: f, value: v, multi })
          continue
        }
        args[f] = v
      }
      const created = ok(await to.call(`${name}.create`, args), `正式版 ${name}.create`)
      ids.set(r.id, String(created.id))
      for (const x of pending) later.push({ ...x, id: String(created.id) })
      n++
    }
    console.log(`[shots]   正式版写入 ${name} ${n} 条`)
  }
  for (const x of later) {
    const src = (x.multi ? (x.value as unknown[]) : [x.value]).map(refId)
    const mapped = src.map((v) => ids.get(v)).filter((v): v is string => v !== undefined)
    if (mapped.length === 0) continue
    const cur = (await to.records(x.object, 100)).find((r) => r.id === x.id)
    if (!cur) continue
    ok(
      await to.call(`${x.object}.update`, {
        id: x.id,
        row_version: cur.row_version,
        [x.field]: x.multi ? mapped : mapped[0],
      }),
      `正式版 ${x.object}.update`,
    )
  }
}

/** 读取 template.yaml 中截图位的 page（键为文件名）。只解析 "- {file: …, caption: …, page: …}" 单行写法。 */
function shotPages(name: string): Map<string, string> {
  const src = readFileSync(join(repoRoot, 'dsl/templates', name, 'template.yaml'), 'utf8')
  const out = new Map<string, string>()
  for (const m of src.matchAll(/^\s*-\s*\{\s*file:\s*([^,\s]+)\s*,.*\bpage:\s*([^,}\s]+)\s*\}\s*$/gm)) {
    if (m[1] && m[2]) out.set(m[1], m[2])
  }
  return out
}
