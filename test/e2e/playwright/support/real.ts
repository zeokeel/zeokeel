// real 项目的 fixture 与辅助：baseURL 在 globalSetup 之后才确定（ZEOKEEL_E2E_BASE_URL），这里运行时读取；
// 没有真实后端时整组跳过。界面尚未提供入口的准备步骤（建用户、绑定角色、登记 OAuth 客户端）经 HTTP 能力或 SQL 完成。
import { type APIRequestContext, type Page, request as pwRequest } from '@playwright/test'
import { expect, test } from './fixtures.ts'
import { psql } from './global-setup.ts'

export { expect }

export const PASSWORDS = {
  sales1: 'e2e-sales1-password',
  sales2: 'e2e-sales2-password',
  manager1: 'e2e-manager1-password',
} as const

export type Reply = { status: number; body: Record<string, unknown> }

const sleep = (ms: number) => new Promise((ok) => setTimeout(ok, ms))

/** 一个用户的 HTTP 会话（BFF Cookie；非 GET 请求带 Origin 通过 CSRF 校验）。 */
export class Session {
  private constructor(
    readonly ctx: APIRequestContext,
    readonly username: string,
  ) {}

  static async login(baseURL: string, username: string, password: string): Promise<Session> {
    const ctx = await pwRequest.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
    const r = await ctx.post('/auth/login', { data: { username, password } })
    expect(r.status(), `登录 ${username}：${await r.text()}`).toBe(200)
    return new Session(ctx, username)
  }

  /**
   * 调用能力。限流（429 rate_limited，第 8.12 节：每用户写 5 次/秒、突发 2 倍）时按 retryAfterMs 等待后重试：
   * 用例的准备步骤经 HTTP 连续调用，前一个用例的清理与后一个用例的准备会叠加成突发（客户端按规格退避）。
   */
  async call(capability: string, args: Record<string, unknown> = {}): Promise<Reply> {
    for (let i = 0; ; i++) {
      const r = await this.ctx.post(`/api/call/${capability}`, { data: args })
      const text = await r.text()
      let body: Record<string, unknown> = {}
      try {
        body = text ? (JSON.parse(text) as Record<string, unknown>) : {}
      } catch {
        body = { _raw: text }
      }
      if (r.status() !== 429 || body.code !== 'rate_limited' || i >= 50) return { status: r.status(), body }
      await sleep(Number(body.retryAfterMs ?? 200) + 50)
    }
  }

  async must(capability: string, args: Record<string, unknown> = {}): Promise<Record<string, unknown>> {
    const r = await this.call(capability, args)
    expect(r.status, `${capability}: ${JSON.stringify(r.body)}`).toBe(200)
    return r.body
  }

  /** Confirm = human 的能力：428 后由本人确认（第 10.6.3 节），返回执行结果。 */
  async confirmAndCall(capability: string, args: Record<string, unknown> = {}): Promise<Record<string, unknown>> {
    for (let i = 0; ; i++) {
      const r = await this.call(capability, args)
      if (r.status === 200) return r.body
      expect(r.status, `${capability}: ${JSON.stringify(r.body)}`).toBe(428)
      const res = await this.must('platform.confirmation.decide', { id: r.body.confirmationId, decision: 'approve' })
      // 确认后的执行同样受限流约束：被限流时确认记录为 failed，稍后整体重新发起（新的确认）
      const limited = (res.error as { code?: string } | undefined)?.code === 'rate_limited'
      if (res.status === 'failed' && limited && i < 30) {
        await sleep(1000)
        continue
      }
      expect(res.status, JSON.stringify(res)).toBe('executed')
      return (res.result ?? {}) as Record<string, unknown>
    }
  }

  async cookies(): Promise<Parameters<import('@playwright/test').BrowserContext['addCookies']>[0]> {
    return (await this.ctx.storageState()).cookies
  }

  async dispose(): Promise<void> {
    await this.ctx.dispose()
  }
}

