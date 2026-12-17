// 追问（ask_user）与命令审批：问题解析、回答草稿转换与折叠摘要。
import { isRecord, asString as str } from './json.ts'

// ---------- 追问（ask_user）----------

export interface AssistantQuestion {
  id: string
  text: string
  options?: string[]
  multiple?: boolean
  /** command_approval：助理要执行一条命令，需要你允许（问题 id 为 approve_bash_<hash>）。 */
  kind?: string
  command?: string
  /** command_approval：触发审批的外部内容来源（sandbox_output / browser_page / file_content / inbound_email / external_tool）。 */
  reason?: string
  /** connector_connect / connector_reauth：需要员工授权的连接器（ADR-404）。 */
  connector?: string
  connectorTitle?: string
}

/** 命令审批的回答值（服务端协议，ADR-242）：允许执行 / 本次对话内都允许 / 不执行。 */
export const COMMAND_APPROVAL = { allow: '允许执行', session: '本次对话内都允许', deny: '不执行' } as const

/** 命令审批卡的三个按钮对应的回答值；服务端未给出的选项不出现（旧任务只有允许 / 不执行）。 */
export function commandApprovalChoices(q: AssistantQuestion): { allow: string; session?: string; deny: string } {
  const opts = q.options ?? []
  const has = (v: string) => opts.length === 0 || opts.includes(v)
  return {
    allow: COMMAND_APPROVAL.allow,
    ...(opts.includes(COMMAND_APPROVAL.session) ? { session: COMMAND_APPROVAL.session } : {}),
    deny: has(COMMAND_APPROVAL.deny) ? COMMAND_APPROVAL.deny : (opts[opts.length - 1] ?? COMMAND_APPROVAL.deny),
  }
}

export function parseQuestions(value: unknown): AssistantQuestion[] {
  if (!Array.isArray(value)) return []
  const out: AssistantQuestion[] = []
  for (const raw of value) {
    if (!isRecord(raw)) continue
    const id = str(raw.id)?.trim()
    const text = str(raw.text)?.trim()
    if (!id || !text) continue
    const options = Array.isArray(raw.options)
      ? raw.options.map((o) => str(o)?.trim() ?? '').filter((o) => o !== '')
      : []
    out.push({
      id,
      text,
      ...(options.length > 0 ? { options } : {}),
      ...(raw.multiple === true ? { multiple: true } : {}),
      ...(str(raw.kind) ? { kind: str(raw.kind) as string } : {}),
      ...(str(raw.command) ? { command: str(raw.command) as string } : {}),
      ...(str(raw.reason) ? { reason: str(raw.reason) as string } : {}),
      ...(str(raw.connector) ? { connector: str(raw.connector) as string } : {}),
      ...(str(raw.connectorTitle) ? { connectorTitle: str(raw.connectorTitle) as string } : {}),
    })
  }
  return out
}

export type AnswerValue = string | string[]
export type AnswerDraft = Record<string, { selected: string[]; other: string }>
export type AnswerMap = Record<string, AnswerValue>

/** 把回答草稿（选项 + 自填）转换为 platform.agent.task.answer 的 answers：单选为字符串、多选为字符串数组。 */
export function buildAnswers(
  questions: readonly AssistantQuestion[],
  draft: AnswerDraft,
): { ok: true; answers: AnswerMap } | { ok: false; missing: string[] } {
  const answers: AnswerMap = {}
  const missing: string[] = []
  for (const q of questions) {
    const d = draft[q.id]
    const selected = (d?.selected ?? []).map((s) => s.trim()).filter((s) => s !== '')
    const other = (d?.other ?? '').trim()
    if (q.multiple) {
      const values = [...selected, ...(other ? [other] : [])]
      if (values.length === 0) missing.push(q.id)
      else answers[q.id] = values
    } else {
      const value = other || selected[0] || ''
      if (value === '') missing.push(q.id)
      else answers[q.id] = value
    }
  }
  if (missing.length > 0) return { ok: false, missing }
  return { ok: true, answers }
}

/** 已提交回答的折叠摘要（问题 ID 顺序）。 */
export function answerSummary(questions: readonly AssistantQuestion[], answers: AnswerMap): string {
  const parts: string[] = []
  for (const q of questions) {
    const v = answers[q.id]
    if (v === undefined) continue
    parts.push(Array.isArray(v) ? v.join('、') : v)
  }
  return parts.join('；')
}
