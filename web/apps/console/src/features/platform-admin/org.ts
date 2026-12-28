// 岗位、用户岗位、汇报线、LDAP 同步配置与离职交接的表单逻辑（规格第 9 章、第 12 章；ADR-070、076、078）。
import type {
  HandoverInput,
  IdpSyncSettings,
  LdapDepartmentFrom,
  Position,
  PositionCreateInput,
  PositionUpdateInput,
  UserSetPositionsInput,
} from '@zeokeel/api-client'

export interface PositionForm {
  code: string
  name: string
  level: number
}

export function positionInput(f: PositionForm): PositionCreateInput {
  return { code: f.code.trim(), name: f.name.trim(), level: Math.trunc(f.level ?? 0) }
}

/** 修改岗位：只提交改动的字段。 */
export function positionPatch(p: Position, f: PositionForm): PositionUpdateInput {
  const v = positionInput(f)
  const out: PositionUpdateInput = { id: p.id }
  if (v.code !== p.code) out.code = v.code
  if (v.name !== p.name) out.name = v.name
  if (v.level !== p.level) out.level = v.level
  return out
}

export interface UserPositionRow {
  positionId: string
  departmentId?: string | undefined
  isPrimary: boolean
}

/** 用户岗位表单 → platform.user.set_positions：去掉空行与重复行；恰好一个主岗位（没有时取第一个）。 */
export function userPositionsInput(userId: string, rows: readonly UserPositionRow[]): UserSetPositionsInput {
  const seen = new Set<string>()
  const ps: UserSetPositionsInput['positions'] = []
  let primary = false
  for (const r of rows) {
    if (!r.positionId) continue
    const k = `${r.positionId}/${r.departmentId ?? ''}`
    if (seen.has(k)) continue
    seen.add(k)
    const isPrimary = r.isPrimary && !primary
    if (isPrimary) primary = true
    ps.push({ positionId: r.positionId, ...(r.departmentId ? { departmentId: r.departmentId } : {}), isPrimary })
  }
  const first = ps[0]
  if (!primary && first) first.isPrimary = true
  return { userId, positions: ps }
}

export interface LineUser {
  id: string
  displayName: string
  managerId?: string | null
}

/** 汇报线：从 startId（直属上级）开始逐级向上，遇到循环或达到 max 层即停止。 */
export function reportingLine(
  startId: string | null | undefined,
  get: (id: string) => LineUser | undefined,
  max = 8,
): LineUser[] {
  const out: LineUser[] = []
  const seen = new Set<string>()
  let id = startId ?? undefined
  while (id && !seen.has(id) && out.length < max) {
    seen.add(id)
    const u = get(id)
    if (!u) break
    out.push(u)
    id = u.managerId ?? undefined
  }
  return out
}

// ---------- LDAP ----------

export interface LdapForm {
  url: string
  startTls: boolean
  bindDn: string
  baseDn: string
  userFilter: string
  subjectAttr: string
  usernameAttr: string
  emailAttr: string
  nameAttr: string
  departmentFrom: LdapDepartmentFrom
  groupFilter: string
  departmentAttr: string
  managerAttr: string
  leaderAttr: string
  syncUserFilter: string
  titleAttr: string
  disabledAttr: string
  pageSize?: number | undefined
  syncEnabled: boolean
  schedule: string
  rootDepartment: string
  handoverTo: 'manager' | 'none'
  managerFrom: 'explicit' | 'deptLeader'
  /** 职务 → 岗位编码（config.positionMap）；配置后同步按映射整体替换人员岗位（ADR-079）。 */
  positionMap: PositionMapRow[]
  /** 账号关联与 CA 证书（ADR-550）。 */
  linkEmail: boolean
  emailVerified: boolean
  linkUsername: boolean
  existingUsersOnly: boolean
  caCert: string
}

/** positionMap 编辑表格的一行。 */
export interface PositionMapRow {
  title: string
  code: string
}

type Obj = Record<string, unknown>
const str = (v: unknown) => (typeof v === 'string' ? v : '')
const obj = (v: unknown): Obj => (v && typeof v === 'object' && !Array.isArray(v) ? (v as Obj) : {})

