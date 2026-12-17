// 模拟的 CRM 场景：平台能力（应用列表、通知、建应用）、CRM 应用的 ui.manifest、对象 CRUD 与流转、
// 行级权限（销售看自己的，经理看自己与下属的，管理员看全部，第 8.5 节 owner / subordinates）、
// 附件（第 13.1.3–13.1.4 节）、审批（第 11.5 节）与赢单后的自动化、DSL 发布与迁移、字段改名与别名期。
//
// 能力的输入输出结构按规格第 10.4.2 节、第 11.5.3 节、第 12.3.1 节与后端 outputSchema（internal/workflow/caps.go、
// internal/schema/specs.go、internal/schema/uimanifest）；前端类型见 web/packages/api-client/src/platform.ts、
// dsl-draft.ts 与 renderer/src/manifest.ts。
import {
  ApiFailure,
  type Args,
  type CallCtx,
  forbidden,
  invalid,
  type MockBackend,
  type MockUser,
  newId,
  notFound,
} from './backend.ts'
import { installPermissions } from './permissions.ts'

export const PASSWORD = 'e2e-password'
/** mock 的 server.public_url（platform.deployment.info 的 publicUrl，ADR-105）。 */
export const MOCK_PUBLIC_URL = 'https://zeokeel.example.com'

export interface CrmUsers {
  admin: MockUser
  sales1: MockUser
  sales2: MockUser
  manager: MockUser
}

type Rec = Record<string, unknown> & { id: string; owner_id: string; row_version: number }

interface FileRow {
  id: string
  name: string
  size: number
  mime: string
  uploadedBy: string
  object: string
  field: string
  links: Array<{ object: string; id: string }>
}

interface ApprovalRow {
  id: string
  recordId: string
  initiator: MockUser
  assignee: MockUser
  status: 'running' | 'approved' | 'rejected' | 'withdrawn' | 'suspended'
  taskId: string
  taskStatus: 'pending' | 'approved' | 'rejected' | 'transferred'
  comment?: string
  values: Args
  createdAt: string
  decidedAt?: string
  finishedAt?: string
}

interface MigrationRow {
  id: string
  kind: string
  status: string
  risk: 'low' | 'medium' | 'high' | 'critical'
  planText: string
  createdAt: string
  /** 发布迁移生成的版本号（后端 migration.to_version_no）。 */
  toVersionNo?: number
  steps: Array<{ seq: number; phase: string; kind: string; status: string; attempts: number; statements: string[] }>
}

/** 草稿中商机对象的 YAML（DSL 编辑器的初始内容；properties 位于末尾，便于用例追加字段）。 */
export const OPPORTUNITY_YAML = `apiVersion: paas.example.com/v1
kind: Object
metadata:
  name: opportunity
  id: obj_opportunity
  title: 商机
spec:
  titleField: name
  schema:
    type: object
    required: [name]
    properties:
      name:
        type: string
        title: 商机名称
        x-zeokeel-id: fld_opp_name
      competitors:
        type: string
        title: 竞争对手
        x-zeokeel-id: fld_opp_competitors
`

const APPROVAL_THRESHOLD = 500_000

/** 迁移计划中的一步（后端 plan.Step）。 */
interface PlanStep {
  seq: number
  phase: string
  kind: string
  table: string
  statements: string[]
  supported: boolean
}

const CROCKFORD = '0123456789ABCDEFGHJKMNPQRSTVWXYZ'
let migrationSeq = 0

/** 迁移 ID：mig_ + 26 位 Crockford Base32（ULID，后端 migration.get 输入的 pattern）。 */
function migrationId(): string {
  migrationSeq += 1
  let n = BigInt(Date.now()) * 1_000_000n + BigInt(migrationSeq)
  let out = ''
  for (let i = 0; i < 26; i++) {
    out = CROCKFORD[Number(n % 32n)] + out
    n /= 32n
  }
  return `mig_${out}`
}

/** 草稿内容摘要（draft.plan 的 contentHash；publish 指定时草稿必须未变）。 */
function contentHash(source: string): string {
  let h = 2166136261
  for (let i = 0; i < source.length; i++) h = Math.imul(h ^ source.charCodeAt(i), 16777619) >>> 0
  return `sha256-mock-${h.toString(16)}-${source.length}`
}

export class CrmScenario {
  readonly users: CrmUsers
  readonly apps: Array<{
    key: string
    name: string
    status: string
    companyId?: string | null
    /** 测试版状态（第 6.20.3 节）；缺省 none。 */
    testEnvStatus?: string
    /** 正式版的 MCP 接入阶段（ADR-105）；缺省 readonly（与本场景已发布的 DSL 一致）。 */
    mcpStage?: string
  }> = []
  readonly records: Record<string, Map<string, Rec>> = {
    customer: new Map(),
    opportunity: new Map(),
    contract: new Map(),
  }
  readonly files = new Map<string, FileRow>()
  readonly approvals = new Map<string, ApprovalRow>()
  readonly migrations: MigrationRow[] = []
  /** 草稿与当前发布版本的多文档 YAML。 */
  draft = OPPORTUNITY_YAML
  published = OPPORTUNITY_YAML
  /** 应用快照号：每次发布加一（ui.manifest 的 snapshot 与 etag）。 */
  snapshot = 1
  /** 各已发布版本的 DSL 原文（版本号 → 多文档 YAML；dsl.rollback，ADR-097）。 */
  readonly versionSources = new Map<number, string>([[1, OPPORTUNITY_YAML]])
  /** 改名后旧名的别名：旧名 → 新名（第 5.4 节 retention.aliasDays）。 */
  readonly aliases = new Map<string, string>()

  constructor(
    readonly backend: MockBackend,
    opts: { withApp?: boolean } = {},
  ) {
    const mk = (username: string, displayName: string, role: MockUser['role'], managerId?: string): MockUser =>
      backend.addUser({
        id: newId(),
        username,
        password: PASSWORD,
        displayName,
        role,
        ...(managerId ? { managerId } : {}),
      })
    const admin = mk('admin', '管理员', 'admin')
    const manager = mk('manager1', '王经理', 'manager')
    const sales1 = mk('sales1', '张销售', 'sales', manager.id)
    const sales2 = mk('sales2', '李销售', 'sales')
    this.users = { admin, sales1, sales2, manager }
    backend.installConfirmations()
    this.installPlatform()
    if (opts.withApp !== false) this.installApp()
  }

  // ---------- 平台 ----------

