// 助理工作台的界面状态与辅助逻辑（ADR-203～207）：输入区与事件流状态机（判别联合）、首页判定、
// 页面上下文的显示、文件大小/预览/解码。全部为纯函数，界面经 i18n 渲染。

import type { MyRuntimeOutput } from '@zeokeel/api-client'
import { ApiError } from '@zeokeel/api-client'
import { MAX_MESSAGE_LENGTH } from './personalAssistant.ts'

export { formatBytes } from '../../shared/bytes.ts'

// ---------- 输入区状态机 ----------

/** 发送失败的业务分类：busy（已有 3 件事在进行）/ unavailable / stale（会话已失效）/ other。 */
export type SendFailure =
  | { kind: 'busy' }
  | { kind: 'unavailable' }
  | { kind: 'stale' }
  | { kind: 'other'; error: unknown }

export type ComposerState =
  | { status: 'idle' }
  | { status: 'invalid'; reason: 'required' | 'tooLong' }
  | { status: 'sending'; message: string }
  | { status: 'failed'; failure: SendFailure }

export type ComposerAction =
  /** allowEmpty：带了附件时正文可以为空（ADR-431）。 */
  | { type: 'submit'; text: string; allowEmpty?: boolean }
  | { type: 'edit' }
  | { type: 'succeeded' }
  | { type: 'failed'; failure: SendFailure }

export const initialComposer: ComposerState = { status: 'idle' }

/** 输入区状态转换：发送中忽略重复提交；输入校验错误在编辑后消失；发送失败保留到下一次提交。 */
export function composerReducer(state: ComposerState, action: ComposerAction): ComposerState {
  switch (action.type) {
    case 'submit': {
      if (state.status === 'sending') return state
      const message = action.text.trim()
      if (message === '' && !action.allowEmpty) return { status: 'invalid', reason: 'required' }
      if ([...message].length > MAX_MESSAGE_LENGTH) return { status: 'invalid', reason: 'tooLong' }
      return { status: 'sending', message }
    }
    case 'edit':
      return state.status === 'invalid' ? { status: 'idle' } : state
    case 'succeeded':
      return state.status === 'sending' ? { status: 'idle' } : state
    case 'failed':
      return state.status === 'sending' ? { status: 'failed', failure: action.failure } : state
  }
}

/** 发送错误归类；hasConversation 为真时 not_found 表示本对话已失效（被清理或不属于当前账号）。 */
export function sendFailureOf(error: unknown, hasConversation: boolean): SendFailure {
  if (error instanceof ApiError) {
    if (error.code === 'conflict') return { kind: 'busy' }
    if (error.code === 'unavailable') return { kind: 'unavailable' }
    if (error.code === 'not_found' && hasConversation) return { kind: 'stale' }
  }
  return { kind: 'other', error }
}

// ---------- 事件流状态 ----------

export type StreamState =
  | { status: 'idle' }
  | { status: 'connecting' }
  | { status: 'open' }
  | { status: 'reconnecting' }
  | { status: 'closed' }
  | { status: 'lost'; retryable: boolean; error: unknown }

export type StreamAction =
  | { type: 'status'; status: 'connecting' | 'open' | 'reconnecting' | 'closed' }
  | { type: 'lost'; error: unknown }
  | { type: 'reset' }

export function streamReducer(_state: StreamState, action: StreamAction): StreamState {
  switch (action.type) {
    case 'status':
      return { status: action.status }
    case 'lost': {
      const e = action.error
      const retryable = !(e instanceof ApiError) || e.body.retryable === true || e.status === 0
      return { status: 'lost', retryable, error: e }
    }
    case 'reset':
      return { status: 'idle' }
  }
}

/** 只有异常才显示横幅：重连中 / 断开（可重连）/ 无法接收（不可重试，显示业务原因）。 */
export function streamBanner(s: StreamState): { key: 'reconnecting' | 'lost' | 'fatal'; action: boolean } | undefined {
  if (s.status === 'reconnecting') return { key: 'reconnecting', action: false }
  if (s.status === 'lost') return s.retryable ? { key: 'lost', action: true } : { key: 'fatal', action: false }
  return undefined
}

// ---------- 页面上下文（问助理）----------

/** 发给 personal.chat 的页面上下文（视图条件与选中 ID，不含数据，ADR-207）。 */
export interface PageContext {
  app: string
  object?: string
  view?: string
  recordId?: string
  filter?: unknown
  sort?: unknown
  selected?: string[]
}

export interface ContextChip {
  key: 'app' | 'object' | 'view' | 'record' | 'selected' | 'filtered'
  params: Record<string, string | number>
}

/** 抽屉顶部 "正在看：…" 的分段（i18n 键 assistantWorkbench.context.*）。 */
export function contextChips(
  ctx: PageContext,
  names: { appTitle?: string | undefined; objectTitle?: string | undefined; viewTitle?: string | undefined },
): ContextChip[] {
  const out: ContextChip[] = [{ key: 'app', params: { name: names.appTitle || ctx.app } }]
  if (ctx.object) out.push({ key: 'object', params: { name: names.objectTitle || ctx.object } })
  if (ctx.view && names.viewTitle) out.push({ key: 'view', params: { name: names.viewTitle } })
  if (ctx.recordId) out.push({ key: 'record', params: {} })
  if (ctx.selected && ctx.selected.length > 0) out.push({ key: 'selected', params: { count: ctx.selected.length } })
  if (ctx.filter !== undefined && ctx.filter !== null) out.push({ key: 'filtered', params: {} })
  return out
}

