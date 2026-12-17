// 输入框 / @ # 引用弹层的纯逻辑（第 21.14.6 节，ADR-346）：选项构造、键盘导航、选中后改写输入。
import type {
  AppItemV2,
  AssistantFileItem,
  ChatRef,
  ChatRefTrigger,
  GlobalSearchHit,
  SlashSkill,
} from '@zeokeel/api-client'

/** / 常用指令：选中后把文字模板插入输入框（i18n：assistantWorkbench.mention.cmd.<id>.label / insert）。 */
export const SLASH_COMMANDS = ['summary', 'routine', 'remember', 'report'] as const

export type RefGroup = 'command' | 'skill' | 'app' | 'record' | 'file'

export interface RefOption {
  key: string
  group: RefGroup
  label: string
  hint?: string | undefined
  /** 选中后添加的标签（指令没有）。 */
  ref?: ChatRef
  /** 指令插入的文字。 */
  insert?: string
  /** 应用图标。 */
  app?: AppItemV2
}

export interface RefSources {
  apps: readonly AppItemV2[]
  skills: readonly SlashSkill[]
  hits: readonly GlobalSearchHit[]
  files: readonly AssistantFileItem[]
  t: (key: string) => string
}

const MAX_PER_GROUP = 8

function match(q: string, ...fields: (string | undefined)[]): boolean {
  if (q === '') return true
  return fields.some((f) => f?.toLowerCase().includes(q))
}

/** 按触发字符构造选项（各组至多 8 项）。 */
export function buildRefOptions(trig: ChatRefTrigger, src: RefSources): RefOption[] {
  const q = trig.query.trim().toLowerCase()
  const out: RefOption[] = []
  if (trig.char === '/') {
    for (const id of SLASH_COMMANDS) {
      const label = src.t(`assistantWorkbench.mention.cmd.${id}.label`)
      if (match(q, label, id)) {
        out.push({
          key: `cmd:${id}`,
          group: 'command',
          label,
          insert: src.t(`assistantWorkbench.mention.cmd.${id}.insert`),
        })
      }
    }
    for (const s of src.skills.filter((s) => match(q, s.name, s.title)).slice(0, MAX_PER_GROUP)) {
      out.push({
        key: `skill:${s.name}`,
        group: 'skill',
        label: s.title,
        hint: s.description,
        ref: { type: 'skill', name: s.name, label: s.title },
      })
    }
    return out
  }
  if (trig.char === '@') {
    for (const a of src.apps.filter((a) => match(q, a.name, a.key)).slice(0, MAX_PER_GROUP)) {
      out.push({
        key: `app:${a.key}`,
        group: 'app',
        label: a.name,
        app: a,
        ref: { type: 'app', app: a.key, label: a.name },
      })
    }
    for (const h of src.hits.slice(0, MAX_PER_GROUP)) {
      if (!h.object || !h.id) continue
      const hint = [h.appTitle || h.app, h.objectTitle || h.object].join(' · ')
      out.push({
        key: `record:${h.app}:${h.object}:${h.id}`,
        group: 'record',
        label: h.title || h.id,
        hint,
        ref: { type: 'record', app: h.app, object: h.object, id: h.id, label: h.title || h.id, hint },
      })
    }
    return out
  }
  for (const f of src.files.filter((f) => match(q, f.name, f.path)).slice(0, MAX_PER_GROUP * 2)) {
    out.push({
      key: `file:${f.path}`,
      group: 'file',
      label: f.name,
      hint: f.path,
      ref: { type: 'file', path: f.path, label: f.name },
    })
  }
  return out
}

export type PickerKeyResult = { action: 'move'; index: number } | { action: 'pick' } | { action: 'close' }

/** 弹层打开时的按键处理：返回 undefined 表示不拦截（交给输入框）。 */
export function pickerKey(key: string, index: number, count: number): PickerKeyResult | undefined {
  if (key === 'Escape') return { action: 'close' }
  if (count === 0) return undefined
  if (key === 'ArrowDown') return { action: 'move', index: (index + 1) % count }
  if (key === 'ArrowUp') return { action: 'move', index: (index - 1 + count) % count }
  if (key === 'Enter' || key === 'Tab') return { action: 'pick' }
  return undefined
}

/** 选中后的输入框文字：去掉触发字符与查询文字；指令插入文字模板。 */
export function applyRefPick(text: string, trig: ChatRefTrigger, opt: RefOption): { text: string; caret: number } {
  const end = trig.at + 1 + trig.query.length
  const insert = opt.insert ?? ''
  return { text: text.slice(0, trig.at) + insert + text.slice(end), caret: trig.at + insert.length }
}
