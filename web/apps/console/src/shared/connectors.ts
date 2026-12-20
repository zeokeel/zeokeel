// 连接器与企业应用（第 23 章 5.7、ADR-381～386）：前端类型与纯逻辑。接口约定见 r7connfw API 约定。
import { ApiError, type assistantThread } from '@zeokeel/api-client'
import type { useTranslation } from '@zeokeel/i18n'
import { CONNECTORS_PATH, CUSTOM_ANCHOR } from './connectorPaths.ts'

type AssistantQuestion = assistantThread.AssistantQuestion
type ThreadConnectorInfo = assistantThread.ThreadConnectorInfo
type ThreadReauthInfo = assistantThread.ThreadReauthInfo

export type ConnectorStatus = 'available' | 'not_connected' | 'expired' | 'error' | 'not_enabled'
export type ConnectorAction = 'detail' | 'authorize' | 'reauthorize' | 'retry' | 'none'
export type ConnectorMode = 'org' | 'personal'

export interface ConnectorCard {
  name: string
  title: string
  vendor: string
  description: string
  version: string
  /** data:image/svg+xml;base64,…；空时用首字图标。 */
  iconData: string
  abilities: string[]
  status: ConnectorStatus
  statusText: string
  hint: string
  action: ConnectorAction
  mode: ConnectorMode | ''
  modeText: string
  authOptions: Array<{ mode: ConnectorMode; label: string }>
  enabled: boolean
  sessionEnabled?: boolean
  lastUsedAt?: string | null
  /** 随连接器提供的技能（ADR-419）；公司没开通时为空。 */
  skills?: ConnectorSkillItem[]
  /** 技能是否已生效（已开通、打开、已授权）。 */
  skillsActive?: boolean
  /** 没生效时的提示，如“授权飞书后，助理会按这些技能帮你处理飞书里的事”。 */
  skillsHint?: string
}

export interface ConnectorSkillItem {
  key: string
  name: string
  title: string
  description: string
  overview: boolean
}

export interface ConnectorSkillDetail {
  key: string
  title: string
  description?: string
  connector: string
  connectorTitle: string
  content: string
  source?: string
  license?: string
}

/** “我的技能”与管理员技能页里的一组连接器技能。 */
export interface ConnectorSkillGroup {
  name: string
  title: string
  active: boolean
  hint: string
  /** 员工还需要去授权 / 打开（给“去授权”入口）。 */
  needsAction: boolean
  skills: ConnectorSkillItem[]
}

export interface ConnectorMine {
  customAllowed: boolean
  items: ConnectorCard[]
}

export type CallKind = 'read' | 'self_write' | 'outbound'

export interface ConnectorDetail extends ConnectorCard {
  method: string
  groups: { read: string[]; selfWrite: string[]; outbound: string[] }
  recent: Array<{ at: string; summary: string; kind: CallKind; ok: boolean }>
  rules: Array<{ id: string; summary: string; createdAt: string }>
  tech: { version: string; license: string; vendor: string; domains: string[] }
}

/** org_disabled：公司还没有开通（如钉钉的命令行访问），员工自己完成不了，可以通知管理员（ADR-404）。 */
export type AuthStatus = 'pending' | 'done' | 'expired' | 'denied' | 'failed' | 'org_disabled'

export interface AuthPrompt {
  state: string
  status: 'pending' | 'done'
  kind: 'device' | 'qrcode' | 'link' | 'none'
  /** 分步授权的当前步骤（飞书：先关联应用再登录，ADR-493）；单步时没有。 */
  step?: 'link_app' | 'sign_in'
  url?: string
  qrData?: string
  userCode?: string
  expiresAt?: string
  card?: ConnectorCard
}

export interface AuthPoll {
  status: AuthStatus
  message?: string
  card?: ConnectorCard
  /** 进入下一步时的新提示（之后用它的 state 查询）。 */
  next?: AuthPrompt
}

export type GrantSubject = 'all' | 'department' | 'group'

export interface Grant {
  subjectType: GrantSubject
  subjectId?: string
  label: string
}

