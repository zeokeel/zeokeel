// 平台管理、应用管理、记录页与个人设置使用的能力的输入 / 输出类型（规格第 10.4、10.13 节）。
// 结构以后端 internal/ 中能力的 inputSchema / outputSchema 为准。

import type { AssistantSystemStatus } from './assistantAdmin.ts'
import type { Risk } from './platform.ts'

// ---------- 身份源（platform.idp.*，后端 internal/platform/idp.go；第 9.4 节） ----------

/** 身份源类型；wecom / dingtalk / feishu 为厂商登录适配器（ADR-083）。 */
export type IdpKind = 'oidc' | 'ldap' | 'wecom' | 'dingtalk' | 'feishu'

/** 组织同步配置（idp.sync，第 9.4 节）。 */
export interface IdpSyncConfig {
  enabled: boolean
  provider: 'wecom' | 'dingtalk' | 'feishu' | 'ldap'
  corpId?: string
  rootDepartment?: string
  /** 5 段 cron。 */
  schedule?: string
}

/** 首次登录时关联已有本地账号的规则（OIDC 与 LDAP 共用，后端 platform/idpconfig.go LinkRules）。 */
export interface IdpLinkRules {
  /** 不自动创建用户，未能关联时拒绝登录。 */
  existingUsersOnly?: boolean
  /** 按已验证的 email 关联。 */
  linkEmail?: boolean
  /** 按用户名关联（只应对用户名由企业统一分配的 IdP 开启）。 */
  linkUsername?: boolean
}

/** kind = oidc 的 config（规格第 9.1.1 节）；客户端密钥经 secret 单独提交。 */
export interface OidcConfig extends IdpLinkRules {
  issuer: string
  clientId: string
  scopes?: string[]
  endpoints?: {
    authorizationEndpoint: string
    tokenEndpoint: string
    jwksUri: string
    userinfoEndpoint?: string
    idTokenSigningAlgValuesSupported?: string[]
  }
  /** 声明名映射；subject 默认 sub（钉钉为 unionid）。 */
  claims?: { subject?: string; username?: string; email?: string; emailVerified?: string; name?: string }
  useUserInfo?: boolean
  tokenAuthMethod?: string
}

/** kind = ldap 的 config；服务账号绑定密码经 secret 单独提交。 */
export interface LdapConfig extends IdpLinkRules {
  url: string
  startTls?: boolean
  allowInsecure?: boolean
  bindDn?: string
  baseDn: string
  userFilter?: string
  attributes?: { subject?: string; username?: string; email?: string; name?: string }
  emailVerified?: boolean
}

/** kind = wecom | dingtalk | feishu 的 config（规格第 9.1.2 节，后端 platform/idpconfig_im.go IMConfig）。 */
export interface ImIdpConfig extends IdpLinkRules {
  /** 企业微信 corpId、钉钉 AppKey、飞书 App ID。 */
  clientId: string
  /** 企业微信必填；钉钉开启工作通知时必填。 */
  agentId?: string
  /** 钉钉企业 corpId（可选）。 */
  corpId?: string
  /** 飞书：feishu | lark。 */
  domain?: 'feishu' | 'lark'
  /** 飞书外部身份字段。 */
  subjectField?: 'user_id' | 'union_id' | 'open_id'
  qrLogin?: boolean
  inAppLogin?: boolean
  /** 个人工作通知（ADR-084）。 */
  messaging?: boolean
  messageKinds?: Array<'approval' | 'mention' | 'automation' | 'system'>
  emailVerified?: boolean
}

export interface IdpItem {
  id: string
  name: string
  kind: IdpKind
  enabled: boolean
  /** 种类相关的配置（OIDC：issuer、clientId、scopes…；LDAP：url、baseDn…），不含密钥。 */
  config: Record<string, unknown>
  /** 是否已设置密钥（OIDC client_secret、LDAP 绑定密码）；密钥本身不返回。 */
  hasSecret: boolean
  sync?: Record<string, unknown> | null
  /** 已关联的用户数。 */
  linkedUsers: number
}

export interface IdpListOutput {
  items: IdpItem[]
}