/** 只保留非空字段；选中行最多 100 条（第 20.6.4 节）。 */
export function compactContext(ctx: PageContext): Record<string, unknown> {
  const out: Record<string, unknown> = { app: ctx.app }
  if (ctx.object) out.object = ctx.object
  if (ctx.view) out.view = ctx.view
  if (ctx.recordId) out.recordId = ctx.recordId
  if (ctx.filter !== undefined && ctx.filter !== null) out.filter = ctx.filter
  if (Array.isArray(ctx.sort) && ctx.sort.length > 0) out.sort = ctx.sort
  if (ctx.selected && ctx.selected.length > 0) out.selected = ctx.selected.slice(0, 100)
  return out
}

/** 由站点路由推出页面上下文：/a/<app>[/objects/<object>[/<id>[/edit]]]、/a/<app>/views/<view>。 */
export function contextFromPath(pathname: string): PageContext | undefined {
  const m = /^\/(?:m\/)?[at]\/([^/]+)(?:\/(.*))?$/.exec(pathname)
  if (!m?.[1]) return undefined
  const app = decodeURIComponent(m[1])
  const rest = (m[2] ?? '').split('/').filter(Boolean).map(decodeURIComponent)
  if (rest[0] === 'objects' && rest[1]) {
    const id = rest[2]
    if (id && id !== 'new') return { app, object: rest[1], recordId: id }
    return { app, object: rest[1] }
  }
  if (rest[0] === 'views' && rest[1]) return { app, view: rest[1] }
  return { app }
}

/** 去掉用户点了 "不带上" 的分段；去掉应用（或对象）时更细的信息一并去掉。 */
export function excludeContext(ctx: PageContext, excluded: ReadonlySet<ContextChip['key']>): PageContext | undefined {
  if (excluded.has('app')) return undefined
  if (excluded.has('object')) return { app: ctx.app }
  const out: PageContext = { app: ctx.app }
  if (ctx.object) out.object = ctx.object
  if (ctx.view && !excluded.has('view')) out.view = ctx.view
  if (ctx.recordId && !excluded.has('record')) out.recordId = ctx.recordId
  if (ctx.selected && ctx.selected.length > 0 && !excluded.has('selected')) out.selected = ctx.selected
  if (ctx.filter !== undefined && ctx.filter !== null && !excluded.has('filtered')) out.filter = ctx.filter
  if (ctx.sort !== undefined && !excluded.has('filtered')) out.sort = ctx.sort
  return out
}

/** 抽屉里的示例按页面类型给出。 */
export function siteExamplesKind(ctx: PageContext | undefined): 'home' | 'list' | 'record' {
  if (ctx?.recordId) return 'record'
  if (ctx?.object || ctx?.view) return 'list'
  return 'home'
}

/** 删除会话被拒（还有未结束的任务）时，取出这些任务 ID，界面给出 "先停止这些任务" 的入口。 */
export function activeTaskIdsOf(e: unknown): string[] | undefined {
  if (!(e instanceof ApiError) || e.code !== 'conflict') return undefined
  const ids = e.details?.activeTaskIds
  return Array.isArray(ids) ? ids.filter((x): x is string => typeof x === 'string') : undefined
}

// ---------- 工作区用量（platform.runtime.mine）----------

export type WorkspaceUsage =
  | { kind: 'disabled'; reason?: string | undefined }
  | {
      kind: 'ok' | 'near' | 'full'
      usedMB: number
      limitMB: number
      percent: number
      /** 每条命令可用的 CPU 核数与内存 MB（ADR-462；旧后端不返回时缺省）。 */
      cpuCores?: number
      memoryMB?: number
    }

/** 工作区用量的展示状态：未启用给后端的业务说明；≥ 90% 提示将满；已满提示清理。 */
export function workspaceUsage(out: MyRuntimeOutput): WorkspaceUsage {
  if (!out.enabled) return { kind: 'disabled', reason: out.reason }
  const usedMB = Math.round(out.workspace.usedMB)
  const limitMB = Math.round(out.workspace.limitMB)
  const percent = limitMB > 0 ? Math.min(100, Math.round((out.workspace.usedMB / out.workspace.limitMB) * 100)) : 0
  const kind = out.workspace.full ? 'full' : percent >= 90 ? 'near' : 'ok'
  if (!out.limits) return { kind, usedMB, limitMB, percent }
  return {
    kind,
    usedMB,
    limitMB,
    percent,
    cpuCores: Math.round(out.limits.cpuMillis / 10) / 100,
    memoryMB: out.limits.memoryMB,
  }
}

// ---------- 文件 ----------

/** 可在页面内预览的类型；其余只提供下载。 */
export function previewKind(mime: string): 'image' | 'pdf' | 'text' | undefined {
  const m = mime.toLowerCase().split(';')[0]?.trim() ?? ''
  if (/^image\/(png|jpeg|gif|webp)$/.test(m)) return 'image'
  if (m === 'application/pdf') return 'pdf'
  if (m.startsWith('text/') || m === 'application/json') return 'text'
  return undefined
}

export function base64ToBytes(b64: string): Uint8Array {
  const bin = atob(b64)
  const out = new Uint8Array(bin.length)
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i)
  return out
}

export function bytesToBase64(bytes: Uint8Array): string {
  let bin = ''
  const chunk = 0x8000
  for (let i = 0; i < bytes.length; i += chunk) bin += String.fromCharCode(...bytes.subarray(i, i + chunk))
  return btoa(bin)
}