  private installPlatform(): void {
    const b = this.backend
    // 组织树（显示用户名，console shared/userNames.ts）：一个根部门，含全部模拟用户
    b.on('platform.org.tree', () => ({
      departments: [
        {
          id: 'dep_root',
          name: '总部',
          parentId: null,
          depth: 0,
          members: Object.values(this.users).map((u) => ({ id: u.id, displayName: u.displayName, isPrimary: true })),
        },
      ],
    }))
    // 人员搜索（任何登录用户可调用；表单人员字段、审批转交等选人，ADR-111）：按显示名或用户名匹配
    b.on('platform.org.search', (a) => {
      const q = String(a.query ?? '')
      return {
        users: Object.values(this.users)
          .filter((u) => u.displayName.includes(q) || u.username.includes(q))
          .map((u) => ({ id: u.id, displayName: u.displayName, departments: [] })),
        departments: [],
      }
    })
    // 统一权限集（ADR-232）：由 platform.user.me 与 platform.app.list 推导，用例改写二者时随之变化
    installPermissions(b)
    b.on('platform.user.me', (_a, ctx) => ({
      id: ctx.user.id,
      username: ctx.user.username,
      displayName: ctx.user.displayName,
      platformRoles: ctx.user.role === 'admin' ? ['platform_admin'] : [],
      // 与后端一致：所属部门（主部门在前）、时区与语言
      departments: [{ id: 'dep_root', name: '总部', isPrimary: true, title: null }],
      timezone: 'Asia/Shanghai',
      locale: 'zh-CN',
    }))
    // v2 输出（第 10.4.2 节）：myAccess、launchedAt、hasDraft 等；本场景的应用都已上线
    const appView = (
      a: {
        key: string
        name: string
        status: string
        companyId?: string | null
        testEnvStatus?: string
        mcpStage?: string
      },
      u: MockUser,
    ) => ({
      ...a,
      companyId: a.companyId ?? null,
      origin: 'template:crm',
      launchedAt: '2026-12-01T00:00:00Z',
      // 与后端一致：草稿与正式版内容不同才算有草稿（第 10.13 节）；没有草稿时界面不请求 draft.get
      hasDraft: a.key === 'crm' && this.draft !== this.published,
      testEnvStatus: a.testEnvStatus ?? 'none',
      mcpStage: a.mcpStage ?? 'readonly',
      myAccess: { prod: true, test: u.role === 'admin', admin: u.role === 'admin' },
    })
    b.on('platform.app.list', (_a, ctx) => ({ items: this.apps.map((a) => appView(a, ctx.user)) }))
    b.on('platform.app.get', (a, ctx) => {
      const app = this.apps.find((x) => x.key === a.key)
      if (!app) throw new ApiFailure(404, 'not_found', '应用不存在')
      return appView(app, ctx.user)
    })
    // 应用归属公司（ADR-095，仅平台管理员）
    b.on('platform.app.set_company', {
      allowed: (u) => u.role === 'admin',
      handler: (a, ctx) => {
        const app = this.apps.find((x) => x.key === a.key)
        if (!app) throw new ApiFailure(404, 'not_found', '应用不存在')
        app.companyId = (a.companyId as string | null | undefined) ?? null
        return appView(app, ctx.user)
      },
    })
    b.on('platform.template.list', () => ({
      items: [
        {
          name: 'crm',
          title: '客户关系管理',
          summary: '客户、商机与合同全流程',
          category: 'sales',
          complexity: 'standard',
          scope: { objects: 7, roles: 3, approvals: 1, workflows: 3, views: 10, dashboards: 1 },
        },
      ],
    }))
    b.on('platform.assistant.status', () => ({ enabled: false, configured: false }))
    b.on('platform.notification.list', () => ({ items: [], unreadCount: 0 }))
    b.on('platform.notification.count', () => ({ unread: 0, byKind: {} }))
    b.on('platform.notification.mark_all_read', () => ({ updated: 0 }))
    b.on('platform.search', () => ({ results: [], partial: false, skipped: [] }))
    // 统一待办（ADR-092）：由本场景的审批任务汇总（服务端汇总的简化）
    const todos = (u: MockUser) =>
      [...this.approvals.values()]
        .filter((ap) => ap.assignee.id === u.id && ap.taskStatus === 'pending')
        .sort((x, y) => y.createdAt.localeCompare(x.createdAt))
        .map((ap) => ({
          id: `todo-${ap.taskId}`,
          source: 'approval',
          app: 'crm',
          appName: this.apps.find((a) => a.key === 'crm')?.name ?? 'crm',
          env: 'prod',
          system: null,
          refId: ap.taskId,
          title: '大额商机审批',
          summary: null,
          link: { app: 'crm', object: 'approval', id: ap.id },
          url: null,
          status: 'open',
          dueAt: null,
          delegatedFrom: null,
          createdAt: ap.createdAt,
          updatedAt: ap.createdAt,
          doneAt: null,
        }))
    b.on('platform.todo.list', (a, ctx) => {
      const all = a.status === 'done' ? [] : todos(ctx.user)
      const limit = typeof a.limit === 'number' ? a.limit : 20
      return { items: all.filter((t) => a.source === undefined || t.source === a.source).slice(0, limit) }
    })
    b.on('platform.todo.count', (_a, ctx) => {
      const n = todos(ctx.user).length
      return { open: n, bySource: n ? { approval: n } : {}, byApp: n ? { crm: n } : {} }
    })
    // 系统状态（后端 internal/platform/system.go，第 15 章）：平台管理员可见
    b.on('platform.system.status', {
      allowed: (u) => u.role === 'admin',
      handler: () => {
        const now = new Date().toISOString()
        return {
          version: 'e2e-mock',
          checkedAt: now,
          instances: [
            {
              id: '00000000-0000-7000-8000-0000000000a1',
              hostname: 'mock-1',
              version: 'e2e-mock',
              roles: ['api', 'worker'],
              startedAt: now,
              lastSeen: now,
              alive: true,
              loaded: Object.fromEntries(this.apps.map((a) => [a.key, this.snapshot])),
            },
          ],
          database: { serverVersion: '19.0', schemaVersion: 1 },
          jobs: [],
          // 健康卡（internal/platform/metrics.go systemHealth，ADR-248）
          health: {
            assistant: { status: 'ok', running: 1, waiting: 2, blocked24h: 0, failed24h: 0, done24h: 5 },
            billing: { status: 'ok', enforced: false, problems: [], notes: ['计费拦截未开启：只记录用量与费用'] },
            runtime: { status: 'off', enabled: false, active: 0, failed15m: 0, reason: '用户隔离运行时未启用' },
          },
          apps: this.apps.reduce<Record<string, number>>((m, a) => {
            m[a.status] = (m[a.status] ?? 0) + 1
            return m
          }, {}),
        }
      },
    })
    // v2 工作台与站点外壳读写个人偏好（最近访问等，第 12.11.2 节）
    const prefs = new Map<string, Record<string, unknown>>()
    // 既有用例默认已看过员工新手引导（ADR-261）；新手引导的用例把 assistant.onboarding 设为 null 让它重新出现
    // 外观（r8glass，ADR-437、438）：全站默认外观与自定义背景图（mock 不缩放，原样保存，亮度统计取固定值）
    let siteAppearance: Record<string, unknown> | null = null
    const images = new Map<string, { dataUri: string; version: string }>()
    const imageKey = (scope: unknown, uid: string) => (scope === 'site' ? 'site' : `user:${uid}`)
    b.on('platform.ui.preferences.get', (_a, ctx) => {
      const site = images.get('site')
      const defaults = siteAppearance
        ? {
            appearance: {
              ...siteAppearance,
              ...(siteAppearance.background === 'custom' && site ? { customVersion: site.version } : {}),
            },
          }
        : {}
      return { preferences: { 'assistant.onboarding': 'done', ...(prefs.get(ctx.user.id) ?? {}) }, defaults }
    })
    b.on('platform.ui.background.get', (a, ctx) => {
      const img = images.get(imageKey(a.scope, ctx.user.id))
      return img
        ? { ...img, width: 1920, height: 1080, stats: { min: 0.08, max: 0.92, mean: 0.45 } }
        : { dataUri: null }
    })
    b.on('platform.ui.background.set', (a, ctx) => {
      const key = imageKey(a.scope, ctx.user.id)
      if (a.dataUri === null) {
        images.delete(key)
        return { version: null }
      }
      const dataUri = String(a.dataUri ?? '')
      let h = 0
      for (let i = 0; i < dataUri.length; i += 97) h = (h * 31 + dataUri.charCodeAt(i)) >>> 0
      const version = `${h.toString(16).padStart(8, '0')}${dataUri.length.toString(16).padStart(8, '0')}`.slice(0, 16)
      images.set(key, { dataUri, version })
      return { version, width: 1920, height: 1080, bytes: dataUri.length, stats: { min: 0.08, max: 0.92, mean: 0.45 } }
    })
    b.on('platform.ui.appearance.default.set', {
      title: '设置全站默认外观',
      risk: 'low',
      allowed: (u) => u.role === 'admin',
      handler: (a) => {
        siteAppearance = (a.appearance as Record<string, unknown> | null) ?? null
        return { appearance: siteAppearance }
      },
    })
    // 部署环境标识（ADR-097）：默认未设置；用例可用 backend.on 覆盖。publicUrl 为 server.public_url（ADR-105），
    // 故意与 mock 页面的 origin 不同，验证控制台按它显示 MCP 接入地址
    b.on('platform.deployment.info', () => ({ envLabel: '', envColor: '', publicUrl: MOCK_PUBLIC_URL }))
    b.on('platform.ui.preferences.set', (a, ctx) => {
      const change = typeof a.key === 'string' ? { [a.key]: a.value } : (a as Record<string, unknown>)
      const cur = { ...(prefs.get(ctx.user.id) ?? {}), ...change }
      prefs.set(ctx.user.id, cur)
      return { preferences: cur }
    })
    // v2：medium、无需人工确认（ADR-023）
    b.on('platform.app.create', {
      title: '新建应用',
      risk: 'medium',
      allowed: (u) => u.role === 'admin',
      handler: (a) => {
        const key = String(a.key ?? '')
        if (this.apps.some((x) => x.key === key)) throw new ApiFailure(409, 'conflict', '应用已存在')
        if (a.template !== undefined && a.template !== 'crm') throw invalid('模板不存在', [])
        this.installApp(String(a.name ?? key))
        // 输出与真实后端一致：建库任务异步执行（第 6.19.1 节），模拟中立即完成
        return { key, status: 'provisioning', jobId: `job-provision-${key}` }
      },
    })
  }