/** platform.idp.create 的输入。 */
export interface IdpCreateInput {
  name: string
  kind: IdpKind
  enabled?: boolean
  config: Record<string, unknown>
  secret?: string
  sync?: IdpSyncConfig
}

/** platform.idp.update 的输入：省略的键不修改；secret 为 null 清除密钥。 */
export interface IdpUpdateInput {
  id: string
  name?: string
  enabled?: boolean
  config?: Record<string, unknown>
  secret?: string | null
  sync?: IdpSyncConfig | null
}

/** platform.idp.sync（job）的输出。 */
export interface IdpSyncOutput {
  jobId: string
  status: 'queued' | 'running'
}

// ---------- OAuth 客户端与服务账号（platform.oauth.client.*，后端 internal/platform/oauthclients.go；第 9.3、9.5 节） ----------

export type OAuthClientKind = 'first_party' | 'registered' | 'cimd' | 'service'

export type TokenEndpointAuthMethod = 'none' | 'client_secret_basic' | 'private_key_jwt'

export interface OAuthClientItem {
  id: string
  name: string
  kind: OAuthClientKind
  status: 'active' | 'revoked'
  tokenEndpointAuthMethod: TokenEndpointAuthMethod
  redirectUris: string[]
  /** 服务账号（kind = service）对应的服务用户。 */
  serviceUserId?: string
  createdAt?: string
  createdBy?: string
}

export interface OAuthClientListInput {
  kind?: OAuthClientKind
  status?: 'active' | 'revoked'
}

export interface OAuthClientListOutput {
  items: OAuthClientItem[]
}

/**
 * platform.oauth.client.create：kind = service 创建服务账号（client_credentials；给出 jwks 时为 private_key_jwt，
 * 否则 client_secret_basic）；kind = registered 由管理员登记的授权码客户端（redirectUris 必填，confidential 时发放密钥）。
 */
export interface OAuthClientCreateInput {
  name: string
  kind: 'registered' | 'service'
  redirectUris?: string[]
  confidential?: boolean
  jwks?: { keys: Record<string, unknown>[] }
}

/** clientSecret 只在创建时返回一次。 */
export interface OAuthClientCreateOutput extends Omit<OAuthClientItem, 'redirectUris'> {
  redirectUris?: string[]
  clientSecret?: string
}

/** platform.oauth.client.revoke 的输出；吊销服务客户端时同时停用其服务用户。 */
export interface OAuthClientRevokeOutput {
  id: string
  status: 'revoked'
  serviceUserDisabled?: string
}

export type McpStage = 'off' | 'readonly' | 'write_confirm' | 'write'

/** 平台设置 mcp.client_policy 的一项（后端 platform/settings.go）。 */
export interface ClientPolicyEntry {
  apps?: string[]
  maxStage: McpStage
}

/** platform.oauth.client.policy.get 的输出：clientId → 策略（给出 clientId 时只含该客户端）。 */
export interface ClientPolicyGetOutput {
  policies: Record<string, ClientPolicyEntry>
}

/** platform.oauth.client.policy.update 的输入与输出：policy 为 null 表示清除。 */
export interface ClientPolicy {
  clientId: string
  policy: ClientPolicyEntry | null
}

// ---------- 我的授权（platform.consent.list / revoke，后端 internal/platform/consent.go） ----------

export interface ConsentItem {
  clientId: string
  clientName: string
  clientKind?: string
  resource: string
  app?: string
  scopes: string[]
  grantedAt: string
}

export interface ConsentListOutput {
  items: ConsentItem[]
}

/** 撤销某客户端对某资源的授权。 */
export interface ConsentRevokeInput {
  clientId: string
  resource: string
}

export interface ConsentRevokeOutput {
  clientId: string
  resource: string
  revoked: boolean
}

// ---------- 审计（platform.audit.query，后端 internal/platform/audit.go；第 10.8 节） ----------

export type AuditOutcome = 'ok' | 'denied' | 'invalid' | 'error' | 'confirm_required'

export interface AuditQueryInput {
  app?: string
  userId?: string
  clientId?: string
  capabilityId?: string
  outcome?: AuditOutcome
  from?: string
  to?: string
  limit?: number
  cursor?: string
}