/** 身份源的 config 与 sync → LDAP 表单。 */
export function ldapForm(config: Obj, sync: Obj | null | undefined): LdapForm {
  const a = obj(config.attributes)
  const s = obj(sync)
  const df = str(config.departmentFrom)
  return {
    url: str(config.url),
    startTls: config.startTls === true,
    bindDn: str(config.bindDn),
    baseDn: str(config.baseDn),
    userFilter: str(config.userFilter),
    subjectAttr: str(a.subject),
    usernameAttr: str(a.username),
    emailAttr: str(a.email),
    nameAttr: str(a.name),
    departmentFrom: df === 'attribute' || df === 'group' ? df : 'ou',
    groupFilter: str(config.groupFilter),
    departmentAttr: str(a.department),
    managerAttr: str(a.manager),
    leaderAttr: str(a.leader),
    syncUserFilter: str(config.syncUserFilter),
    titleAttr: str(a.title),
    disabledAttr: str(a.disabled),
    pageSize: typeof config.pageSize === 'number' ? config.pageSize : undefined,
    syncEnabled: s.enabled === true,
    schedule: str(s.schedule),
    rootDepartment: str(s.rootDepartment),
    handoverTo: s.handoverTo === 'manager' ? 'manager' : 'none',
    managerFrom: s.managerFrom === 'deptLeader' ? 'deptLeader' : 'explicit',
    positionMap: Object.entries(obj(config.positionMap))
      .filter((e): e is [string, string] => typeof e[1] === 'string')
      .map(([title, code]) => ({ title, code })),
    linkEmail: config.linkEmail === true,
    emailVerified: config.emailVerified === true,
    linkUsername: config.linkUsername === true,
    existingUsersOnly: config.existingUsersOnly === true,
    caCert: str(config.caCert),
  }
}

/** positionMap 行 → 对象：去空格，丢弃职务或编码为空的行；没有行时为 undefined。 */
function positionMapOf(rows: readonly PositionMapRow[] | undefined): Record<string, string> | undefined {
  const out: Record<string, string> = {}
  for (const r of rows ?? []) {
    const title = (r?.title ?? '').trim()
    const code = (r?.code ?? '').trim()
    if (title && code) out[title] = code
  }
  return Object.keys(out).length > 0 ? out : undefined
}

/** 写入或删除（空值）一个键。 */
function put(o: Obj, k: string, v: unknown) {
  if (v === undefined || v === null || (typeof v === 'string' && v.trim() === '')) delete o[k]
  else o[k] = typeof v === 'string' ? v.trim() : v
}

/** LDAP 表单 → platform.idp.create / update 的 config 与 sync；保留原配置中表单没有的项（如账号关联规则）。 */
export function ldapInput(f: LdapForm, original: Obj = {}): { config: Obj; sync: IdpSyncSettings | null } {
  const config: Obj = { ...original }
  const attrs: Obj = { ...obj(original.attributes) }
  put(config, 'url', f.url)
  put(config, 'startTls', f.startTls || undefined)
  put(config, 'bindDn', f.bindDn)
  put(config, 'baseDn', f.baseDn)
  put(config, 'userFilter', f.userFilter)
  put(attrs, 'subject', f.subjectAttr)
  put(attrs, 'username', f.usernameAttr)
  put(attrs, 'email', f.emailAttr)
  put(attrs, 'name', f.nameAttr)
  put(attrs, 'department', f.departmentFrom === 'attribute' ? f.departmentAttr : undefined)
  put(attrs, 'manager', f.managerAttr)
  put(attrs, 'leader', f.leaderAttr)
  put(attrs, 'title', f.titleAttr)
  put(attrs, 'disabled', f.disabledAttr)
  config.attributes = attrs
  put(config, 'departmentFrom', f.departmentFrom)
  put(config, 'groupFilter', f.departmentFrom === 'group' ? f.groupFilter : undefined)
  put(config, 'syncUserFilter', f.syncUserFilter)
  put(config, 'pageSize', f.pageSize ? Math.trunc(f.pageSize) : undefined)
  put(config, 'positionMap', positionMapOf(f.positionMap))
  put(config, 'linkEmail', f.linkEmail || undefined)
  put(config, 'emailVerified', f.emailVerified || undefined)
  put(config, 'linkUsername', f.linkUsername || undefined)
  put(config, 'existingUsersOnly', f.existingUsersOnly || undefined)
  put(config, 'caCert', f.caCert)
  if (!f.syncEnabled) return { config, sync: null }
  const sync: IdpSyncSettings = { provider: 'ldap', enabled: true }
  if (f.schedule.trim()) sync.schedule = f.schedule.trim()
  if (f.rootDepartment.trim()) sync.rootDepartment = f.rootDepartment.trim()
  sync.handoverTo = f.handoverTo
  sync.managerFrom = f.managerFrom
  return { config, sync }
}