  /** 从 CRM 模板新建应用：注册 crm.* 能力并写入示例数据。 */
  installApp(name = '客户关系管理'): void {
    if (this.apps.some((a) => a.key === 'crm')) return
    this.apps.push({ key: 'crm', name, status: 'active' })
    this.seed()
    this.installObjects()
    this.installFiles()
    this.installApprovals()
    this.installDsl()
  }

  private seed(): void {
    const { sales1, sales2, manager } = this.users
    const c1 = this.insert('customer', { name: '甲公司', level: 'A' }, sales1)
    this.insert('customer', { name: '乙公司', level: 'B' }, sales2)
    this.insert(
      'opportunity',
      { name: '甲公司扩容', customer: c1.id, stage: 'negotiating', expected_amount: '800000.00' },
      sales1,
    )
    this.insert('opportunity', { name: '乙公司续约', stage: 'lead', expected_amount: '50000.00' }, sales2)
    this.insert('opportunity', { name: '经理自建商机', stage: 'lead', expected_amount: '1000.00' }, manager)
  }

  // ---------- 权限 ----------

  /** 行级读权限：admin 全部；经理 owner + subordinates；销售 owner。 */
  canSee(user: MockUser, rec: Rec): boolean {
    if (user.role === 'admin') return true
    if (rec.owner_id === user.id) return true
    if (user.role === 'manager') return this.backend.userById(rec.owner_id)?.managerId === user.id
    return false
  }

  private appCaps(user: MockUser, cap: string): boolean {
    if (/^crm\.(dsl|migration)\./.test(cap)) return user.role === 'admin'
    return true
  }

  // ---------- manifest ----------

  private publishedHas(field: string): boolean {
    return new RegExp(`^\\s+${field}:\\s*$`, 'm').test(this.published)
  }

  /** 商机的竞争对手字段当前名（改名后为 rivals）。 */
  competitorField(): string {
    return this.publishedHas('rivals') ? 'rivals' : 'competitors'
  }