export async function eventually(what: string, timeoutMs: number, fn: () => Promise<boolean>): Promise<void> {
  await expect.poll(fn, { message: what, timeout: timeoutMs, intervals: [200, 500, 1000] }).toBe(true)
}

/**
 * 在已展开的 antd Select 下拉里选一项。选项在 rc-virtual-list 的缓冲区里（DOM 中但在滚动区外，例如选中值在列表
 * 中部时前面的选项）时，Playwright 的自动滚动会触发虚拟列表重渲染（outside of the viewport / detached）；
 * 这里取最后（新展开）的下拉，等目标选项挂载后直接触发它的 click。
 */
export async function pickOption(page: Page, label: string | RegExp): Promise<void> {
  const option = page
    .locator('.ant-select-dropdown:not(.ant-select-dropdown-hidden)')
    .last()
    .locator('.ant-select-item-option')
    .filter({ hasText: label })
    .first()
  await option.waitFor({ state: 'attached' })
  await option.evaluate((el) => (el as HTMLElement).click())
}

/** 超级用户 SQL（只有 globalSetup 启动的部署可用；外部部署时返回 undefined）。 */
export function sql(...statements: string[]): string | undefined {
  const c = process.env.ZEOKEEL_E2E_PG_CONTAINER
  if (!c) return undefined
  return psql(c, 'zeokeel', ...statements)
}

const lit = (s: string) => `'${s.replace(/'/g, "''")}'`

export interface World {
  baseURL: string
  admin: Session
  adminPassword: string
  users: Record<keyof typeof PASSWORDS, string>
}

/** 应用 crm 存在（不存在时从模板新建）并处于 active。 */
export async function ensureCrmApp(admin: Session): Promise<void> {
  const got = await admin.call('platform.app.get', { key: 'crm' })
  if (got.status !== 200) {
    await admin.confirmAndCall('platform.app.create', { key: 'crm', name: '客户关系管理', template: 'crm' })
  }
  await eventually('应用 crm 变为 active', 90_000, async () => {
    const r = await admin.call('platform.app.get', { key: 'crm' })
    return r.body.status === 'active'
  })
  await eventually('对象能力已注册', 60_000, async () => (await admin.call('crm.opportunity.query', {})).status === 200)
}

async function ensureUser(admin: Session, username: string, displayName: string, managerId?: string): Promise<string> {
  const list = await admin.must('platform.user.list', { query: username })
  const found = (list.items as Array<{ id: string; username: string }>).find((u) => u.username === username)
  if (found) return found.id
  const u = await admin.confirmAndCall('platform.user.create', {
    username,
    displayName,
    password: PASSWORDS[username as keyof typeof PASSWORDS],
    ...(managerId ? { managerId } : {}),
  })
  return String(u.id)
}

/** 绑定应用角色（应用角色绑定能力属于 M2：这里直接写 role_binding 并通知失效，同 test/e2e/m1_test.go）。 */
function bindRole(role: string, userId: string, adminId: string): void {
  const out = sql(
    `INSERT INTO app_crm_sys.role_binding (role_id, subject_type, subject_id, created_by, created_at)
     SELECT r->'metadata'->>'id', 'user', ${lit(userId)}, ${lit(adminId)}, now()
       FROM app_crm_sys.dsl_version v, jsonb_array_elements(v.content->'resources') r
      WHERE v.status = 'published' AND r->>'kind' = 'Role' AND r->'metadata'->>'name' = ${lit(role)}
        AND NOT EXISTS (SELECT 1 FROM app_crm_sys.role_binding b
                         WHERE b.subject_id = ${lit(userId)} AND b.role_id = r->'metadata'->>'id')
      ORDER BY v.version_no DESC LIMIT 1`,
    `SELECT pg_notify('zeokeel_events', '{"type":"roles_changed","app":"crm"}')`,
  )
  if (out === undefined) test.skip(true, '外部部署无法直接绑定角色（角色绑定能力属于 M2）')
}

let world: Promise<World> | undefined

