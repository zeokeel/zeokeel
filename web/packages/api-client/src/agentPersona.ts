// 助理人设与记忆（第 21.14 节，ADR-256～259）：
// - platform.agent.profile.get / update：本人助理的名字、头像、工作守则、记忆开关（组织守则只读）；
// - platform.agent.memory.list / create / update / delete / clear：「助理记得什么」；
// - platform.agent.admin.persona.get / set：管理员的默认人设模板、组织守则与记忆数量统计（不含内容）。
import type { ApiClient } from './client.ts'

type Caller = Pick<ApiClient, 'call'>
type CallOpts = { idempotencyKey?: string; signal?: AbortSignal }

/** 预置头像（与服务端 agentAvatarPresets 一致；界面按 key 渲染图标与配色）。 */
export const AVATAR_PRESETS = ['compass', 'robot', 'bulb', 'rocket', 'star', 'sun', 'coffee', 'smile'] as const
export type AvatarPreset = (typeof AVATAR_PRESETS)[number]

/** 头像值中的预置 key；不是预置头像（空、上传图片、未知 key）时为 undefined。 */
export function avatarPresetKey(avatar: string | undefined): AvatarPreset | undefined {
  if (!avatar?.startsWith('preset:')) return undefined
  const key = avatar.slice('preset:'.length)
  return (AVATAR_PRESETS as readonly string[]).includes(key) ? (key as AvatarPreset) : undefined
}

export const AGENT_NAME_MAX = 32
export const AGENT_GUIDELINES_MAX = 4000
export const AGENT_MEMORY_MAX = 500
/** 上传头像解码后的上限（字节）。 */
export const AGENT_AVATAR_MAX_BYTES = 128 * 1024

export interface AgentProfile {
  name: string
  avatar: string
  guidelines: string
  /** false：员工没写过守则，使用组织默认模板（defaults.guidelines）。 */
  guidelinesSet: boolean
  memoryEnabled: boolean
  /** 自动记忆（ADR-345）：false 时助理只在员工明确要求时记住，不写工作日志；旧服务端不返回时按开启处理。 */
  memoryAuto?: boolean
  effectiveName: string
  defaults: { name: string; guidelines: string }
  orgGuidelines: string
  memory: { longTerm: number; daily: number }
}

export interface AgentProfileUpdate {
  name?: string
  avatar?: string
  guidelines?: string
  resetGuidelines?: boolean
  memoryEnabled?: boolean
  memoryAuto?: boolean
}

export type AgentMemoryKind = 'fact' | 'preference' | 'daily'
export type AgentMemorySource = 'user' | 'conversation' | 'external'

export interface AgentMemoryItem {
  id: string
  kind: AgentMemoryKind
  day?: string
  content: string
  source: AgentMemorySource
  sourceDetail?: string
  createdAt: string
  updatedAt: string
}

/** 来源归类（界面标记：你写的 / 对话中记住 / 来自外部内容）。 */
export function memorySourceKey(source: string | undefined): AgentMemorySource {
  return source === 'conversation' || source === 'external' ? source : 'user'
}

export interface AdminPersona {
  defaultName: string
  defaultGuidelines: string
  orgGuidelines: string
  stats: { employees: number; longTerm: number; daily: number; disabled: number }
}

export const AGENT_PROFILE_KEY = ['platform.agent.profile.get'] as const
export const AGENT_MEMORY_KEY = ['platform.agent.memory.list'] as const
export const ADMIN_PERSONA_KEY = ['platform.agent.admin.persona.get'] as const

export function getAgentProfile(client: Caller, opts: CallOpts = {}): Promise<AgentProfile> {
  return client.call<AgentProfile>('platform.agent.profile.get', {}, opts)
}

export function updateAgentProfile(
  client: Caller,
  input: AgentProfileUpdate,
  opts: CallOpts = {},
): Promise<AgentProfile> {
  return client.call<AgentProfile>('platform.agent.profile.update', { ...input }, opts)
}

export function listAgentMemory(
  client: Caller,
  input: { kind?: 'long_term' | 'daily' | AgentMemoryKind; query?: string; limit?: number; offset?: number } = {},
  opts: CallOpts = {},
): Promise<{ items: AgentMemoryItem[]; total: number }> {
  const args: Record<string, unknown> = {}
  if (input.kind) args.kind = input.kind
  const q = input.query?.trim()
  if (q) args.query = q
  args.limit = input.limit ?? 100
  if (input.offset) args.offset = input.offset
  return client.call('platform.agent.memory.list', args, opts)
}

export function createAgentMemory(
  client: Caller,
  input: { kind: 'fact' | 'preference'; content: string },
  opts: CallOpts = {},
): Promise<AgentMemoryItem> {
  return client.call<AgentMemoryItem>('platform.agent.memory.create', { ...input }, opts)
}

export function updateAgentMemory(
  client: Caller,
  input: { id: string; content: string; kind?: 'fact' | 'preference' },
  opts: CallOpts = {},
): Promise<AgentMemoryItem> {
  return client.call<AgentMemoryItem>('platform.agent.memory.update', { ...input }, opts)
}

export function deleteAgentMemory(
  client: Caller,
  id: string,
  opts: CallOpts = {},
): Promise<{ id: string; deleted: boolean }> {
  return client.call('platform.agent.memory.delete', { id }, opts)
}

export function clearAgentMemory(
  client: Caller,
  kind?: 'long_term' | 'daily',
  opts: CallOpts = {},
): Promise<{ deleted: number }> {
  return client.call('platform.agent.memory.clear', kind ? { kind } : {}, opts)
}

export function getAdminPersona(client: Caller, opts: CallOpts = {}): Promise<AdminPersona> {
  return client.call<AdminPersona>('platform.agent.admin.persona.get', {}, opts)
}

export function setAdminPersona(
  client: Caller,
  input: { defaultName?: string; defaultGuidelines?: string; orgGuidelines?: string },
  opts: CallOpts = {},
): Promise<AdminPersona> {
  return client.call<AdminPersona>('platform.agent.admin.persona.set', { ...input }, opts)
}