  manifest(user: MockUser): Record<string, unknown> {
    const opportunity: Record<string, unknown> = {
      name: { type: 'string', title: '商机名称', maxLength: 200 },
      customer: { type: 'string', format: 'uuid', title: '客户', 'x-zeokeel-ref': { object: 'customer' } },
      stage: {
        type: 'string',
        title: '阶段',
        oneOf: [
          { const: 'lead', title: '线索' },
          { const: 'negotiating', title: '谈判' },
          { const: 'won', title: '赢单' },
          { const: 'lost', title: '输单' },
        ],
      },
      expected_amount: {
        type: 'string',
        title: '预计金额',
        'x-zeokeel-type': 'money',
        'x-zeokeel-precision': 18,
        'x-zeokeel-scale': 2,
      },
      won_date: { type: 'string', format: 'date', title: '赢单日期' },
      contract_file: {
        type: 'string',
        format: 'uuid',
        title: '合同扫描件',
        'x-zeokeel-type': 'file',
        'x-zeokeel-file': { accept: ['application/pdf', 'image/png'] },
      },
      [this.competitorField()]: { type: 'string', title: '竞争对手', maxLength: 500 },
    }
    if (this.publishedHas('priority')) {
      opportunity.priority = {
        type: 'integer',
        title: '优先级',
        'x-zeokeel-validations': [{ rule: 'self >= 1 && self <= 5', message: '优先级必须在 1 到 5 之间' }],
      }
    }
    const objects: Record<string, Record<string, unknown>> = {
      customer: {
        id: 'obj_customer',
        title: '客户',
        titleField: 'name',
        schema: {
          type: 'object',
          required: ['name'],
          properties: {
            name: { type: 'string', title: '客户名称', maxLength: 200 },
            level: { type: 'string', title: '等级', enum: ['A', 'B', 'C'] },
          },
        },
      },
      opportunity: {
        id: 'obj_opportunity',
        title: '商机',
        titleField: 'name',
        schema: { type: 'object', required: ['name'], properties: opportunity },
        stateMachine: {
          field: 'stage',
          initial: 'lead',
          transitions: [
            { name: 'negotiate', title: '进入谈判', from: ['lead'], to: 'negotiating' },
            { name: 'win', title: '赢单', from: ['negotiating'], to: 'won', requiredFields: ['won_date'] },
          ],
        },
      },
      contract: {
        id: 'obj_contract',
        title: '合同',
        titleField: 'name',
        schema: {
          type: 'object',
          required: ['name'],
          properties: {
            name: { type: 'string', title: '合同名称' },
            opportunity: {
              type: 'string',
              format: 'uuid',
              title: '商机',
              'x-zeokeel-ref': { object: 'opportunity' },
            },
            amount: { type: 'string', title: '合同金额', 'x-zeokeel-type': 'money' },
          },
        },
      },
    }
    for (const o of Object.values(objects)) o.history = false
    return {
      etag: this.manifestEtag(user),
      snapshot: this.snapshot,
      timeZone: 'Asia/Shanghai',
      user: { id: user.id, roles: [user.role], departments: [] },
      objects,
      objectIds: Object.fromEntries(Object.entries(objects).map(([name, o]) => [String(o.id), name])),
      views: {},
      forms: {},
      savedViews: [],
      // v2：站点外壳据此显示标题与主题（第 10.4.2 节）
      app: {
        key: 'crm',
        title: this.apps.find((a) => a.key === 'crm')?.name ?? '客户关系管理',
        branding: {
          title: this.apps.find((a) => a.key === 'crm')?.name ?? '客户关系管理',
          primaryColor: '#1677FF',
          navLayout: 'sidebar',
          home: 'auto',
          density: 'comfortable',
        },
        env: 'prod',
        launched: true,
      },
    }
  }

  /** ETag 由快照号与用户角色计算（第 12.3.1 节；带引号的强 ETag）。 */
  manifestEtag(user: MockUser): string {
    return `"s${this.snapshot}-${user.role}"`
  }

  // ---------- 对象 ----------

  insert(object: string, values: Args, owner: MockUser): Rec {
    const now = new Date().toISOString()
    const rec: Rec = {
      ...values,
      id: newId(),
      owner_id: owner.id,
      row_version: 1,
      created_at: now,
      created_by: owner.id,
      updated_at: now,
      updated_by: owner.id,
    }
    this.table(object).set(rec.id, rec)
    return rec
  }

  table(object: string): Map<string, Rec> {
    const t = this.records[object]
    if (!t) throw notFound(`对象不存在：${object}`)
    return t
  }

  /** 按 ID 读取对当前用户可见的记录；不可见与不存在一律 404（第 17.3 节第 4 条）。 */
  visible(object: string, id: unknown, user: MockUser): Rec {
    const rec = this.table(object).get(String(id))
    if (!rec || !this.canSee(user, rec)) throw notFound()
    return rec
  }

  private expand(object: string, rec: Rec, expand: unknown, user: MockUser): Rec {
    const out: Rec = { ...rec }
    const refs: Record<string, string> = { customer: 'customer', opportunity: 'opportunity' }
    for (const f of Array.isArray(expand) ? expand : []) {
      const target = refs[String(f)]
      const v = rec[String(f)]
      if (!target || typeof v !== 'string' || target === object) continue
      const r = this.table(target).get(v)
      out[String(f)] = r && this.canSee(user, r) ? { id: r.id, title: r.name } : { id: v }
    }
    return out
  }

  /** 写入字段：别名期内旧名映射为新名；期满后旧名是未知字段（第 6.5 节第 3 条）。 */
  private normalize(object: string, a: Args): Args {
    const out: Args = {}
    for (const [k, v] of Object.entries(a)) {
      if (k === 'idempotency_key' || k === 'id' || k === 'row_version') continue
      if (object === 'opportunity' && k === 'competitors' && this.competitorField() === 'rivals') {
        const alias = this.aliases.get('competitors')
        if (!alias) {
          throw new ApiFailure(400, 'invalid_input', '未知字段：competitors', {
            fieldErrors: [{ field: 'competitors', reason: 'FieldValueNotSupported', message: '未知字段' }],
          })
        }
        out[alias] = v
        continue
      }
      out[k] = v
    }
    if (object === 'opportunity' && out.priority !== undefined) {
      const p = Number(out.priority)
      if (!Number.isInteger(p) || p < 1 || p > 5) {
        throw invalid('校验失败', [
          { field: 'priority', reason: 'FieldValueInvalid', message: '优先级必须在 1 到 5 之间' },
        ])
      }
    }
    return out
  }

  private linkFiles(object: string, rec: Rec, values: Args, user: MockUser): void {
    if (object !== 'opportunity' || typeof values.contract_file !== 'string') return
    const f = this.files.get(values.contract_file)
    // 第 13.1.3 节第 5 步：ready、本人上传、目标字段一致
    if (!f || f.uploadedBy !== user.id || f.field !== 'contract_file') {
      throw invalid('附件无效', [{ field: 'contract_file', reason: 'FieldValueInvalid', message: '附件无效' }])
    }
    f.links.push({ object, id: rec.id })
  }