export type EnterpriseAppKind = 'wecom' | 'dingtalk' | 'feishu' | 'wecom_bot' | 'wechat_mp'

export interface CatalogItem {
  name: string
  title: string
  vendor: string
  description: string
  version: string
  license: string
  iconData: string
  versions: Array<{ version: string; importedAt: string; current: boolean }>
  problems: string[]
  enterpriseApp: { kind: EnterpriseAppKind; title: string; configured: boolean } | null
  supportsPersonal: boolean
  supportsOrg: boolean
  grants: Grant[]
  /** enabled：管理员没有关闭（旧后端没有这一项时视为启用，ADR-493）。 */
  options: { enabled?: boolean; allowPersonalAuth: boolean; allowSessionRule: boolean }
  usage: { connected: number; calls7d: number; outbound7d: number }
  skills?: ConnectorSkillItem[]
}

export interface Catalog {
  dir: string
  importCommand: string
  items: CatalogItem[]
}

export interface ReachCheck {
  ok: boolean
  items: Array<{ domain: string; ok: boolean; message: string }>
}

export type AppKind = 'wecom' | 'dingtalk' | 'feishu' | 'wechat_mp'
export type UseKey = 'login' | 'directory' | 'notify' | 'connector' | 'bot'

export interface AppUse {
  key: UseKey
  label: string
  state: 'on' | 'off' | 'na'
  detail: string
  link?: string
}

export interface EnterpriseApp {
  kind: AppKind
  title: string
  configured: boolean
  idpId?: string | null
  idpName?: string
  appId: string
  hasSecret: boolean
  agentId?: string
  corpId?: string
  domain?: string
  hasContactSecret?: boolean
  bot?: { botId: string; hasSecret: boolean }
  uses: AppUse[]
}

export interface AppCheck {
  ok: boolean
  items: Array<{ key: 'app' | 'bot'; label: string; ok: boolean; message: string }>
}

export const CONNECTORS_KEY = ['platform.connector.mine'] as const
export const CATALOG_KEY = ['platform.connector.catalog'] as const
export const APPS_KEY = ['platform.enterprise_app.list'] as const

// 员工页与锚点（第 23.5.7.1 节）放在 paths.ts：routes.tsx 随首屏加载，只能引用轻量常量。
export {
  CONNECTORS_PATH,
  CUSTOM_ANCHOR,
  legacyMcpTarget,
  WECHAT_ANCHOR,
  WECHAT_CARD_PATH,
} from './connectorPaths.ts'
/** 登录方式页：飞书、钉钉、企业微信的应用凭据在这里填（用户追加 3，ADR-421）。 */
export const APPS_PATH = '/admin/login-methods'
/** 企业机器人：企业微信智能机器人、微信服务号的凭据在机器人的渠道设置里填。 */
export const BOTS_PATH = '/admin/integrations/bots'

/** 这项凭据是不是 "登录方式" 里那份应用凭据（飞书、钉钉、企业微信）。 */
export function appCredentialFromLogin(kind: EnterpriseAppKind): boolean {
  return kind === 'feishu' || kind === 'dingtalk' || kind === 'wecom'
}

/** 没配置时去哪里填：飞书 / 钉钉 / 企业微信去登录方式，智能机器人与服务号去企业机器人。 */
export function appCredentialPath(kind: EnterpriseAppKind): string {
  return appCredentialFromLogin(kind) ? APPS_PATH : BOTS_PATH
}
export const CATALOG_PATH = '/admin/integrations/connectors'

export type Tone = 'success' | 'neutral' | 'warning' | 'error'

/** 状态点颜色：可用绿、未连接灰、过期橙、出错红、未开通灰。 */
export function statusTone(s: ConnectorStatus): Tone {
  switch (s) {
    case 'available':
      return 'success'
    case 'expired':
      return 'warning'
    case 'error':
      return 'error'
    default:
      return 'neutral'
  }
}

const FALLBACK: Record<ConnectorStatus, ConnectorAction> = {
  available: 'detail',
  not_connected: 'authorize',
  expired: 'reauthorize',
  error: 'retry',
  not_enabled: 'none',
}