export interface AuditEntry {
  id: string
  at: string
  userId?: string | null
  clientId?: string | null
  channel?: string | null
  capabilityId: string
  outcome: AuditOutcome | (string & {})
  /** 已脱敏的参数。 */
  args?: unknown
  resultSummary?: unknown
  objectId?: string
  recordIds?: string[]
  /** 读审计记录的字段（第 8.10 节）。 */
  fieldReads?: string[]
  durationMs?: number | null
  traceId?: string | null
}

export interface AuditQueryOutput {
  items: AuditEntry[]
  nextCursor?: string
}

// ---------- 平台任务（platform.job.*，后端 internal/platform/jobs.go；第 11.6 节） ----------

export type JobStatus = 'queued' | 'running' | 'succeeded' | 'failed' | 'cancelled'

export interface JobItem {
  id: string
  queue: string
  kind: string
  app?: string | null
  status: JobStatus | (string & {})
  attempts?: number
  maxAttempts?: number
  /** 任务自定义的进度（任意 JSON）。 */
  progress?: unknown
  result?: unknown
  lastError?: string | null
  createdBy?: string | null
  createdAt: string
  runAt?: string
  finishedAt?: string | null
}

export interface JobListInput {
  app?: string
  kind?: string
  status?: JobStatus
  createdBy?: string
  /** 排除 system 账户提交到 maintenance 队列的定时维护任务。 */
  excludeMaintenance?: boolean
  limit?: number
  cursor?: string
}

export interface JobListOutput {
  items: JobItem[]
  nextCursor?: string
}

// ---------- 系统状态（platform.system.status，后端 internal/platform/system.go；第 15 章） ----------

export interface SystemInstance {
  id: string
  hostname: string
  alive: boolean
  version?: string
  roles?: string[]
  startedAt?: string
  lastSeen?: string
  /** 各应用已加载的快照号。 */
  loaded?: Record<string, unknown>
}

export interface SystemQueueStat {
  queue: string
  queued?: number
  running?: number
  failed24h?: number
}

export interface SystemStatusOutput {
  version?: string
  checkedAt: string
  database: { serverVersion: string; schemaVersion: number }
  instances: SystemInstance[]
  jobs: SystemQueueStat[]
  /** 应用状态 → 个数。 */
  apps: Record<string, number>
  /** v2：AI 构建助手的开关、是否已配置与今日 token 用量（第 14.2 节）。 */
  assistant?: AssistantSystemStatus
  /** 助理 / 用量与计费 / 运行环境三张健康卡（第 15.8 节，ADR-248）；读取失败时缺省。 */
  health?: SystemHealth
}

/** 健康卡状态：off = 未启用；与告警口径一致（第 15.8 节）。 */
export type SystemHealthStatus = 'ok' | 'degraded' | 'off'

export interface SystemHealth {
  assistant: {
    status: SystemHealthStatus
    running?: number
    waiting?: number
    blocked24h?: number
    failed24h?: number
    done24h?: number
  }
  billing: { status: SystemHealthStatus; enforced: boolean; problems?: string[]; notes?: string[] }
  runtime: {
    status: SystemHealthStatus
    enabled: boolean
    reason?: string
    active?: number
    failed15m?: number
    /** 磁盘配额方式（ADR-270）：image = 硬限制（每用户磁盘镜像）；measure = 软限制。旧后端没有该字段。 */
    diskMode?: 'image' | 'measure'
    diskReason?: string
  }
  /** 运维检查（ADR-481）：doctor 的 sandbox_rootfs / disk_space / queue_health 与近 24 小时最终失败的任务；旧后端没有。 */
  ops?: SystemOps
}

/** doctor 检查状态（第 15.2.1 节）。 */
export type SystemCheckStatus = 'ok' | 'info' | 'warning' | 'error'

export interface SystemCheck {
  id: string
  name: string
  status: SystemCheckStatus
  message?: string
  details?: string[]
}

export interface SystemFailedJob {
  id: string
  queue: string
  kind: string
  finishedAt?: string
  /** 最后一次错误（截断到 300 字）。 */
  lastError?: string
}

export interface SystemOps {
  checks: SystemCheck[]
  failedJobs: SystemFailedJob[]
}