  private installObjects(): void {
    const b = this.backend
    const allowed = (cap: string) => (u: MockUser) => this.appCaps(u, cap)
    b.on('crm.ui.manifest', (a, ctx) => {
      const etag = this.manifestEtag(ctx.user)
      return a.ifNoneMatch === etag ? { etag, notModified: true } : this.manifest(ctx.user)
    })
    for (const object of Object.keys(this.records)) {
      const id = (verb: string) => `crm.${object}.${verb}`
      b.on(id('query'), {
        allowed: allowed(id('query')),
        handler: (a, ctx) => {
          const items = [...this.table(object).values()]
            .filter((r) => this.canSee(ctx.user, r))
            .map((r) => this.expand(object, r, a.expand, ctx.user))
          return { items, hasMore: false, nextCursor: null }
        },
      })
      b.on(id('get'), (a, ctx) => this.expand(object, this.visible(object, a.id, ctx.user), a.expand, ctx.user))
      b.on(id('create'), {
        title: `新建${object}`,
        risk: 'low',
        handler: (a, ctx) => {
          const values = this.normalize(object, a)
          if (typeof values.name !== 'string' || values.name === '') {
            throw invalid('校验失败', [{ field: 'name', reason: 'FieldValueRequired', message: '必填' }])
          }
          if (object === 'opportunity' && values.stage === undefined) values.stage = 'lead'
          const rec = this.insert(object, values, ctx.user)
          this.linkFiles(object, rec, values, ctx.user)
          return rec
        },
      })
      b.on(id('update'), (a, ctx) => {
        const rec = this.visible(object, a.id, ctx.user)
        if (rec.locked) throw new ApiFailure(422, 'record_locked', '记录审批中，已锁定')
        if (a.row_version !== rec.row_version) throw new ApiFailure(409, 'conflict', '记录已被他人修改')
        const values = this.normalize(object, a)
        this.linkFiles(object, rec, values, ctx.user)
        Object.assign(rec, values, { row_version: rec.row_version + 1, updated_at: new Date().toISOString() })
        return rec
      })
      b.on(id('delete'), {
        title: `删除${object}`,
        risk: 'medium',
        mcpConfirm: true,
        handler: (a, ctx) => {
          const rec = this.visible(object, a.id, ctx.user)
          this.table(object).delete(rec.id)
          return { id: rec.id, deleted: true }
        },
      })
    }
    b.on('crm.opportunity.negotiate', (a, ctx) => this.transition(a, ctx, 'lead', 'negotiating'))
    b.on('crm.opportunity.win', (a, ctx) => {
      const rec = this.visible('opportunity', a.id, ctx.user)
      if (rec.locked) throw new ApiFailure(422, 'record_locked', '记录审批中，已锁定')
      if (rec.stage !== 'negotiating') throw new ApiFailure(409, 'conflict', '当前状态不能赢单')
      if (typeof a.won_date !== 'string' && typeof rec.won_date !== 'string') {
        throw invalid('缺少必填字段', [{ field: 'won_date', reason: 'FieldValueRequired', message: '必填' }])
      }
      // 第 11.5 节：金额达到阈值时进入审批，记录锁定
      if (Number(rec.expected_amount ?? 0) >= APPROVAL_THRESHOLD) {
        const manager = ctx.user.managerId ? this.backend.userById(ctx.user.managerId) : undefined
        if (!manager) throw new ApiFailure(422, 'rule_violated', '找不到审批人')
        const ap: ApprovalRow = {
          id: newId(),
          recordId: rec.id,
          initiator: ctx.user,
          assignee: manager,
          status: 'running',
          taskId: newId(),
          taskStatus: 'pending',
          values: { won_date: a.won_date },
          createdAt: new Date().toISOString(),
        }
        this.approvals.set(ap.id, ap)
        rec.locked = true
        return { id: rec.id, row_version: rec.row_version, status: 'pending_approval', approvalInstanceId: ap.id }
      }
      return this.applyWin(rec, { won_date: a.won_date })
    })
  }

  private transition(a: Args, ctx: CallCtx, from: string, to: string): Rec {
    const rec = this.visible('opportunity', a.id, ctx.user)
    if (rec.stage !== from) throw new ApiFailure(409, 'conflict', '当前状态不能执行该流转')
    Object.assign(rec, { stage: to, row_version: rec.row_version + 1 })
    return rec
  }

  /** 赢单：状态变更，并由自动化流程创建合同（第 17.3 节第 3 条）。 */
  private applyWin(rec: Rec, values: Args): Rec {
    Object.assign(rec, values, { stage: 'won', locked: false, row_version: rec.row_version + 1 })
    const owner = this.backend.userById(rec.owner_id)
    if (owner) {
      this.insert(
        'contract',
        { name: `${String(rec.name)}合同`, opportunity: rec.id, amount: rec.expected_amount },
        owner,
      )
    }
    return rec
  }

  // ---------- 附件 ----------

  private installFiles(): void {
    const b = this.backend
    b.on('crm.file.upload', (a, ctx) => {
      if (a.object !== 'opportunity' || a.field !== 'contract_file') throw forbidden()
      const f: FileRow = {
        id: newId(),
        name: String(a.name),
        size: Number(a.size),
        mime: String(a.mime),
        uploadedBy: ctx.user.id,
        object: String(a.object),
        field: String(a.field),
        links: [],
      }
      this.files.set(f.id, f)
      return {
        fileId: f.id,
        uploadUrl: `/files/${f.id}`,
        uploadToken: `upload-${f.id}`,
        expiresAt: new Date(Date.now() + 3_600_000).toISOString(),
      }
    })
    // 第 13.1.4 节第 1 步：未关联只有上传者可读；已关联时须能读到至少一条引用它的记录
    b.on('crm.file.get', (a, ctx) => {
      const f = this.files.get(String(a.fileId))
      if (!f) throw notFound('文件不存在')
      const readable =
        f.links.length === 0
          ? f.uploadedBy === ctx.user.id
          : f.links.some((l) => {
              const r = this.records[l.object]?.get(l.id)
              return r !== undefined && this.canSee(ctx.user, r)
            })
      if (!readable) throw notFound('文件不存在')
      return {
        name: f.name,
        size: f.size,
        mime: f.mime,
        downloadUrl: `/files/${f.id}`,
        downloadToken: `download-${f.id}`,
        expiresAt: new Date(Date.now() + 60_000).toISOString(),
      }
    })
  }

  // ---------- 审批 ----------