/** 卡片主按钮：管理员未开通时永远没有按钮；服务端没给时按状态兜底。 */
export function cardPrimary(c: ConnectorCard): ConnectorAction {
  if (c.status === 'not_enabled') return 'none'
  return c.action === 'none' ? FALLBACK[c.status] : c.action
}

/** 授权倒计时（m:ss）；没有到期时间时返回 undefined。 */
export function authCountdown(
  expiresAt: string | undefined,
  now: number,
): { seconds: number; text: string } | undefined {
  if (!expiresAt) return undefined
  const t = Date.parse(expiresAt)
  if (Number.isNaN(t)) return undefined
  const seconds = Math.max(0, Math.floor((t - now) / 1000))
  return { seconds, text: `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, '0')}` }
}

export const isAuthFinal = (s: AuthStatus) => s !== 'pending'
export const isAuthDone = (s: AuthStatus) => s === 'done'

/** 开放范围：全员 / 部分（部门、用户组）。没有设置 = 全员（ADR-493）；停用连接器用 "启用" 开关。 */
export function grantMode(grants: readonly Grant[]): 'all' | 'some' | 'none' {
  if (grants.length === 0 || grants.some((g) => g.subjectType === 'all')) return 'all'
  return 'some'
}

/** platform.connector.grant.set 的参数：全员只传一项；否则去掉重复、没选对象与 all 项。 */
export function grantArgs(name: string, all: boolean, grants: readonly Grant[]) {
  if (all) return { name, grants: [{ subjectType: 'all' as const }] }
  const seen = new Set<string>()
  const out: Array<{ subjectType: GrantSubject; subjectId: string }> = []
  for (const g of grants) {
    if (g.subjectType === 'all' || !g.subjectId) continue
    const k = `${g.subjectType}:${g.subjectId}`
    if (seen.has(k)) continue
    seen.add(k)
    out.push({ subjectType: g.subjectType, subjectId: g.subjectId })
  }
  return { name, grants: out }
}

/** 企业应用 "用于" 清单：开启数 / 适用数（na 不计）。 */
export function usesSummary(uses: readonly AppUse[]): { on: number; total: number } {
  const applicable = uses.filter((u) => u.state !== 'na')
  return { on: applicable.filter((u) => u.state === 'on').length, total: applicable.length }
}

/** 首字图标的字。 */
/** 企业应用编辑弹窗的标题："配置飞书" / "修改飞书的凭据"。 */
export function appEditTitle(
  t: ReturnType<typeof useTranslation>['t'],
  app: Pick<EnterpriseApp, 'title' | 'configured'>,
): string {
  return t(app.configured ? 'integrationsPage.app.editTitle' : 'integrationsPage.app.configureTitle', {
    title: app.title,
  })
}

export function initialOf(title: string): string {
  return [...title.trim()][0]?.toUpperCase() ?? '?'
}

/** 合并单张卡片到列表缓存（授权、开关、断开后就地更新）。 */
export function replaceCard(list: ConnectorMine | undefined, c: ConnectorCard): ConnectorMine | undefined {
  if (!list) return list
  return { ...list, items: list.items.map((x) => (x.name === c.name ? { ...x, ...c } : x)) }
}

export interface AppForm {
  appId?: string
  secret?: string
  agentId?: string
  corpId?: string
  domain?: string
  contactSecret?: string
  botId?: string
  botSecret?: string
}

/** 开启扫码登录前的提示：在厂商后台登记的回调地址与可信域名（没有身份源时返回 undefined）。 */
export function loginSetupInfo(
  origin: string,
  app: Pick<EnterpriseApp, 'idpId'>,
): { callback: string; host: string } | undefined {
  if (!app.idpId) return undefined
  const base = origin.replace(/\/+$/, '')
  let host = base
  try {
    host = new URL(base).host
  } catch {
    // origin 不是完整地址时原样显示
  }
  return { callback: `${base}/auth/im/${app.idpId}/callback`, host }
}