// ---------- 平台角色（platform.role.*，后端 platform/roles.go） ----------

export interface PlatformRoleMember {
  subjectType: 'user' | 'group'
  subjectId: string
  displayName?: string
  /** 分级管理员（org_admin）的管理范围（ADR-096）。 */
  scopeDepartmentId?: string
  scopeDepartmentName?: string
}

export interface PlatformRoleListOutput {
  roles: Array<{ role: string; title: string; members: PlatformRoleMember[] }>
}

// ---------- 应用角色（<app>.role.*，后端 authz/roles.go） ----------

export interface AppRoleItem {
  id: string
  name: string
  title: string
  builtin: boolean
  memberCount: number
  /** v3：按部门授予的角色（绑定时须选择部门，ADR-071）。 */
  scopedByDepartment?: boolean
  /** DSL 默认业务角色（ADR-231）。 */
  default?: boolean
  /** 等级：负责人 / 开发者 / 业务管理员 / 业务角色（第 8.3.1 节）。 */
  level?: AppRoleLevel
  /** 服务端生成的一句中文能力说明。 */
  summary?: string
}

export type AppRoleLevel = 'owner' | 'developer' | 'biz_admin' | 'business' | (string & {})

/** <app>.role.impact（ADR-230）：授予前的影响说明。 */
export interface AppRoleImpact {
  roleId: string
  level: AppRoleLevel
  high: boolean
  summary: string
  affectedUsers: number
  warnings: string[]
}

/** 有效角色的一条来源（ADR-239）。 */
export interface AppRoleSource {
  type: 'user' | 'group' | 'department' | 'implicit' | (string & {})
  id?: string
  name?: string
  includeSubDepartments?: boolean
  scopeDepartmentName?: string
}

export interface ExplainedRole {
  id: string
  name: string
  title: string
  level: AppRoleLevel
  sources: AppRoleSource[]
}

/** <app>.role.explain（ADR-239）。 */
export interface AppRoleExplainOutput {
  user: { id: string; displayName: string }
  roles: ExplainedRole[]
  test?: ExplainedRole[] | { roles: ExplainedRole[] }
  canUse: boolean
  reason?: string
}

/** platform.user.app_access（ADR-239）。 */
export interface UserAppAccessOutput {
  apps: Array<{
    key: string
    name: string
    roles: ExplainedRole[]
    test?: ExplainedRole[] | { roles: ExplainedRole[] }
  }>
}

/** platform.app.assign_owner（ADR-235）。 */
export interface AssignOwnerOutput {
  app: string
  userId: string
  created: boolean
}

export interface AppRoleMember {
  subjectType: 'user' | 'group' | 'department'
  subjectId: string
  displayName: string
  includeSubDepartments: boolean
  createdBy?: string
  createdAt: string
  /** v3：按部门授予时负责的部门。 */
  scopeDepartmentId?: string | null
  scopeDepartmentName?: string
  scopeIncludeChildren?: boolean
}

export interface AppRoleMembersOutput {
  role: { id: string; name: string; title: string }
  members: AppRoleMember[]
}

// ---------- 回收站（<app>.trash.*，后端 schema/migration_ops.go） ----------

export interface TrashItem {
  id: string
  kind: string
  objectId: string
  fieldId: string | null
  table: string
  originalName: string
  trashName: string
  migrationId: string
  deletedBy: string
  deletedAt: string
  purgeAfter: string
  status: 'trashed' | 'restored' | 'purged' | (string & {})
  purgedAt: string | null
}

/** trash.purge / trash.restore / drift_repair 的输出：发起的迁移。status = nothing 表示无事可做。 */
export interface MigrationStarted {
  migrationId: string
  status: string
  risk?: Risk
  planText?: string
}

/** <app>.migration.drift_accept 的输出：接受的差异数与新的快照号。 */
export interface DriftAcceptOutput {
  accepted: number
  snapshotNo: number
}

// ---------- 结构漂移（<app>.migration.drift_*，后端 schema/introspect） ----------

export interface DriftDifference {
  kind: 'missing' | 'different' | 'extra' | (string & {})
  object: string
  name: string
  detail?: string
  blocking: boolean
}