  /** 审批实例（list_instances 的项与 approval.get 的 instance，第 10.4.2 节）。 */
  private instanceItem(ap: ApprovalRow): Record<string, unknown> {
    return {
      id: ap.id,
      approval: 'big_deal_approval',
      title: '大额商机审批',
      status: ap.status,
      currentStep: ap.status === 'running' || ap.status === 'suspended' ? 'manager' : null,
      initiatorId: ap.initiator.id,
      objectId: 'obj_opportunity',
      recordId: ap.recordId,
      createdAt: ap.createdAt,
      finishedAt: ap.finishedAt ?? null,
    }
  }

  /** 审批任务：approval.get 的 tasks 不含实例字段；list_tasks 的项另含 approval / title / initiatorId / objectId / recordId。 */
  private taskItem(ap: ApprovalRow, withInstance: boolean): Record<string, unknown> {
    const t: Record<string, unknown> = {
      taskId: ap.taskId,
      instanceId: ap.id,
      step: 'manager',
      status: ap.taskStatus,
      assigneeId: ap.assignee.id,
      createdAt: ap.createdAt,
      decidedAt: ap.decidedAt ?? null,
      ...(ap.comment !== undefined ? { comment: ap.comment } : {}),
    }
    if (withInstance) {
      const inst = this.instanceItem(ap)
      for (const k of ['approval', 'title', 'initiatorId', 'objectId', 'recordId']) t[k] = inst[k]
    }
    return t
  }

  /** 游标分页（{items, hasMore, nextCursor?}）：按 createdAt 降序；游标为下一页起始下标。 */
  private page<T>(rows: ApprovalRow[], a: Args, map: (ap: ApprovalRow) => T): Record<string, unknown> {
    const limit = typeof a.limit === 'number' ? a.limit : 50
    const start = typeof a.cursor === 'string' ? Number(a.cursor) : 0
    if (!Number.isInteger(start) || start < 0) throw new ApiFailure(400, 'invalid_input', '游标无效')
    const sorted = [...rows].sort((x, y) => y.createdAt.localeCompare(x.createdAt))
    const items = sorted.slice(start, start + limit).map(map)
    const hasMore = start + limit < sorted.length
    return { items, hasMore, ...(hasMore ? { nextCursor: String(start + limit) } : {}) }
  }

  private installApprovals(): void {
    const b = this.backend
    b.on('crm.approval.list_tasks', (a, ctx) => {
      const done = a.status === 'done'
      const rows = [...this.approvals.values()].filter(
        (ap) =>
          ap.assignee.id === ctx.user.id &&
          // 挂起的实例没有可处理的待办（第 11.5.2 节第 9 条）
          (done ? ap.taskStatus !== 'pending' : ap.taskStatus === 'pending' && ap.status === 'running') &&
          (a.objectId === undefined || a.objectId === 'obj_opportunity'),
      )
      return this.page(rows, a, (ap) => this.taskItem(ap, true))
    })
    b.on('crm.approval.list_instances', (a, ctx) => {
      const role = a.role ?? 'initiated'
      if (role === 'all' && ctx.user.role !== 'admin') throw forbidden()
      if (a.recordId !== undefined && a.objectId === undefined) {
        throw new ApiFailure(400, 'invalid_input', 'recordId 需同时给出 objectId')
      }
      const rows = [...this.approvals.values()].filter(
        (ap) =>
          (role === 'all' ||
            (role === 'involved' ? ap.assignee.id === ctx.user.id : ap.initiator.id === ctx.user.id)) &&
          (a.status === undefined || ap.status === a.status) &&
          (a.objectId === undefined || a.objectId === 'obj_opportunity') &&
          (a.recordId === undefined || ap.recordId === a.recordId),
      )
      return this.page(rows, a, (ap) => this.instanceItem(ap))
    })
    b.on('crm.approval.get', (a, ctx) => {
      const ap = this.approvals.get(String(a.id))
      const u = ctx.user
      if (!ap || (ap.initiator.id !== u.id && ap.assignee.id !== u.id && u.role !== 'admin')) {
        throw notFound('审批不存在')
      }
      const rec = this.records.opportunity?.get(ap.recordId)
      // 第 11.5.2 节第 10 条：审批人待办期间看到除敏感字段外的全部字段，结束后只看到 titleField
      let record: Record<string, unknown> | null = null
      if (rec) {
        const full = ap.initiator.id === u.id || u.role === 'admin' || ap.taskStatus === 'pending'
        const { locked: _locked, ...fields } = rec
        record = full ? fields : { id: rec.id, name: rec.name }
      }
      return {
        instance: this.instanceItem(ap),
        steps: [
          {
            name: 'manager',
            title: '直属上级',
            mode: 'single',
            conditional: false,
            inserted: false,
            assignees: [{ kind: 'managerOf', value: 'initiator' }],
            status:
              ap.status === 'running' || ap.status === 'suspended'
                ? 'active'
                : ap.status === 'approved'
                  ? 'done'
                  : 'rejected',
          },
        ],
        tasks: [this.taskItem(ap, false)],
        record,
      }
    })
    b.on('crm.approval.decide', (a, ctx) => {
      const ap = [...this.approvals.values()].find((x) => x.taskId === a.taskId)
      if (!ap || ap.assignee.id !== ctx.user.id) throw notFound('任务不存在')
      if (ap.taskStatus !== 'pending' || ap.status !== 'running') throw new ApiFailure(409, 'conflict', '任务已处理')
      if (typeof a.comment === 'string') ap.comment = a.comment
      const now = new Date().toISOString()
      ap.decidedAt = now
      ap.finishedAt = now
      const rec = this.records.opportunity?.get(ap.recordId)
      if (a.decision === 'approve') {
        ap.taskStatus = 'approved'
        ap.status = 'approved'
        if (rec) this.applyWin(rec, ap.values)
      } else {
        ap.taskStatus = 'rejected'
        ap.status = 'rejected'
        if (rec) rec.locked = false
      }
      return { status: ap.status }
    })
    // 转交、加签、指定审批人（第 11.5.2 节第 7、9 条，ADR-110）
    const myTask = (a: Args, ctx: { user: MockUser }) => {
      const ap = [...this.approvals.values()].find((x) => x.taskId === a.taskId)
      if (!ap || ap.assignee.id !== ctx.user.id) throw notFound('任务不存在')
      if (ap.taskStatus !== 'pending' || ap.status !== 'running') throw new ApiFailure(409, 'conflict', '任务已处理')
      return ap
    }
    b.on('crm.approval.transfer', (a, ctx) => {
      const ap = myTask(a, ctx)
      const to = this.backend.userById(String(a.to))
      if (!to) throw invalid('受让人不存在', [{ field: 'to', reason: 'FieldValueNotFound', message: '不存在' }])
      if (to.id === ap.initiator.id || to.id === ctx.user.id) {
        throw invalid('不能转交给发起人或自己', [{ field: 'to', reason: 'FieldValueInvalid', message: '无效' }])
      }
      ap.assignee = to
      ap.taskId = newId()
      return { status: ap.status }
    })
    b.on('crm.approval.add_signer', (a, ctx) => {
      const ap = myTask(a, ctx)
      const ids = Array.isArray(a.assignees) ? a.assignees.map(String) : []
      if (ids.length === 0 || ids.includes(ap.initiator.id)) {
        throw invalid('加签人无效', [{ field: 'assignees', reason: 'FieldValueInvalid', message: '无效' }])
      }
      return { status: ap.status }
    })
    b.on('crm.approval.reassign', {
      allowed: (u) => u.role === 'admin',
      handler: (a, ctx) => {
        if (ctx.user.role !== 'admin') throw forbidden()
        const ap = this.approvals.get(String(a.id))
        if (!ap) throw notFound('审批不存在')
        if (ap.status !== 'suspended') throw new ApiFailure(409, 'conflict', '只能为挂起的实例指定审批人')
        const to = Array.isArray(a.assignees) ? this.backend.userById(String(a.assignees[0])) : undefined
        if (!to || to.id === ap.initiator.id) {
          throw invalid('审批人无效', [{ field: 'assignees', reason: 'FieldValueInvalid', message: '无效' }])
        }
        ap.assignee = to
        ap.status = 'running'
        ap.taskStatus = 'pending'
        return { status: ap.status }
      },
    })
  }