/** 真实后端上的共享场景：管理员、CRM 应用、销售 ×2、经理（sales1 的直属上级），角色已绑定。 */
export function crmWorld(baseURL: string): Promise<World> {
  world ??= (async () => {
    const adminPassword = process.env.ZEOKEEL_E2E_ADMIN_PASSWORD ?? ''
    const admin = await Session.login(baseURL, process.env.ZEOKEEL_E2E_ADMIN_USER ?? 'admin', adminPassword)
    await ensureCrmApp(admin)
    const me = await admin.must('platform.user.me')
    const manager1 = await ensureUser(admin, 'manager1', '王经理')
    const sales1 = await ensureUser(admin, 'sales1', '张销售', manager1)
    const sales2 = await ensureUser(admin, 'sales2', '李销售')
    bindRole('sales_manager', manager1, String(me.id))
    bindRole('sales', sales1, String(me.id))
    bindRole('sales', sales2, String(me.id))
    return { baseURL, admin, adminPassword, users: { manager1, sales1, sales2 } }
  })()
  return world
}

interface RealFixtures {
  world: World
  /** 以某个用户的会话打开浏览器（复制 HTTP 会话的 Cookie）。 */
  loginAs: (username: string, password: string) => Promise<Session>
}

export const realTest = test.extend<RealFixtures>({
  // biome-ignore lint/correctness/noEmptyPattern: Playwright 按第一个参数的解构确定 fixture 依赖
  baseURL: async ({}, use, testInfo) => {
    const url = process.env.ZEOKEEL_E2E_BASE_URL
    testInfo.skip(!url, '没有真实后端：设置 ZEOKEEL_E2E_BASE_URL，或让 ZEOKEEL_E2E_BIN 指向 zeokeel 二进制')
    await use(url)
  },
  world: async ({ baseURL }, use) => {
    await use(await crmWorld(baseURL ?? ''))
  },
  loginAs: async ({ baseURL, context }, use) => {
    const sessions: Session[] = []
    await use(async (username, password) => {
      const s = await Session.login(baseURL ?? '', username, password)
      sessions.push(s)
      await context.clearCookies()
      await context.addCookies(await s.cookies())
      return s
    })
    for (const s of sessions) await s.dispose()
  },
})

/** 当前 DSL 源文本（多文档 YAML）：有草稿时取草稿，否则取当前发布版本（第 5.16 节；draft.get 无草稿时 not_found）。 */
export async function currentSource(admin: Session): Promise<string> {
  const d = await admin.call('crm.dsl.draft.get')
  if (d.status === 200) return String(d.body.source ?? '')
  expect(d.status, `crm.dsl.draft.get: ${JSON.stringify(d.body)}`).toBe(404)
  return String((await admin.must('crm.dsl.get')).source ?? '')
}

/** 对多文档 YAML 的每个资源文档分别应用 change（文档以单独一行的 --- 分隔）。 */
export function perDoc(change: (doc: string) => string): (src: string) => string {
  return (src) =>
    src
      .split(/^---[ \t]*$/m)
      .map((d) => (d.trim() === '' ? d : change(d)))
      .join('---')
}

/** 应用 DSL 草稿：读取当前源文本 → 变换 → 整份保存（draft.save 输入 {source}）。 */
export async function editDraft(admin: Session, change: (src: string) => string): Promise<void> {
  const src = await currentSource(admin)
  const next = change(src)
  expect(next, '变换没有改变 DSL').not.toBe(src)
  const r = await admin.must('crm.dsl.draft.save', { source: next })
  expect(r.valid, JSON.stringify(r.diagnostics)).toBe(true)
}

/** 最新一次迁移完成。 */
export async function waitLatestMigration(admin: Session): Promise<void> {
  const list = await admin.must('crm.migration.list', { limit: 1 })
  const id = (list.items as Array<{ id: string }>)[0]?.id
  expect(id).toBeTruthy()
  await eventually('迁移完成', 120_000, async () => {
    const m = await admin.must('crm.migration.get', { id })
    if (m.status === 'failed' || m.status === 'aborted') throw new Error(`迁移失败：${JSON.stringify(m)}`)
    return m.status === 'completed'
  })
}