export interface DriftCheckOutput {
  snapshotNo: number
  differences: DriftDifference[]
  blocking: boolean
  text: string
}

// ---------- 密钥（<app>.secret.*，第 4.6.2 节、第 10.4.2 节；仅界面、仅应用 admin） ----------

export type SecretPurpose = 'webhook' | 'connector' | 'inbound'

/** <app>.secret.list：不含密钥值，按名称排序。 */
export interface SecretListOutput {
  items: Array<{ name: string; purpose: SecretPurpose; createdBy?: string; createdAt?: string; updatedAt: string }>
}

/** <app>.secret.set 的输入：新建或整体替换；name 为 api_name 规则，value 1–8192 字节，之后不再返回。 */
export interface SecretSetInput {
  name: string
  purpose: SecretPurpose
  value: string
}

/** <app>.secret.set 的输出：created 为 false 表示替换了已有密钥。 */
export interface SecretSetOutput {
  name: string
  created: boolean
}

// ---------- BI 凭据（<app>.bi.credentials.reset，后端 internal/schema/bi/credentials.go；第 6.18 节） ----------

/** 新密码只显示一次；连接地址取部署配置，不在输出中。 */
export interface BiCredentialsOutput {
  username: string
  password: string
  /** BI 只读视图所在的 schema。 */
  schema: string
}

// ---------- 评论（<app>.comment.*，后端 data/comment.go） ----------

export interface CommentItem {
  id: string
  parent_id?: string | null
  author_id: string
  body: string
  mentions?: string[]
  created_at: string
  edited_at?: string | null
  deleted?: boolean
}

export interface CommentListOutput {
  items: CommentItem[]
  nextCursor?: string
  hasMore?: boolean
}

// ---------- 共享（<app>.<obj>.share / unshare / shares，后端 data/share.go） ----------

export interface ShareItem {
  subject_type: 'user' | 'group' | 'department'
  subject_id: string
  level: 'read' | 'edit'
  shared_by: string
  expires_at?: string | null
  created_at: string
}

export interface MutationWarning {
  code: string
  field?: string
  message: string
}

// ---------- 检索（<app>.search，后端 search/specs.go） ----------

export interface SearchResult {
  object: string
  id: string
  title: string
  /** 命中词以【】标记。 */
  snippet: string
  score: number
}

export interface SearchOutput {
  results: SearchResult[]
}

// ---------- 个人设置 ----------

/** platform.ui.preferences 中界面使用的键（第 10.12 节：列宽、主题等纯界面偏好）。 */
export interface UiPreferences {
  theme?: 'light' | 'dark' | 'system'
  locale?: 'zh-CN' | 'en-US'
  density?: 'comfortable' | 'compact'
  pageSize?: number
  /** 登录后的默认首页（ADR-203）：auto 按身份决定。 */
  defaultHome?: 'auto' | 'assistant' | 'workbench'
  [key: string]: unknown
}

/** platform.ui.preferences.get 的输出：键 → 值。 */
export interface UiPreferencesGetOutput {
  preferences: Record<string, unknown>
  /** 全站默认（ADR-438）：appearance 为管理员设置的默认外观（background、blur、dim，自定义时带 customVersion）。 */
  defaults?: { appearance?: Record<string, unknown> }
}

/** platform.ui.background.get / set（ADR-437）：自定义背景图（服务端校验、缩放为 JPEG）与亮度统计。 */
export interface UiBackgroundImage {
  dataUri: string | null
  version?: string | null
  width?: number
  height?: number
  bytes?: number
  stats?: { min: number; max: number; mean: number }
}

/** platform.ui.preferences.set 的输入与输出：一次设置一个键。 */
export interface UiPreferenceSet {
  key: string
  value: unknown
}

/**
 * platform.auth.webauthn.list 的一项（规格第 9.2.3、10.13 节：实现为 auth.ListWebAuthnCredentials；id 为凭据 ID 的
 * 标准 base64，原样传给 platform.auth.webauthn.delete，后者输出 {id, deleted: true}）。
 */
export interface WebAuthnCredential {
  id: string
  name: string
  createdAt: string
  lastUsedAt?: string | null
}

export interface WebAuthnListOutput {
  items: WebAuthnCredential[]
}