/** 保存参数：只传有值的字段；密钥留空不修改。 */
export function appSaveArgs(kind: EnterpriseApp['kind'], f: AppForm): Record<string, string> {
  const out: Record<string, string> = { kind }
  for (const [k, v] of Object.entries(f)) {
    const s = typeof v === 'string' ? v.trim() : ''
    if (s) out[k] = s
  }
  return out
}

/** 自定义连接（个人 MCP）在会话菜单里需要的字段。 */
export interface SessionMcpServer {
  id: string
  title: string
  enabled: boolean
  sessionEnabled?: boolean
  lastError?: string | null
  /** 在电脑环境里运行的连接：安装状态（ADR-413）。 */
  stdio?: { installState: 'installing' | 'ready' | 'failed'; needsInstall: boolean } | null
}

/** 菜单里的自定义连接：failed 为在电脑环境里运行的连接没装好（install）或没能启动（start），不能在对话里用。 */
export type SessionMcpItem<S extends SessionMcpServer = SessionMcpServer> = S & { failed?: 'install' | 'start' }

/**
 * 命令型连接的失败：安装失败（需要安装的）/ 启动失败（直接运行已有程序的安装失败，或上次启动出错）；
 * 与 "我的连接器" 卡片的 stdioFailKeys 口径一致（r7 遗留 3）。网络地址的连接不在这里判断。
 */
function stdioFailure(s: SessionMcpServer): 'install' | 'start' | undefined {
  const st = s.stdio
  if (!st) return undefined
  if (st.installState === 'failed') return st.needsInstall ? 'install' : 'start'
  if (st.installState === 'ready' && s.lastError) return 'start'
  return undefined
}

/**
 * "本次对话使用的连接器"（第 23.5.7.1 节，ADR-386；入口在输入框工具行、附件按钮旁边，ADR-444）：
 * 可用且员工没关掉的连接器 + 已启用的自定义连接；off 为本次对话里关掉的数量；active 为工具行显示的小图标；
 * authorize 为需要你授权的连接器。
 */
export function sessionMenu<S extends SessionMcpServer>(
  connectors: readonly ConnectorCard[],
  mcp: { allowed: boolean; servers: readonly S[] } | undefined,
) {
  const cs = connectors.filter((c) => c.status === 'available' && c.enabled)
  const custom: SessionMcpItem<S>[] = (mcp?.allowed ? mcp.servers.filter((s) => s.enabled) : []).map((s) => {
    const failed = stdioFailure(s)
    return failed ? { ...s, failed } : s
  })
  const off =
    cs.filter((c) => c.sessionEnabled === false).length +
    custom.filter((s) => !s.failed && s.sessionEnabled === false).length
  const active: SessionActiveItem[] = [
    ...cs
      .filter((c) => c.sessionEnabled !== false)
      .map((c) => ({ key: c.name, kind: 'connector' as const, title: c.title, iconData: c.iconData })),
    ...custom
      .filter((s) => !s.failed && s.sessionEnabled !== false)
      .map((s) => ({ key: s.id, kind: 'custom' as const, title: s.title, iconData: '' })),
  ]
  // 公司已开通、你还没授权或授权已过期的连接器：菜单里给 "去授权"
  const authorize = connectors.filter((c) => c.enabled && (c.status === 'not_connected' || c.status === 'expired'))
  return {
    connectors: cs,
    custom,
    off,
    active,
    authorize,
    empty: cs.length === 0 && custom.length === 0 && authorize.length === 0,
  }
}

export interface SessionActiveItem {
  key: string
  kind: 'connector' | 'custom'
  title: string
  /** 连接器包内图标（data:image/…）；自定义连接为空，用首字图标。 */
  iconData: string
}

/** 自定义连接 "去查看"：连接器页自定义连接分组里对应的卡片（?mcp=<id> 滚动并高亮）。 */
export function customConnectionPath(id: string): string {
  return `${CONNECTORS_PATH}?mcp=${encodeURIComponent(id)}#${CUSTOM_ANCHOR}`
}