  // ---------- DSL 与迁移 ----------

  /** 草稿是一份多文档 YAML（第 5.16 节；draft.save 输入 {source}）。 */
  private draftHas(field: string): boolean {
    return new RegExp(`^\\s+${field}:\\s*$`, 'm').test(this.draft)
  }

  private draftRenames(): boolean {
    return this.draftHas('rivals') && this.competitorField() === 'competitors'
  }

  /** <app>.dsl.draft.plan 的输出（后端 schema.PlanResult）。 */
  private planFor(): {
    risk: MigrationRow['risk']
    text: string
    executable: boolean
    changes: unknown[]
    plan: { app: string; risk: string; steps: PlanStep[]; notes: string[]; blocked: string[] }
    contentHash: string
  } {
    const renamed = this.draftRenames()
    const added = this.draftHas('priority') && !this.publishedHas('priority')
    const steps: PlanStep[] = [
      ...(added
        ? [
            {
              seq: 1,
              phase: 'expand',
              kind: 'add_column',
              table: 'opportunity',
              statements: ['ALTER TABLE opportunity ADD COLUMN priority bigint'],
              supported: true,
            },
          ]
        : []),
      ...(renamed
        ? [
            {
              seq: 2,
              phase: 'switch',
              kind: 'rename',
              table: 'opportunity',
              statements: ['ALTER TABLE opportunity RENAME COLUMN competitors TO rivals'],
              supported: true,
            },
          ]
        : []),
    ]
    const risk = renamed ? 'medium' : 'low'
    return {
      risk,
      text: renamed ? '字段 competitors 改名为 rivals；旧名在别名期内仍可使用' : '商机新增字段 priority',
      executable: true,
      changes: [{ change: 'modified', kind: 'Object', name: 'opportunity', id: 'obj_opportunity' }],
      plan: { app: 'crm', risk, steps, notes: [], blocked: [] },
      contentHash: contentHash(this.draft),
    }
  }

  /** <app>.dsl.draft.get 的输出（后端 schema.Version）：source 为拼接后的多文档 YAML，sources 按资源稳定 ID。 */
  private draftVersion(): Record<string, unknown> {
    return {
      id: 'dsv_draft',
      versionNo: null,
      status: 'draft',
      contentHash: contentHash(this.draft),
      source: this.draft,
      sources: { obj_opportunity: this.draft },
    }
  }

  /** <app>.dsl.get 的输出（后端 schema.Version）：当前已发布版本。 */
  private publishedVersion(): Record<string, unknown> {
    const at = new Date(Date.UTC(2026, 11, 1)).toISOString()
    return {
      id: `dsv_published_${this.snapshot}`,
      versionNo: this.snapshot,
      parentNo: this.snapshot > 1 ? this.snapshot - 1 : null,
      status: 'published',
      contentHash: contentHash(this.published),
      content: {
        resources: [
          {
            apiVersion: 'paas.example.com/v1',
            kind: 'Application',
            metadata: { name: 'crm', title: '客户关系管理' },
            spec: { mcp: { stage: 'readonly' } },
          },
        ],
      },
      source: this.published,
      sources: { obj_opportunity: this.published },
      updatedBy: '00000000-0000-7000-8000-000000000001',
      updatedAt: at,
      publishedBy: '00000000-0000-7000-8000-000000000001',
      publishedAt: at,
    }
  }

