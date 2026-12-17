// 对话卡片（第 21.3.4 节，ADR-275～277）的纯逻辑：一组步骤之后显示哪些卡片。
import type { assistantThread } from '@zeokeel/api-client'
import type { ChatEntry } from './personalAssistant.ts'

type ThreadCard = assistantThread.ThreadCard

export interface StepCard {
  key: string
  card: ThreadCard
}

/**
 * 一组步骤给出的卡片（按出现顺序）：只取成功步骤的记录 / 列表 / 图表卡片；同一记录在同一组步骤中出现多次（先查后改）
 * 只保留最后一张（放在最后出现的位置）。
 */
export function stepCards(steps: readonly ChatEntry[]): StepCard[] {
  const out: (StepCard | undefined)[] = []
  const recordAt = new Map<string, number>()
  for (const s of steps) {
    const c = s.card
    if (s.toolStatus !== 'ok' || !c) continue
    if (c.type === 'record') {
      if (!c.app || !c.object || !c.recordId) continue
      const k = `record:${c.app}/${c.object}/${c.recordId}`
      const prev = recordAt.get(k)
      if (prev !== undefined) out[prev] = undefined
      recordAt.set(k, out.length)
      out.push({ key: k, card: c })
    } else if (c.type === 'list') {
      if (!c.app || !c.object) continue
      out.push({ key: `list:${s.id}`, card: c })
    } else if (c.type === 'chart' && c.chart) {
      out.push({ key: `chart:${s.id}`, card: c })
    }
  }
  return out.filter((x): x is StepCard => x !== undefined)
}