// ---------- 对话里的连接器卡片（第 23.5.3 节，ADR-401～404）----------

/** "需要连接"问题的回答值（服务端协议）：授权完成后平台自动以"已连接，继续"回答；员工也可以选"这次不用"。 */
export const CONNECT_ANSWER = { done: '已连接，继续', skip: '这次不用' } as const

/** 需要连接 / 重新授权的问题 → 连接器名称、标题；其他问题返回 undefined。 */
export function connectQuestionOf(q: AssistantQuestion): { name: string; title: string; reauth: boolean } | undefined {
  if (q.kind !== 'connector_connect' && q.kind !== 'connector_reauth') return undefined
  if (!q.connector || !q.connectorTitle) return undefined
  return { name: q.connector, title: q.connectorTitle, reauth: q.kind === 'connector_reauth' }
}

export function connectDoneKey(summary: string): 'connected' | 'skipped' | 'answered' {
  if (summary === CONNECT_ANSWER.done) return 'connected'
  if (summary === CONNECT_ANSWER.skip) return 'skipped'
  return 'answered'
}

export interface ConnectorStepNotice {
  key: string
  /** not_enabled：公司没开通（无按钮）；off：你关掉了；wechat：微信里不能授权；reauth：自定义连接过期。 */
  kind: 'not_enabled' | 'off' | 'wechat' | 'reauth'
  title: string
  url?: string
}

/** 一组步骤里需要员工知道的连接情况（同一连接器只提示一次）。需要连接 / 重新授权由问题卡处理，这里不重复。 */
export function connectorStepNotices(
  steps: ReadonlyArray<{ connector?: ThreadConnectorInfo | undefined; reauth?: ThreadReauthInfo | undefined }>,
): ConnectorStepNotice[] {
  const out: ConnectorStepNotice[] = []
  const seen = new Set<string>()
  const push = (n: ConnectorStepNotice) => {
    if (seen.has(n.key)) return
    seen.add(n.key)
    out.push(n)
  }
  for (const s of steps) {
    const c = s.connector
    if (c) {
      if (c.status === 'not_enabled' || c.status === 'off') push({ key: `c:${c.name}`, kind: c.status, title: c.title })
      else if (c.wechat && (c.status === 'not_connected' || c.status === 'expired'))
        push({ key: `c:${c.name}`, kind: 'wechat', title: c.title })
    }
    const r = s.reauth
    if (r) push({ key: `r:${r.connectionId}`, kind: 'reauth', title: r.connection, ...(r.url ? { url: r.url } : {}) })
  }
  return out
}

/** auth.start 返回"公司还没有开通"（details.reason = connector_org_disabled）。 */
export function isOrgDisabledError(e: unknown): boolean {
  return e instanceof ApiError && e.body.details?.reason === 'connector_org_disabled'
}

export const CONNECTOR_SKILL_GET = 'platform.connector.skill.get'

/** 员工的连接器技能分组：只列开放给本人、带技能的连接器；已生效的排前面（ADR-419）。 */
export function employeeSkillGroups(mine: ConnectorMine | undefined): ConnectorSkillGroup[] {
  const out: ConnectorSkillGroup[] = []
  for (const c of mine?.items ?? []) {
    if (c.status === 'not_enabled' || !c.skills?.length) continue
    const active = c.skillsActive === true
    out.push({
      name: c.name,
      title: c.title,
      active,
      hint: active ? '' : (c.skillsHint ?? ''),
      needsAction: !active,
      skills: c.skills,
    })
  }
  return out.sort((a, b) => Number(b.active) - Number(a.active))
}

/** 管理员看到的连接器技能分组：已导入的全部连接器（与是否开通无关）。 */
export function catalogSkillGroups(catalog: Catalog | undefined): ConnectorSkillGroup[] {
  return (catalog?.items ?? [])
    .filter((c) => (c.skills?.length ?? 0) > 0)
    .map((c) => ({ name: c.name, title: c.title, active: true, hint: '', needsAction: false, skills: c.skills ?? [] }))
}