  private installDsl(): void {
    const b = this.backend
    const admin = (u: MockUser) => u.role === 'admin'
    b.on('crm.dsl.schema', { allowed: admin, handler: () => ({ schemas: {} }) })
    b.on('crm.dsl.draft.get', { allowed: admin, handler: () => this.draftVersion() })
    // 已发布版本（后端 schema.Version，status = published；content 为规范化 JSON {resources}）
    b.on('crm.dsl.get', { allowed: admin, handler: () => this.publishedVersion() })
    // 测试环境状态（后端 testenv.Info，第 6.20.9 节）：模拟部署没有测试环境，status = none
    b.on('crm.testenv.get', {
      allowed: admin,
      handler: () => ({
        status: 'none',
        draftHash: contentHash(this.draft),
        inSync: false,
        members: 0,
        usage: { mutations7d: 0 },
        records: {},
        interceptedEffects: 0,
      }),
    })
    b.on('crm.dsl.draft.save', {
      allowed: admin,
      handler: (a) => {
        if (typeof a.source !== 'string' || a.source === '') {
          throw new ApiFailure(400, 'invalid_input', '缺少 source', {
            fieldErrors: [{ field: 'source', reason: 'FieldValueRequired', message: '必填' }],
          })
        }
        this.draft = a.source
        return { id: 'dsv_draft', contentHash: contentHash(this.draft), valid: true, diagnostics: [], assignedIds: [] }
      },
    })
    b.on('crm.dsl.draft.validate', { allowed: admin, handler: () => ({ valid: true, diagnostics: [] }) })
    // 回滚到历史版本（ADR-097）：历史原文存为草稿并返回计划；已有不同的草稿时 409，replaceDraft 时覆盖
    b.on('crm.dsl.rollback', {
      allowed: admin,
      handler: (a) => {
        const no = Number(a.toVersion)
        const src = this.versionSources.get(no)
        if (!src) throw notFound(`DSL 版本 ${no} 不存在`)
        if (no === this.snapshot)
          throw new ApiFailure(400, 'invalid_input', `版本 ${no} 就是当前发布的版本，不需要回滚`)
        // dryRun（ADR-104）：只预览，不写草稿；已有不同的草稿时标记 replacesDraft
        const replacesDraft = this.draft !== this.published && this.draft !== src
        const before = this.draft
        if (replacesDraft && a.replaceDraft !== true && a.dryRun !== true) {
          throw new ApiFailure(
            409,
            'conflict',
            '应用已有未发布的修改；确认放弃这些修改时请选择覆盖草稿（replaceDraft）',
          )
        }
        this.draft = src
        const p = this.planFor()
        const dropped = this.publishedHas('priority') && !this.draftHas('priority')
        const plan = {
          ...p,
          risk: dropped ? 'high' : p.risk,
          summary: dropped ? '本次发布：删除 1 个字段（进入回收站，可恢复）。' : '本次发布：没有结构变化。',
          text: dropped ? '删除字段 priority（进入回收站）' : p.text,
          plan: {
            ...p.plan,
            steps: dropped
              ? [
                  {
                    seq: 1,
                    phase: 'contract',
                    kind: 'trash_column',
                    table: 'opportunity',
                    statements: [],
                    supported: true,
                  },
                ]
              : p.plan.steps,
          },
        }
        if (a.dryRun === true) {
          this.draft = before
          return {
            draft: { contentHash: p.contentHash, valid: true, diagnostics: [] },
            plan,
            trashDays: 30,
            replacesDraft,
          }
        }
        return { draft: { contentHash: p.contentHash, valid: true, diagnostics: [] }, plan, trashDays: 30 }
      },
    })
    b.on('crm.dsl.draft.plan', { allowed: admin, handler: () => this.planFor() })
    b.on('crm.dsl.publish', {
      title: '发布应用',
      risk: 'medium',
      confirm: true,
      allowed: admin,
      handler: (a) => {
        const plan = this.planFor()
        if (typeof a.contentHash === 'string' && a.contentHash !== plan.contentHash) {
          throw new ApiFailure(409, 'conflict', '草稿已变化，请重新生成迁移计划')
        }
        const renamed = this.draftRenames()
        this.published = this.draft
        this.snapshot += 1
        if (renamed) this.aliases.set('competitors', 'rivals')
        const m: MigrationRow = {
          id: migrationId(),
          kind: 'publish',
          status: 'completed',
          risk: plan.risk,
          planText: plan.text,
          createdAt: new Date().toISOString(),
          steps: plan.plan.steps.map((s) => ({
            seq: s.seq,
            phase: s.phase,
            kind: s.kind,
            statements: s.statements,
            status: 'done',
            attempts: 1,
          })),
        }
        m.toVersionNo = this.snapshot
        this.versionSources.set(this.snapshot, this.published)
        this.migrations.unshift(m)
        // 后端 schema.PublishResult：迁移已写入（approved）并在后台执行
        return { migrationId: m.id, status: 'approved', risk: m.risk, planText: m.planText }
      },
    })
    // 后端 schema.Migration；migration.list 的项不含 steps
    const migration = (m: MigrationRow) => ({
      id: m.id,
      kind: m.kind,
      status: m.status,
      risk: m.risk,
      planText: m.planText,
      phase: m.steps.at(-1)?.phase ?? null,
      error: null,
      toVersionNo: m.toVersionNo ?? null,
      createdBy: this.users.admin.id,
      createdAt: m.createdAt,
      startedAt: m.createdAt,
      finishedAt: m.createdAt,
      steps: m.steps.map((s) => ({
        ...s,
        lastError: null,
        progress: null,
        startedAt: m.createdAt,
        finishedAt: m.createdAt,
      })),
    })
    b.on('crm.migration.get', {
      allowed: admin,
      handler: (a) => {
        const m = this.migrations.find((x) => x.id === a.id)
        if (!m) throw notFound('迁移不存在')
        return migration(m)
      },
    })
    // 后端 schema.Version（不含内容）+ summary（ADR-043），版本号降序
    b.on('crm.dsl.versions', {
      allowed: admin,
      handler: () => ({
        items: Array.from({ length: this.snapshot }, (_, i) => this.snapshot - i).map((no) => {
          const m = this.migrations.find((x) => x.toVersionNo === no)
          const at = m?.createdAt ?? new Date(Date.UTC(2026, 11, 1)).toISOString()
          return {
            id: `dsv_published_${no}`,
            versionNo: no,
            parentNo: no > 1 ? no - 1 : null,
            status: no === this.snapshot ? 'published' : 'superseded',
            contentHash: `h${no}`,
            ...(m ? { migrationId: m.id } : {}),
            updatedBy: this.users.admin.id,
            updatedAt: at,
            publishedBy: this.users.admin.id,
            publishedAt: at,
            summary:
              no === 1 ? '本次发布：新增 1 个对象，不影响已有数据。' : '本次发布：修改 1 个对象，不影响已有数据。',
          }
        }),
      }),
    })
    b.on('crm.migration.list', {
      allowed: admin,
      handler: () => ({ items: this.migrations.map((m) => ({ ...migration(m), steps: undefined })) }),
    })
  }

  /** 模拟别名期满（retention.aliasDays 天后）：清理任务删除别名，记录一次清理迁移。 */
  expireAliases(): void {
    if (this.aliases.size === 0) return
    const names = [...this.aliases.keys()]
    this.aliases.clear()
    this.migrations.unshift({
      id: migrationId(),
      kind: 'alias_cleanup',
      status: 'completed',
      risk: 'low',
      planText: `别名期满，移除旧名：${names.join('、')}`,
      createdAt: new Date().toISOString(),
      steps: [
        {
          seq: 1,
          phase: 'contract',
          kind: 'drop_alias',
          status: 'done',
          attempts: 1,
          statements: names.map((n) => `-- drop alias ${n}`),
        },
      ],
    })
  }

  recordsOf(object: string): Rec[] {
    return [...this.table(object).values()]
  }

  findByName(object: string, name: string): Rec {
    const r = this.recordsOf(object).find((x) => x.name === name)
    if (!r) throw new Error(`找不到 ${object}：${name}`)
    return r
  }
}