// ---------- 企业微信 / 钉钉组织同步（kind = oidc 的 sync） ----------

export interface OidcSyncForm {
  syncEnabled: boolean
  provider: 'wecom' | 'dingtalk'
  /** 企业微信的企业 ID（corpId）。 */
  corpId: string
  rootDepartment: string
  schedule: string
  handoverTo: 'manager' | 'none'
  managerFrom: 'explicit' | 'deptLeader'
}

/** OIDC 身份源的 sync → 同步设置表单。 */
export function oidcSyncForm(sync: Obj | null | undefined): OidcSyncForm {
  const s = obj(sync)
  return {
    syncEnabled: s.enabled === true,
    provider: s.provider === 'dingtalk' ? 'dingtalk' : 'wecom',
    corpId: str(s.corpId),
    rootDepartment: str(s.rootDepartment),
    schedule: str(s.schedule),
    handoverTo: s.handoverTo === 'manager' ? 'manager' : 'none',
    managerFrom: s.managerFrom === 'deptLeader' ? 'deptLeader' : 'explicit',
  }
}

/** 同步设置表单 → platform.idp.create / update 的 sync；关闭同步时为 null。 */
export function oidcSyncInput(f: OidcSyncForm): IdpSyncSettings | null {
  if (!f.syncEnabled) return null
  const sync: IdpSyncSettings = { provider: f.provider, enabled: true }
  if (f.provider === 'wecom' && f.corpId.trim()) sync.corpId = f.corpId.trim()
  if (f.rootDepartment.trim()) sync.rootDepartment = f.rootDepartment.trim()
  if (f.schedule.trim()) sync.schedule = f.schedule.trim()
  sync.handoverTo = f.handoverTo
  sync.managerFrom = f.managerFrom
  return sync
}

// ---------- 离职交接 ----------

export interface HandoverForm {
  fromUser: string
  toUser: string
  owner: boolean
  tasks: boolean
  shares: boolean
  roleBindings: boolean
  apps?: string[] | undefined
}

export function handoverInput(f: HandoverForm, preview = false): HandoverInput {
  const out: HandoverInput = {
    userId: f.fromUser,
    toUserId: f.toUser,
    scope: { owner: f.owner, tasks: f.tasks, shares: f.shares, roleBindings: f.roleBindings },
  }
  if (f.apps && f.apps.length > 0) out.apps = [...f.apps]
  if (preview) out.preview = true
  return out
}

/**
 * 交接失败后的处理方式：后台任务已失败或被取消时重试原任务（platform.job.retry，已完成的应用不重复处理）；
 * 任务仍在排队或执行（队列自动重试中）时等待；读不到任务时重新发起同样的交接；交接未失败时不需要。
 */
export function handoverRetryMode(
  handoverStatus: string,
  jobStatus: string | undefined,
): 'retry' | 'auto' | 'restart' | 'none' {
  if (handoverStatus !== 'failed') return 'none'
  if (jobStatus === 'failed' || jobStatus === 'cancelled') return 'retry'
  if (jobStatus === 'queued' || jobStatus === 'running') return 'auto'
  return 'restart'
}
